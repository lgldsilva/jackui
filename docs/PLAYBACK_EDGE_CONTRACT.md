# Edge-local playback contract (proposal v1)

Status: **design artifact; not an enablement or deployment approval**. A strict-off routing flag and explicit mount `playback_library_id` field now exist, but no verified playback service/guard is wired: selected library file/HLS reads return 503, never local bytes or primary fallback. Legacy edge relay behavior is the compatibility contract when the flag is false or unset.

## Defaults and decision boundaries

| Concern | Conservative contract | Uncertainty / alternative |
|---|---|---|
| Selection | Explicit server-side node choice for a playback session. No automatic selection, failover, or client-supplied URL. | UI/API for selection is not designed. Until it exists, legacy route stays relayed. |
| Library eligibility | Only an explicitly configured `external.mounts[].playback_library_id` → mount alias mapping is eligible. Never infer Drive from mount name, filesystem type, or path. | Field is implemented; operational mount identity/provider verification remains unavailable and blocks serving. |
| Playback capability | GET/HEAD only, reads only; no mutation, cache-control mutation, upload, move, promote, delete, prefetch, or cleanup on the playback capability. | Some existing GET endpoints can trigger compute/cache effects (transcode/HLS); their resource budgets and cancellation need explicit testing. |
| Failures | Fail closed / temporary unavailable (503) for requested node not eligible, mount unhealthy, or object unavailable. Never silently relay/fail over to another node. | Whether transient failures should retry on the *same* node is open; default no implicit retry to another node. |
| Seeding / workers | None. No worker, seeding, download ownership or publisher behavior is changed. | Out of scope for this contract. |
| Edge playback flag | `JACKUI_EDGE_LOCAL_PLAYBACK` defaults false; strict boolean parsing rejects invalid values. Flag false/unset preserves legacy relay. Flag true only classifies explicit library file/HLS reads and currently fails them closed with 503 because the serving guard is absent. | No playback bytes are served locally by this slice. |
| Whole-file prefetch | `external.disable_local_cache: false` by default; `true` or `JACKUI_DISABLE_LOCAL_CACHE=true` disables the dedicated whole-file cache. `local_cache_gb: 0` retains its existing 50 GiB default and is not an off switch. | Implemented as a separate runtime setting; this does not disable rclone VFS cache, HLS output, or OS page cache. |

## Route matrix

“Local” below means local to the request-serving node and eligible only for a configured library mount under the opted-in playback capability. For non-library mounts, preserve the current primary relay. Existing authenticated route middleware and handler-level mount ACL, `UserSubpath`, hidden-path gate and path resolver remain mandatory on either node. Media tokens remain GET/HEAD-only and must retain principal/user scope; no token may appear in redirects or logs.

| Method / route family | Library mount, flag OFF | Library mount, flag ON + explicitly selected edge | Other mount, either flag | Mutation / non-playback treatment |
|---|---|---|---|---|
| GET `/api/local/mounts`, `/list`, `/walk` | Legacy relay | Local list only if mount is eligible; do not disclose other node mounts | Legacy relay | GET is data exposure; existing auth/ACL/censoring required. |
| GET `/api/local/file`, `/thumb`, `/sidecar`, `/audio/*`, `/probe`, `/play`, `/subtrack`, `/subtitles/*` | Legacy relay | Serve via edge `Browser.ResolvePathFor`/`ResolvePath`; preserve Range/HEAD, security headers, ACL, hidden curtain and user scope | Legacy relay | `play`/transcode/subtitle helpers may consume CPU/cache: conservative limits and abort behavior required. |
| GET `/api/local/hls/*` | Legacy relay | Session and all manifests/segments pinned to same selected edge; cache/session key includes verified object identity+version and principal | Legacy relay | No cross-node manifest/segment fallback. Existing route-level auth and hidden gate stay. |
| GET `/api/preview/*` with `mount`+`path` | Legacy primary relay (current `relayMountPreview`) | Local only for eligible library mount, after same hidden/ACL checks | Legacy primary relay | `hash` torrent previews remain local as today, not part of library routing. |
| GET `/api/local/hidden`, `/api/local/duplicates`, `/api/local/transfer-status`, cache status | Legacy relay | **Do not localize in v1**; continue relay (metadata/progress is shared/global or stateful) | Legacy relay | Read-only classification alone does not make these node-local playback APIs. |
| POST/PUT/PATCH/DELETE under `/api/local/*` (including hidden updates, cache start/delete, promote, move, rename, upload, cleanup, play batch) | Legacy relay | **Always legacy primary relay**, irrespective of selected playback node | Legacy relay | Never expose through playback capability; preserve existing primary authorization. |
| `/api/downloads/*`, `/api/transfers/*`, `/api/promote/*`, `/api/events`, `/api/stream/art/*` | Legacy relay | Legacy relay | Legacy relay | No changes to ownership, queue, art persistence or singleton tasks. |
| Other stream/torrent routes | Existing behavior | Existing behavior | Existing behavior | Not selected by the Drive playback node contract. |

