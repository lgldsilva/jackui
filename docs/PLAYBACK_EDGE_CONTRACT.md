# Edge-local playback contract (v2)

An edge can serve a mount it has itself (a read-only Google Drive mount) instead of relaying every `/api/local` request to the primary. Implemented in `internal/edgelibrary` and `cmd/server/edge_drive.go`. Off by default: with `JACKUI_EDGE_LOCAL_PLAYBACK` false or unset, everything is relayed as before. This document does not approve enabling it in a deployment.

v2 replaces two rules of the v1 proposal, by decision of the operator on 2026-12-24:

- v1 asked for proof of the Drive account and of every file's version. v2 accepts a **checked mount** (exact point, filesystem type, source, root, read-only) behind a **read-only credential**. The check does not prove which account is mounted, and a file replaced on Drive during playback is not detected as another version.
- v1 asked for an explicit node choice per session. In v2 the node that receives the request serves its own libraries; there is nothing to choose.

## Who answers

| Request on the edge, flag ON | Library of this edge | Any other mount |
|---|---|---|
| GET `/api/local/` `list`, `walk`, `file`, `thumb`, `transcode`, `transfer-status`, `play`, `probe`, `audio/*`, `sidecars`, `sidecar`, `subtrack`, `subtitles/auto*`, `hls/*` | edge | primary |
| GET `/api/preview/*` with `mount` | edge | primary |
| POST `/api/local/play/batch` (one mount per batch) | edge | primary |
| POST `/api/local/playback` | edge, when `sourceMount` names the library | primary |
| GET `/api/local/mounts` | primary; this edge's own list when the primary is unreachable or takes over 4 seconds | same |
| GET/PUT `/api/mounts` (admin) | primary | primary |
| Every other route, every mutation, the whole-file cache, `duplicates`, `hidden` | primary | primary |

`sourceMount` is deliberately not called `mount`: the access guard would judge the mount's root, which an account with a single released subfolder may not open. An HLS segment request without `mount` is a 503: nobody can tell which node holds its session.

A library that cannot be served is a **503, never a silent relay**: not published by the primary, published under another path or library id, ambiguous name, no `playback_points`, mount missing, writable, replaced or with a nested mount, or an audience nobody could read for one minute.

## Who may see it

The primary is the only authority. It publishes every mount that carries a `playback_library_id` in the table `edge_libraries` (`allowed_users`, `restricted`, `user_subpath` and the key its folder rules are stored under): at boot, right after `PUT /api/mounts`, and every minute. The edge reads the table every 5 seconds, from its replica when the primary database is down. The audience in the edge's own config file is ignored.

After that the edge runs the same handlers, access policy (`internal/access`), hidden-folder curtain and path resolver as the primary. The policy is skipped only for requests the primary will answer (`access.Service.RelayLocal`).

A revocation made on the primary therefore reaches an edge within about 5 seconds, plus replication delay when it reads the replica. If the primary cannot write the table it logs `Edge libraries: publish failed` and tries again every minute; until then the edge keeps the previous audience.

## Configuration

On **both** nodes the mount needs the same `name`, `path` and `playback_library_id` (YAML only; `JACKUI_EXTERNAL_MOUNTS` cannot carry them). Same name and path also keep progress, history and hidden folders. On the edge, add the filesystems it must find:

```yaml
external:
  disable_local_cache: true   # rclone already caches; the default is a 50 GB copy
  mounts:
    - name: Google Drive
      path: /mnt/gdrive
      playback_library_id: gdrive
      playback_points:
        - path: /mnt/gdrive/films     # exact mount point in the container
          source: "gdrive-ro:Films"   # third field from the end in /proc/self/mountinfo
          # fstype: fuse.rclone       # default
```

Only the points above or below the requested path are checked, so one broken remote does not close the others; listing their common parent needs all of them. Deploy the primary first: it creates the table (migration 0044). A page opened before the edge was updated must be reloaded to play from its library.

To go back, turn the flag off **on the edge**. Do that before returning the primary to a version without this feature: such a primary no longer updates `edge_libraries` (and drops `playback_library_id` on the next save), so an edge left on would keep serving the last audience it published, revoked accounts included.

