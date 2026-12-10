# Encrypted mounts

At-rest encryption of a media mount: everything JackUI writes there is
unreadable — content **and** file/directory names — to anyone who inspects the
volume outside JackUI (another machine, a backup, a cloud provider, a shared
NAS). Inside JackUI the mount behaves like any other.

Status: **read paths (play, HLS, thumbnails, probe, subtitles), migration,
encrypted seeding, offline recovery and downloads into an encrypted mount are
implemented.** A download whose destination is an encrypted mount is written
straight through the at-rest storage adapter: every piece is sealed as it
lands, under protected names, so the mount never holds plaintext, not even
mid-download. A torrent that a stream already holds on the plaintext cache
finishes there and is sealed into the mount on completion (cache-then-move);
both paths end in the same containers. A restart resumes from the containers
without re-downloading verified pieces. Uploads, renames, deletes, moves and
promotes work on encrypted mounts: the destination's setting decides the
transform (seal, decrypt, or a namespace rename inside one mount), every copied
file is verified by SHA-256 before its source is removed, and nothing crosses
an encryption boundary by a raw rename. Duplicate detection compares decrypted
content; a download is never linked across encryption settings. The admin UI
toggles encryption per mount (Settings → mounts) and runs the migration of a
pre-existing library (Settings → "Encrypt existing files"). Sharing, scope-key
rotation and the audit trail are implemented (below). The local cache still
skips encrypted mounts.

## Turning it on

1. Generate a master key and store it **outside** the server and outside every
   backup of the encrypted volume:

   ```sh
   openssl rand -base64 32
   ```

2. Export it to the server as `JACKUI_ATREST_MASTER_KEY` (Docker secret or
   `.env`, never in Git, never in `config.yaml`).
3. Mark the mount:

   ```yaml
   external:
     mounts:
       - name: Media
         path: /mnt/storage/media
         encrypt: true
   ```

   or, container-only: `JACKUI_ENCRYPTED_MOUNTS=Media`.
   The admin UI has the same switch per mount (Settings → mounts). It is
   disabled on a node without a usable master key (`PUT /api/mounts` answers
   `encrypt_requires_master_key`), and once saved it cannot be turned off
   (`encrypt_disable_blocked`) until the files are migrated back.
4. Files already on the mount stay plaintext and readable until the migration
   job runs; only new writes are encrypted.