Route matching must be method-aware and based on parsed query fields; never a broad `/local/*` local proxy. Current `LocalHLSMaster`/`segURLBuilder` emits both `mount` and `path` on each `/api/local/hls/seg` URL; `playback` alone is only a client-generated HLS session-isolation ID, not node selection, object identity, or authorization. With the edge flag on, any local HLS segment request missing `mount` or `path` returns 503 rather than relay; with flag off it preserves legacy relay. Torrent HLS (`/api/stream/hls/...`) is a distinct route family. Any route not explicitly listed as eligible remains legacy-routed. Current code changes only the handling of explicitly configured file/HLS reads when the edge flag is true: those return 503 until a guard/serving implementation exists; they do not reach local handlers or fall back to primary.

## Identity and compatibility for hide/progress

Current local hidden state is `hidden_local_paths(user_id, mount, path)`. Handler logic normalizes mount-relative paths (`filepath.Clean("/"+path)`, remove leading slash), while `UserSubpath` paths are scoped for resolution and stripped for user-facing entries. Hidden state is user-specific and mount-alias-specific. The code does **not** establish a logical Drive object/version identity or cross-alias equivalence.

For v1 compatibility:

1. Do not migrate or rewrite existing hidden rows. Continue checking legacy `(user_id, exact mount alias, normalized user-facing path)` on every local read, on both nodes, fail closed if the hidden-state read errors, and preserve admin/reveal semantics as currently implemented.
2. Do not merge aliases automatically. Two aliases that resolve to the same Drive object can have separate old hidden rows. Treating them as one logical asset could reveal an item formerly hidden under one alias; this is a security-sensitive conflict, not a safe automatic migration.
3. Candidate future stable identity is `(library_id, provider_object_id, provider_version)` with user ID for user-specific state. Relative path is a fallback only when provider object identity/version is unavailable and must not claim alias equivalence. Version semantics and stable provider IDs require operational/provider validation.
4. Local playback does derive a library identity from `(mount,path)`: `internal/handlers/local/local_play.go`'s `localInfoHash` encodes both values into a `local-...` pseudo-hash, and `upsertLocalLibrary` uses it as `library.InfoHash`. Thus the local library/watched/progress identity is alias- and path-specific, not provider-object-specific. Preserve this exact identity in v1; do not merge aliases or rewrite existing rows. A later migration must inspect library consumers and prove one-to-one provider object/version mapping, otherwise retain existing rows and require explicit user reconciliation.
5. Any future migration must be additive, reversible and conflict-reporting: shadow-read both representations, compare without destructive rewrite, test same object under aliases and across users, then separately approve cutover. Rollback must resume old reads without deleting either identity.

This compatibility approach avoids a migration but does **not** solve alias equivalence. That limitation must be shown to users/operators; never imply hidden state follows a Drive object across aliases.

## Security, boot and failure contract

- Flag off or absent: preserve current route registrations/relay behavior; primary local routes unchanged.
- Flag on: validate edge role, explicit library mapping, no duplicate/ambiguous mount aliases and safe path root; require the configured mount to be present and verified read-only before declaring local capability healthy. A missing/unverified mount is unavailable, not a reason to fall back to primary. The isolated `internal/mountcheck` helper checks exact mountpoint plus configured filesystem type/source/root, read-only flags, and rejects any nested mount beneath the protected path; it is not wired into startup.
- Mountcheck identity is not Drive-account authentication. A matching filesystem type/source/root does not prove which cloud account is mounted, what objects it exposes, or that Drive credentials remain authorized. Those require an independent provider/account check and controlled deployment identity; do not infer them from `/proc/self/mountinfo`.
- Mountinfo verification is a point-in-time snapshot and does not lock the mount. `VerifyOpenFileMount` compares an already-open descriptor's kernel `mnt_id` to the verified mount ID, narrowing path replacement between check and open, but does not prevent remount/detach, prove the open's account identity, or guarantee immutability. The caller must retain the descriptor and use it for I/O. Edge playback remains blocked until mount changes are prevented at the OS/container boundary (including no untrusted `CAP_SYS_ADMIN`), descriptor binding is used at open, read-only is enforced independently, and provider identity/auth is separately verified.
- Playback continues through the existing auth middleware and handlers; never weaken auth because requests are media-tagged. Preserve JWT username for `UserSubpath`, owner/user ACL, hidden-path gate, symlink/traversal defenses, Range semantics, `nosniff`/CSP on active content.
- Session selection is server-approved and immutable for the session. Range, HLS manifest/segments, previews and subtitles use the same selected node and object version. If version cannot be pinned/verified, do not claim version-consistent playback; return unavailable rather than serve stale bytes.
- Only read-only mount + application route separation; no direct Drive writes, local prefetch workers, Drive client credentials, or seeding are introduced by this feature.
- A failed hidden-state/ACL lookup denies access. Avoid node URLs/tokens in Location headers, errors and logs. Logs sanitize user-controlled mount/path values.

