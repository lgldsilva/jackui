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
toggles encryption per mount (Settings → mounts). The local cache still skips
encrypted mounts; sharing remains tracked in
`specs/001-encrypted-mounts/tasks.md`.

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

The job is single-mount, one at a time, and only the primary runs it. Job state
lives in the process: a restart leaves the sources in place and the next Start
finishes them (per-file staging is crash-safe). Back up the master key **and**
the mount before migrating; the plaintext source is removed only after the
decrypted container matches it byte for byte.

## Crash safety

Every write is staged and only published (renamed and indexed) after it was
verified, so a crash leaves at most an unpublished staging file. The server
removes those at boot, before any writer starts. A container that no longer
matches its download (wrong key, damaged header, different size) is replaced
when the download is still incomplete; a completed file is never replaced.
Removing an unfinished download also removes the containers it had written.

## Recovering without the server

The standalone tool in `cmd/atrestctl` rebuilds a plaintext tree from an
encrypted mount with no JackUI and no database:

```sh
atrestctl verify  --in /mnt/storage/media --scope-key "$ATREST_SCOPE_KEY"
atrestctl decrypt --in /mnt/storage/media --out /recovery --scope-key "$ATREST_SCOPE_KEY"
```

`--scope-key` is base64 of the mount's 32-byte scope key; prefer the
`ATREST_SCOPE_KEY` environment variable so the key never lands in shell history. Decryption writes byte-identical files with their original
names; legacy plaintext files are copied as-is; `verify` reads and discards, so
a wrong key fails before any output exists. Exporting the scope key from the
running app is an admin action tracked in T047 — store it with the master key,
never in the repository.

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

Directory structure, file sizes and timestamps remain visible by design. The
local streaming cache (HLS segments, thumbnails) is not encrypted and must not
live on the encrypted mount.

## Format

See `specs/001-encrypted-mounts/data-model.md`: a 4 KiB self-describing header
followed by 16 KiB AES-256-GCM units with a fresh nonce per seal, plus the keyed
name layer. Content, names and metadata use separate HKDF subkeys.
