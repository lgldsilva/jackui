# Contracts: Encrypted Mounts

Existing media routes keep their shape; the client does not learn the on-disk format. New routes
cover shares, migration, rotation and status. All routes live under `/api` behind the existing auth
and `AdminOnly` middleware where noted.

## Existing routes (behaviour added, shape unchanged)

| Route | Change |
|---|---|
| `GET /api/local/file?mount=&path=` | decrypts when the mount is encrypted; `Content-Length` and Range use plaintext size |
| `GET /api/local/hls/*` | HLS source is the decrypted view; segments never touch the encrypted mount |
| `GET /api/local/thumb`, `/api/preview/*` | content consumed through the decrypted source, not the raw path |
| `GET /api/local/subtitles/*` | embedded and sidecar extraction use the decrypted source |
| `GET/PUT /api/local/text` | reads and writes through the container; stale `expectedModTime` still rejects |
| `POST /api/local/move`, `/promote`, `/upload` | destination encryption decides the transform |
| `GET /api/downloads`, `/api/local/browse` | listing sizes and names resolved through the name layer |
| `POST /transmission/rpc` | refuses destinations on encrypted mounts with an explicit error |

## Mount setting

`PUT /api/config` (admin) accepts the existing mount objects plus:

```json
{ "name": "Media", "path": "/mnt/storage/media", "userSubpath": false, "encrypt": true }
```

Errors (HTTP 400/409, no key material in the body):

| Code | When |
|---|---|
| `encrypt_requires_master_key` | `encrypt: true` and the master key is missing/invalid |
| `encrypt_disable_blocked` | `encrypt: false` while encrypted files exist and no migration back was run |
| `encrypt_volume_layer` | the mount path is already volume-encrypted and the flag is on |

Env equivalent: `JACKUI_ENCRYPTED_MOUNTS=Media,Archive` (CSV of mount names), plus
`JACKUI_ATREST_MASTER_KEY` (base64 of 32 bytes). Documented in `.env.example`; values never committed.

## Shares

`POST /api/local/shares` (owner, or admin)

```json
{ "mount": "Media", "path": "Movies/Heat (1995)", "recipientUserId": 7, "canWrite": true }
```

201 → `{ "id": "…", "itemKind": "dir", "itemId": "base64", "recipientUserId": 7, "canWrite": true }`

| Error | When |
|---|---|
| `share_target_not_encrypted` | the mount is not encrypted; plaintext sharing keeps using existing mount rules |
| `share_target_missing` | path does not resolve inside the mount |
| `share_recipient_not_allowed` | recipient is not allowed on the mount |
| `share_owner_only` | caller is neither owner nor admin |

`GET /api/local/shares?mount=&path=` → shares granted on an item (owner view).
`GET /api/local/shares/shared-with-me` → items shared to the caller (mount, plaintext path, rights,
owner display name). Paths that no longer resolve are reported as `stale: true` and disappear from
browsing.
`DELETE /api/local/shares/{id}` (owner or admin) → 204, effective on the next request.

Evaluation rule: for mounts with `userSubpath`, every non-owned path needs an active share whose
`itemId` matches the file identity or directory identity of the requested item or one of its
ancestors. Recipients may read and edit inside the grant; delete and re-share remain owner-only.

## Rotation

`POST /api/enc/rotate` (admin) → `202 { "jobId": "…" }`; one job per scope at a time.
`GET /api/enc/jobs/{id}` → `{ "kind": "rotation", "state": "running", "filesDone": 120, "filesTotal": 340, "lastError": "" }`
`POST /api/enc/jobs/{id}/pause`, `/resume` → state change or 409.
Rotation rewraps headers only; content is never rewritten. Completion invalidates the old key.

## Migration

`POST /api/enc/migration` (admin) `{ "mount": "Media" }` → `202 { "jobId": "…" }`
`GET /api/enc/migration?mount=Media` → job state and progress (same shape as rotation).
`POST /api/enc/migration/{id}/pause|resume` → 200/409.
Migration is idempotent and crash-safe; already-encrypted files are `skipped`, plaintext files are
converted with a verified scratch-then-rename sequence.

## Status

`GET /api/enc/status` (admin) →

```json
{
  "masterKeyConfigured": true,
  "mounts": [
    { "name": "Media", "encrypted": true, "formatVersion": 1, "recipients": 3,
      "migration": { "state": "idle" }, "plaintextFiles": 12 }
  ]
}
```

`plaintextFiles` drives the "legacy files remain readable until migrated" warning in the UI.

## Offline recovery CLI (`cmd/atrestctl`)

```
atrestctl decrypt --key-file <path> --in <encrypted-dir> --out <plaintext-dir> [--verify-only]
atrestctl export-keys --out <path>        # sealed key material for the recovery runbook
atrestctl verify --in <encrypted-dir>     # reports damaged units, no plaintext written
```

Contract: decrypt writes byte-identical files and names, refuses on a wrong/missing key before
writing anything to the output directory, and reports per-item failures without leaking key bytes.
Runs on a machine with no JackUI and no database.

## Error model (shared)

- Fail closed: any missing key, unknown format version, failed tag, or unresolved identity refuses the
  operation; there is no plaintext fallback path.
- Errors name the mount, path and item; they never include key material, nonces or ciphertext.
- Destructive operations (rotation, migration, purge of plaintext sources) require an explicit admin
  confirmation and are auditable through the job tables.