Known limits: a file moved, renamed or deleted through the primary may take about a minute to change on the edge (rclone's `--poll-interval`). Local transcodes share the edge's `JACKUI_HLS_MAX_SESSIONS` with torrents. The two conversion slots of the edge already bound what its processor encodes, so leave that variable at its default there: at 1, changing the audio track of a playing video, or a second viewer whose file only needs repackaging, is refused.

### Private Drive folders

A destination with `perUser` (migration 0045) is served by a mount placed exactly on its `seedPath` with `user_subpath: true`; the edge gets that flag from `edge_libraries` like the rest of the audience, and needs the same path as the primary. Both nodes read the private paths from PostgreSQL (`publication_private_roots`) at boot and every 5 seconds: no other mount shows them, not even the one above (`/mnt/gdrive`), and until the first read succeeds the node serves no local file at all. Deploy both nodes before turning `perUser` on: an older binary does not know the rule and would show the folder through a parent mount.

## Identity and compatibility for hide/progress

Current local hidden state is `hidden_local_paths(user_id, mount, path)`. Handler logic normalizes mount-relative paths (`filepath.Clean("/"+path)`, remove leading slash), while `UserSubpath` paths are scoped for resolution and stripped for user-facing entries. Hidden state is user-specific and mount-alias-specific. The code does **not** establish a logical Drive object/version identity or cross-alias equivalence.

For v1 compatibility:

1. Do not migrate or rewrite existing hidden rows. Continue checking legacy `(user_id, exact mount alias, normalized user-facing path)` on every local read, on both nodes, fail closed if the hidden-state read errors, and preserve admin/reveal semantics as currently implemented.
2. Do not merge aliases automatically. Two aliases that resolve to the same Drive object can have separate old hidden rows. Treating them as one logical asset could reveal an item formerly hidden under one alias; this is a security-sensitive conflict, not a safe automatic migration.
3. Candidate future stable identity is `(library_id, provider_object_id, provider_version)` with user ID for user-specific state. Relative path is a fallback only when provider object identity/version is unavailable and must not claim alias equivalence. Version semantics and stable provider IDs require operational/provider validation.
4. Local playback does derive a library identity from `(mount,path)`: `internal/handlers/local/local_play.go`'s `localInfoHash` encodes both values into a `local-...` pseudo-hash, and `upsertLocalLibrary` uses it as `library.InfoHash`. Thus the local library/watched/progress identity is alias- and path-specific, not provider-object-specific. Preserve this exact identity in v1; do not merge aliases or rewrite existing rows. A later migration must inspect library consumers and prove one-to-one provider object/version mapping, otherwise retain existing rows and require explicit user reconciliation.
5. Any future migration must be additive, reversible and conflict-reporting: shadow-read both representations, compare without destructive rewrite, test same object under aliases and across users, then separately approve cutover. Rollback must resume old reads without deleting either identity.

This compatibility approach avoids a migration but does **not** solve alias equivalence. That limitation must be shown to users/operators; never imply hidden state follows a Drive object across aliases.

## Isolated provider verification and intent journal (not wired to production)

`internal/publicationverify` provides a provider interface and disposable fixtures for exact account/object/version/size/full-SHA-256 verification. It checks metadata before and after a bounded complete read, requests the exact immutable version, and fails closed on identity/version/size/digest mismatch or provider errors. The interface contract requires account-scoped lookups, exact-version reads and cancellation support.

`internal/publicationintent` defines a PostgreSQL-backed additive model in tables isolated from `downloads` and `pending_transfers`. An intent is created from a logical local `asset_id` + immutable `asset_version`, logical `destination_id`, idempotency key, source node/path, size and an explicitly named source digest algorithm (`md5`, `sha1`, or `sha256`); no provider object ID or version is required before upload. The provider-assigned account/object ID and optional version/checksum are recorded only after upload. `remote_verified` requires an immutable remote version and explicit `exact_version_full_read` evidence with a matching digest algorithm/value; a reported provider checksum alone is not sufficient. A per-node `publication_visibility` table records independent visible/unavailable/stale observations, so visibility on one node does not imply visibility on another.

The store also has expiring PostgreSQL leases with worker-instance identity and monotonically increasing fencing tokens; transitions compare the lease, token and revision in a DB transaction. This fences stale database updates, **not** external I/O already started: provider effects cannot be undone by a lost lease. The tests use a disposable PostgreSQL database and competing OS processes to verify exclusive claims and stale-token rejection, and confirm the legacy tables remain separate. The store validates submitted evidence but cannot independently establish provider or mount truth. Digest algorithms are persisted explicitly, including the provider-common MD5 format, but MD5 is not collision-resistant and a provider-reported checksum is never treated as a full-read verification. Since then the branch added code for a Google Drive adapter (`internal/publicationdrive`, tested only against a fake Drive), an idempotent-upload contract, per-destination publish grants (`publication_drive_grants`, checked by `publicationdrive.SQLAuthorizer`), a node-lease worker (`internal/publicationworker`) and disk admission (`internal/diskbudget`), but nothing in `cmd/` constructs any of it; there is still no rclone adapter, cleanup or source deletion. Without a real provider adapter proving account scope, immutable exact-version reads, the meaning/strength of its digest, and retry/idempotency semantics, publication is blocked. The current model is one immutable content object per intent; a multi-file manifest needs a separate design before publishing collections. **The migrations are not isolated from deploys:** 0012–0025 are embedded and `appdb.Migrate` applies every one of them (tables and triggers) when a primary boots (an edge only checks the schema) — the first boot of a binary that carries them changes the production schema — even though no code path a running server reaches uses them yet. Edge playback (above) uses none of this. Neither primitive establishes a real Drive guarantee or authorizes playback/publication.