## Required regression tests before enabling

1. Table-driven method × route tests: flag off preserves exact relay; flag on localizes only eligible GET/HEAD; every mutation and every unlisted GET remains relayed; missing/invalid/ambiguous alias fails closed.
2. Primary behavior remains unchanged. Edge absent mount/unhealthy mount returns unavailable and never contacts primary as fallback; other mount still relays.
3. Authentication matrix: anonymous, normal user, admin, media-token GET/HEAD, media-token mutation, expired/disabled user; no unauthorized request reaches either node. Verify `UserSubpath` isolation and mount ACL on both serving nodes.
4. Hidden gate: hidden path blocks list, direct Range, preview, HLS manifest/segment, subtitle/sidecar. Hidden DB failure blocks reads. Same path for different users stays isolated; aliases do not silently share legacy hidden state.
5. Path barrier tests: traversal, absolute path, symlink escape, encoded separators, mount alias collision. Security headers and Range/206 behavior remain intact.
6. HLS/preview/subtitle session pinning: node and version remain fixed across master/variant/segment/Range; no cross-node fallback; replacement-at-same-path behavior tested with warm/cold cache.
7. Boot/read-only health: flag false does not require a mount; flag true with absent, writable or wrong-identity mount stays unhealthy; remount recovery does not start workers or mutate content.
8. Resource tests for HLS/transcode and cache: conservative concurrency/space ceilings, cancellation and mount loss. No full-file prefetch or unbounded cache is assumed disabled by a zero-valued setting.

## Isolated provider verification and intent journal (not wired to production)

`internal/publicationverify` provides a provider interface and disposable fixtures for exact account/object/version/size/full-SHA-256 verification. It checks metadata before and after a bounded complete read, requests the exact immutable version, and fails closed on identity/version/size/digest mismatch or provider errors. The interface contract requires account-scoped lookups, exact-version reads and cancellation support.

`internal/publicationintent` defines a PostgreSQL-backed additive model in tables isolated from `downloads` and `pending_transfers`. An intent is created from a logical local `asset_id` + immutable `asset_version`, logical `destination_id`, idempotency key, source node/path, size and an explicitly named source digest algorithm (`md5`, `sha1`, or `sha256`); no provider object ID or version is required before upload. The provider-assigned account/object ID and optional version/checksum are recorded only after upload. `remote_verified` requires an immutable remote version and explicit `exact_version_full_read` evidence with a matching digest algorithm/value; a reported provider checksum alone is not sufficient. A per-node `publication_visibility` table records independent visible/unavailable/stale observations, so visibility on one node does not imply visibility on another.

The store also has expiring PostgreSQL leases with worker-instance identity and monotonically increasing fencing tokens; transitions compare the lease, token and revision in a DB transaction. This fences stale database updates, **not** external I/O already started: provider effects cannot be undone by a lost lease. The tests use a disposable PostgreSQL database and competing OS processes to verify exclusive claims and stale-token rejection, and confirm the legacy tables remain separate. The store validates submitted evidence but cannot independently establish provider or mount truth. Digest algorithms are persisted explicitly, including the provider-common MD5 format, but MD5 is not collision-resistant and a provider-reported checksum is never treated as a full-read verification. Since then the branch added code for a Google Drive adapter (`internal/publicationdrive`, tested only against a fake Drive), an idempotent-upload contract, a node-lease worker (`internal/publicationworker`) and disk admission (`internal/diskbudget`), but nothing in `cmd/` constructs any of it; there is still no rclone adapter, cleanup or source deletion. Without a real provider adapter proving account scope, immutable exact-version reads, the meaning/strength of its digest, and retry/idempotency semantics, publication is blocked. The current model is one immutable content object per intent; a multi-file manifest needs a separate design before publishing collections. **The migrations are not isolated from deploys:** 0012–0024 are embedded and `appdb.Migrate` applies every one of them (tables and triggers) when a primary boots (an edge only checks the schema) — the first boot of a binary that carries them changes the production schema — even though no code path a running server reaches uses them yet. No provider credentials, mount identity proof, or edge playback wiring exists. Neither primitive establishes a real Drive guarantee or authorizes playback/publication.

## Unresolved human/operator decisions (must remain explicit)

- Which exact Drive mount/library is approved on each node, and what operational evidence proves the mount identity and read-only enforcement at both FUSE and container layers?
- Is the proposed flag name/configuration accepted, and what numeric HLS/transcode/cache/concurrency budgets are approved after baseline measurement?
- Does the Drive provider expose a stable object ID and version usable for active-session/cache binding? What is the safe behavior when version is unavailable?
- How should users explicitly choose a node/session and see an unavailable result? No automatic or silent failover is proposed.
- Which alias equivalence, if any, is intended for existing hidden state? Current conservative contract deliberately does not merge aliases.

No production enablement, mount configuration, or worker activation is authorized by this document.
