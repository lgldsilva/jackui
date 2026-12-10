# Data Model: Encrypted Mounts

Two layers: the on-disk container (what the volume shows) and the database entities (identities,
scopes, grants, shares, jobs). The container is self-describing so the database is never required to
open a file; the database only decides *who* may open it and *where* it is browsable.

## 1. File container v1

```
offset 0                                                      plaintextSize mapped units
┌────────────────────────┬──────────────┬──────────────┬─────┬──────────────┬──────────────┐
│ header (4096 bytes)    │ unit 0       │ unit 1       │ ... │ unit N-1     │ (sparse tail)│
└────────────────────────┴──────────────┴──────────────┴─────┴──────────────┴──────────────┘
```

**Header (fixed 4096 bytes, zero padded)**

| Offset | Size | Field | Notes |
|---|---|---|---|
| 0 | 4 | magic `JENC` | distinguishes encrypted files from legacy plaintext |
| 4 | 1 | format version | `1`; unknown versions are refused, never guessed |
| 5 | 1 | flags | reserved, must be 0 in v1 |
| 6 | 2 | reserved | must be 0 |
| 8 | 8 | plaintext size (LE u64) | drives size mapping, `Content-Length`, file size shown in listings |
| 16 | 16 | file identity | random, stable across move/rename; keys shares and grants to the item |
| 32 | 4 | unit size (LE u32) | plaintext bytes per unit (frozen after R1; 16 KiB class expected) |
| 36 | 4 | reserved | must be 0 |
| 40 | 60 | wrapped file key | AES-256-GCM seal of the 32-byte file key under the scope key, nonce 12 + tag 16 |
| 100 | 3996 | zero padding | reserved for v1.x additions |

AAD for the wrapped key: `magic || version || fileIdentity || unitSize || plaintextSize`, so a header cannot be
transplanted onto another file without detection.

**Unit**

| Part | Size | Notes |
|---|---|---|
| nonce | 12 | fresh random per seal; never reused for different plaintext |
| AAD | — | `fileIdentity || unitIndex`; a unit moved to another file or index fails to open |
| ciphertext | unit size | plaintext bytes, last unit zero padded |
| tag | 16 | AES-256-GCM |

- Unit size on disk = `unitSize + 28`; mapping is arithmetic: `ctOffset(u) = 4096 + u*(unitSize+28)`.
- `plaintextSize` trims the padded tail on read.
- A unit is sealed on Flush/MarkComplete (complete or, for a piece boundary, zero padded); writes
  below a unit are merged in memory or into the sealed unit. A crash may lose the in-memory part of
  an in-progress unit but never leaves a half-sealed unit at a final offset.
- Reads go through the writer while it is open (read-your-writes: anacrolix hashes a piece by
  reading it back and streams downloading torrents chunk by chunk), and through the reader once the
  writer is closed. Unwritten units read as zeros (sparse).
- MarkComplete seals every unit the piece touches — including a boundary unit shared with the next
  piece, zero padded — and fsyncs before reporting success, so a completed piece never depends on
  bytes that only lived in memory.
- A unit that fails the GCM tag is reported as damage; it is never returned as content.
- Expansion is `28/unitSize` (≈0.17% at 16 KiB), included in free-space accounting.

**Operations**

- Open: read header → unwrap file key with the caller's scope key → return a plaintext
  `io.ReaderAt`/`io.ReadSeeker` (decrypted-unit cache in front).
- Create: write header, then units.
- Move within mount: rename only, header untouched.
- Move between encrypted mounts: rewarp the header with the destination scope key (one 60-byte
  rewrite), content untouched.
- Integrity check (seeding/verification): decode every present unit, compare against torrent pieces.
- Migration from plaintext: write container to a scratch name, verify, fsync, rename, then remove the
  plaintext source.

## 2. Name layer

```
<mount root>
├── .jenc                     # sealed root marker: version, dirID, plaintext name, scope ref
├── 7f3q…  (26 chars)         # sealed directory marker + index for one directory
│   ├── .jenc
│   └── k2… (26 chars)        # file
└── 9ab…  (26 chars)          # directory
    ├── .jenc
    └── …
```

- **Directory marker** `.jenc`: sealed JSON `{v, dirID, name, indexVersion}`. `dirID` is random and
  stable; it travels with the directory on moves.
- **On-disk name** of an entry = `base64url(HMAC-SHA256(nameKey, dirID || 0x00 || name))[:22]`.
  Fixed length removes long-name limits; the same name under different parents yields a different
  digest; the digest reveals nothing without the key.
- **Index** `.jenc.idx` per directory: sealed map `digest → plaintext name`, used for listing
  (disk → name). Append on create, compact above a threshold decided in R4.
- **Directory move** renames only the moved directory's own digest in the new parent; descendants keep
  their names because digests are derived from the directory's own `dirID`.
- **Root scope**: `scopeNameKey = HKDF(scope key, "names")`; a child directory can only be resolved if
  the caller can open the parent marker, which is the same permission that allows browsing.
- **Legacy entries**: names without a corresponding sealed index entry and files without the `JENC`
  magic are plaintext and remain readable until migrated.

## 3. Key hierarchy

```
master key (env, 32 bytes)                      seals →  per-user X25519 private key
     │
     └─ scope key per mount (32 bytes, random)   wraps per allowed user, and wraps each file key
             │
             └─ file key per file (32 bytes, random, in header)
```

- Master key: required only when at least one encrypted mount is configured; validated at boot;
  never logged.