5. **Before saving, escrow the key material** (the admin switch says so):
   the master key now, and each mount's scope key right after its first
   encrypted write — see [Recovery runbook](#recovery-runbook). Without them
   the files cannot be recovered by anyone.

## Migrating an existing library

Enabling `encrypt: true` only protects NEW writes. Existing plaintext content
and names stay readable until the admin runs the migration, which rewrites each
file as a container, verifies it by SHA-256 and only then removes the plaintext
source. It is idempotent and resumable.

```http
POST /api/enc/migration            {"mount":"Media"}   # start or resume
GET  /api/enc/migration?mount=Media                    # progress
POST /api/enc/migration/pause      {"mount":"Media"}   # stop; run Start again to resume
```

The admin UI drives the same routes (Settings → Downloads → "Encrypt existing
files"): one row per encrypted mount with its state, byte progress, current
file and last error, a start / pause / resume button, and an on-demand count
of the plaintext files left (`GET /api/enc/migration?mount=Media&legacy=1` →
`legacyFiles`, `legacyBytes`; it walks the mount, so it is not polled).

The job is a database row (`atrest_jobs`, kind `migration`) and runs under that
row's lease, the `internal/nodelease` pattern: one runner across instances,
expiry judged by the database clock, every progress write fenced on ownership.
The holder renews every 20 s and stops on its own at its local deadline (one
minute after the start of its last good renewal, before the database-side
expiry) or when a renewal is refused. Pause is a write to the row, so any
instance can pause a migration another instance runs. Every instance sweeps
the running jobs every 15 s (at boot included): when the holder crashed, the
job resumes elsewhere — or on the restarted process — once its lease expires;
a clean shutdown releases the lease, so a restart resumes at once. A
migration and a rotation never own the same mount at once (409 either way).
Back up the master key **and** the mount before migrating; the plaintext
source is removed only after the decrypted container matches it byte for
byte.

## Crash safety

Every write is staged and only published (renamed and indexed) after it was
verified, so a crash leaves at most an unpublished staging file. The migration
is crash-tested at every durable step (`internal/encmigrate/crash_test.go`:
each chunk, staged write, verification, marker/index write and rename,
directory adoption — 180 points on the test library): a process killed at any
of them leaves every file readable, as plaintext or as a verified container,
and the next run finishes with no corrupt, lost or leftover file. A run
reclaims only staging files nobody has written for 10 minutes, so uploads and
download seals in progress on the same mount are left alone. A plaintext file
rewritten while it was being migrated is never deleted: the run reports the
conflict and the next run seals the newer bytes over the stale container. The server
removes those at boot, before any writer starts. A container that no longer
matches its download (wrong key, damaged header, different size) is replaced
when the download is still incomplete; a completed file is never replaced.
Removing an unfinished download also removes the containers it had written.

## Recovery runbook

What you need to read an encrypted mount without JackUI is the mount's
**scope key** (32 bytes). It lives in the database (`atrest_scopes.key_sealed`),
sealed by the master key and bound to the mount name. Two independent
recoveries exist; keep both possible.

| You still have | Recovery |
|---|---|
| the master key **and** the database (or a dump of `atrest_scopes`) | derive the scope key with `atrestctl export-key`, then decrypt |
| an escrowed scope key (database lost) | decrypt directly |
| neither | none — the content is unrecoverable by design |

### Key export procedure (do it before you need it)

Run it after enabling encryption on a mount, and again after every completed
key rotation (a rotation replaces the scope key; an older export no longer
opens files rewritten under the new key). Do it on a trusted host, never in a
shared terminal session, and store the result with the master key — a
password manager or an offline medium, never the repository, never next to a
backup of the volume.

The scope row is created the first time the server opens the mount, so open
it once (browse it in the UI, or let a download land in it) before exporting;
an empty result from step 1 means that has not happened yet.

```sh
# 1. Read the sealed scope key (base64) of the mount. Safe to handle: useless
#    without the master key.
psql "$JACKUI_DATABASE_URL" -Atc \
  "SELECT encode(key_sealed, 'base64') FROM atrest_scopes WHERE mount_name = 'Media'" \
  > sealed-Media.b64

# 2. Unseal it with the master key (read from the environment only) and keep
#    the output in escrow. umask so the file is never world-readable.
umask 077
export JACKUI_ATREST_MASTER_KEY=…   # from the secret store, not shell history
atrestctl export-key --mount Media < sealed-Media.b64 > scope-Media.key
unset JACKUI_ATREST_MASTER_KEY

# 3. Prove the export opens the mount (reads and discards, writes nothing).
ATREST_SCOPE_KEY="$(cat scope-Media.key)" atrestctl verify --in /mnt/storage/media
```

`--mount` must be the mount name exactly as configured: it is part of the
sealed value, so another name fails with "cannot unseal". A wrong master key
fails the same way; neither prints anything on stdout. During an unfinished
rotation (`GET /api/enc/jobs/:id` not `completed`) the tree holds both keys:
finish or resume the rotation before exporting.

### Restoring

1. Stop JackUI (or at least stop writing to the mount) and make sure the
   output disk has room for the plaintext.
2. Verify first: `ATREST_SCOPE_KEY=… atrestctl verify --in /mnt/storage/media`.
   A wrong key or a damaged container fails here, before any output exists.
3. Decrypt into a directory outside the mount:

   ```sh
   ATREST_SCOPE_KEY="$(cat scope-Media.key)" \
     atrestctl decrypt --in /mnt/storage/media --out /recovery/Media
   ```

   Files come back byte-identical with their original names; plaintext files
   the migration had not reached yet are copied as-is.
4. If only the database was lost and the master key survives, JackUI cannot
   re-create the same scope key: either restore `atrest_scopes` from a dump,
   or recover with the escrowed scope key and re-import the plaintext into a
   fresh encrypted mount.

`atrestctl` needs no server and no database (`go build ./cmd/atrestctl`). Keys
come from the environment (`ATREST_SCOPE_KEY`, `JACKUI_ATREST_MASTER_KEY`) so
they stay out of shell history; `--scope-key`/`--sealed` exist for scripts.

## Failure semantics

- The server **fails closed** at boot when a mount is marked encrypted and
  `JACKUI_ATREST_MASTER_KEY` is missing or not base64 of exactly 32 bytes.
- Disabling encryption on a mount that `config.yaml` had encrypted is refused
  by the config save: the files stay encrypted and the flag would hide them.
  Migrate first.
- A damaged unit (failed authentication tag) is reported as damage, never
  served as content.
- Losing the master key loses every encrypted mount. There is no recovery
  without it; back it up before writing the first byte.
- **\*arr import and encryption are mutually exclusive.** Sonarr/Radarr read,
  hardlink or move a finished download by path; on an encrypted mount they
  would find sealed containers under digest names. The Transmission RPC
  (`POST /transmission/rpc`) therefore refuses, with a Transmission `result`
  string (JSON-RPC 2.0: `error.message`), every request that would steer an
  *arr download into an encrypted mount — deepest, component-aware mount match
  (`config.EncryptedMountForPath`):
  - `torrent-add` with a `download-dir` inside one, or whose effective
    destination is one (the `sharedDir/<category>` auto-promote target when
    auto-promote is on, otherwise the server download dir):
    `download-dir is on an encrypted mount; *arr clients cannot read encrypted media`
    or `auto-promote destination is on an encrypted mount; …`;
  - `torrent-set` with a label that moves the auto-promote target into one;
  - `torrent-set-location` onto one (`location is on an encrypted mount; …`);
  - `session-set` with a `download-dir` inside one (a plaintext one is still
    accepted and ignored).

  `PUT /api/downloads/settings` also refuses turning `autoPromoteArr` on while
  the shared directory is inside an encrypted mount (an already-on setting
  keeps saving, the RPC still refuses each add). Downloads created from the UI
  are unaffected: they can target an encrypted mount and are sealed as they
  land.

## Sharing and key rotation

- **Shares** (encrypted mounts with per-user folders only) bind to the item's
  identity — a directory marker id or a container file id — not to its path,
  so they follow renames. Granting wraps the mount's scope key for the
  recipient; revoking drops that wrap once no other active share in the mount
  needs it. No media is rewritten either way.
- **Rotation** (`POST /api/enc/rotate`) moves a mount to a new scope key. It
  refuses a mount in use (active torrent, running migration). The mount is
  then fenced on every instance (each one re-reads the jobs every 10 s; the
  runner waits more than two sweeps before touching the tree and re-checks
  that the mount is idle), and any namespace opened before the fence is
  retired so a long upload or move cannot commit under the old key. The walk
  is resumable from any point (pause, crash, failure), header rewrites are
  journaled, and a job whose runner died is picked up by another instance
  once its lease expires.
- Every grant, revoke, rotation step and admin `?user=` access to an encrypted
  mount is recorded in `atrest_audit` and mirrored to the structured log
  (`msg=audit`).

## Threat model

Protects against offline access to the volume. It does **not** protect against a
compromised JackUI server, an administrator who holds the master key, or an
authorized user who re-downloads the media.

Directory structure, file sizes and timestamps remain visible by design. While a
migration is paused or failed, its job row in PostgreSQL holds the relative
path of the file it was converting (plaintext, cleared on completion), and a
failed job shows the first failed file's relative path to administrators; the
underlying error is only logged. The
local streaming cache (HLS segments, thumbnails) is not encrypted and must not
live on the encrypted mount.

## Format

See `specs/001-encrypted-mounts/data-model.md`: a 4 KiB self-describing header
followed by 16 KiB AES-256-GCM units with a fresh nonce per seal, plus the keyed
name layer. Content, names and metadata use separate HKDF subkeys.