- User identity: X25519 key pair; private part sealed by the master key with the user id as AAD.
  Created on first need; survives password reset and OAuth login.
- Scope key: one per mount; stored sealed by the master key; wrapped for every allowed user and for
  every share recipient.
- File key: random per file; sealed in the header under the scope key. Moving between encrypted
  mounts rewraps this value only.
- Subkeys: `HKDF(scope key, "wrap")` seals file keys in headers, `HKDF(scope key,
  "meta")` seals markers and indexes, `HKDF(scope key, "names")` derives on-disk names.
  Content uses the file key directly. No layer shares key material with another.
- Rotation: new scope key, wrap for current recipients, rewrap every file header (60 bytes each)
  and re-seal every directory marker/index (they use the `meta` subkey). Content is never
  re-encrypted; names stay valid because their digests derive from the `names` subkey, which
  rotation also changes, so the rotation job rewrites entry names too.

**Access decision order** (every request, fail closed):

1. Is the mount's allowed-user list satisfied?
2. Mount without per-user subdirectories → the mount scope is open to allowed users.
3. Mount with per-user subdirectories → the caller's own subtree is open; anything else needs an
   active share whose item identity (file identity or directory identity) matches.
4. Admins keep their existing management powers, but the allow-list is checked before the admin
   branch (same as `Browser.UserCanAccess`); every admin action is recorded, and reading content
   still requires a key wrap.

## 4. Database entities (migrations after `0027`)

```sql
-- 0031_atrest_identities
CREATE TABLE atrest_users (
    user_id       BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    public_key    BYTEA NOT NULL,          -- X25519 public
    private_sealed BYTEA NOT NULL,         -- sealed by master key, AAD = user id
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    rotated_at    TIMESTAMPTZ
);

-- 0032_atrest_scopes
CREATE TABLE atrest_scopes (
    id            TEXT PRIMARY KEY,
    mount_name    TEXT NOT NULL UNIQUE,
    key_sealed    BYTEA NOT NULL,          -- scope key sealed by master key, AAD = mount name
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    rotated_at    TIMESTAMPTZ
);

-- 0033_atrest_recipients
CREATE TABLE atrest_recipients (
    scope_id      TEXT NOT NULL REFERENCES atrest_scopes(id) ON DELETE CASCADE,
    user_id       BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    wrapped_key   BYTEA NOT NULL,          -- scope key sealed to the user's X25519 public key
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (scope_id, user_id)
);

-- 0034_atrest_shares
CREATE TABLE atrest_shares (
    id            TEXT PRIMARY KEY,
    scope_id      TEXT NOT NULL REFERENCES atrest_scopes(id) ON DELETE CASCADE,
    owner_user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    item_kind     TEXT NOT NULL CHECK (item_kind IN ('file','dir')),
    item_id       BYTEA NOT NULL,          -- file identity from the header, or directory identity
    mount_path    TEXT NOT NULL,           -- last known plaintext path, for display and repair
    recipient_user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    can_write     BOOLEAN NOT NULL DEFAULT TRUE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at    TIMESTAMPTZ,
    UNIQUE (scope_id, item_id, recipient_user_id)
);

-- 0035_atrest_jobs
CREATE TABLE atrest_jobs (
    id            TEXT PRIMARY KEY,
    kind          TEXT NOT NULL CHECK (kind IN ('migration','rotation')),
    scope_id      TEXT NOT NULL REFERENCES atrest_scopes(id) ON DELETE CASCADE,
    state         TEXT NOT NULL CHECK (state IN ('idle','running','paused','completed','failed')),
    cursor_path   TEXT,
    files_total   BIGINT NOT NULL DEFAULT 0,
    files_done    BIGINT NOT NULL DEFAULT 0,
    bytes_total   BIGINT NOT NULL DEFAULT 0,
    bytes_done    BIGINT NOT NULL DEFAULT 0,
    last_error    TEXT,
    owner_instance TEXT,
    lease_until   TIMESTAMPTZ,
    started_at    TIMESTAMPTZ,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

- `atrest_shares.item_id` is the container/directory identity, not the path: the grant follows
  renames and moves inside the mount, and is invalidated when the item leaves the mount (identity no
  longer resolves under that scope).
- Uniqueness gives one grant per (item, recipient); revocation is `revoked_at`, kept for audit.
- Job ownership reuses the lease/fencing pattern already proven in `internal/nodelease` /
  `internal/publicationintent`, so two instances never run the same migration or rotation.

## 5. State machines

**Migration** (`kind=migration`):

```
idle ──start──► running ──pause──► paused ──resume──► running
                  │  ▲                                  │
       crash/lease lost └──────── reclaim ───────────────┤
                  │                                     │
                  ├── all files done ──► completed      │
                  └── unrecoverable ───► failed         │
```

Per file: `pending → writing (scratch name) → verifying → renaming → done`, with `skipped` for
already-encrypted files. A crash leaves at most a scratch file, reclaimed on resume.

**Rotation** (`kind=rotation`): same shape; per file `rewrap header → verify open with new key`.

**Share**: `active → revoked`; expiry is not modeled in v1.

## 6. Accounting and reporting

- Listing size = `4096 + ceil(plaintextSize/unitSize) * (unitSize+28)`.
- Free-space accounting uses on-disk size; the UI may show plaintext size for playback decisions.
- Migration progress is bytes-based, so a large file does not freeze the percentage.
- Damage reporting counts units that fail the tag and names the file, never the key.
