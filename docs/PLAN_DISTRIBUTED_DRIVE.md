# Distributed JackUI downloads and Google Drive playback — proposal

Status: **draft; review and explicit operational approval required**. Read together with the normative review amendments in [PLAN_DISTRIBUTED_DRIVE_REVIEW.md](PLAN_DISTRIBUTED_DRIVE_REVIEW.md). No production configuration is changed by this document.

## 1. Objective

Allow a user to select the ARM edge or homeserver independently for torrent downloads and for playback of a shared Google Drive media library. Peer traffic and Drive transfers should use the selected node's network. Preserve existing homeserver downloads, shared state, security and data; never claim a cloud upload is complete without independent confirmation.

## 2. Ordered priorities

1. Preserve data, credentials, service availability, authorization and tracker rules.
2. Ensure exactly one live owner of each job and safe recovery under failure.
3. Bound resource use and make node and transfer state observable.
4. Deliver independent-node playback, then downloads, then seamless selection.

## 3. Constraints and non-goals

- No second worker on the shared queue until ownership and fencing are deployed everywhere and tested. Never make the edge a primary as a shortcut.
- No silent failover of a job to another node; local staging is not shared. No duplicate torrent or private-tracker announcements unless explicitly authorized and safe.
- No source deletion before independently verified cloud publication; filesystem close, fsync, rename, or JackUI completion is not cloud confirmation.
- Separate mounts and caches per node. No concurrent writers for the same logical destination; no credential material in repository or logs.
- Offline operation with primary database unavailable is not promised. No changes to production before an approved operational runbook and rollback.
- Streaming a file from Drive and torrent streaming are distinct workflows and must not be conflated.

## 4. Context and assumptions

The production topology includes a primary and an ARM edge sharing a database. Storage capacity, deployed versions, existing mounts, network routes and account ownership require revalidation from the authorized operational inventory before changes. The edge currently relays downloads and local media to the primary. Source: `cmd/server/routes.go`, `internal/config/node.go` and `internal/downloads/move.go`.

Open decisions: manual versus automatic node selection; maximum ARM file size/concurrency and disk reserve; seeding policy and tracker constraints; desired behavior if homeserver/primary database is down; acceptable Drive account and library folder; playback address and network exposure; retention of local staging; acceptable resource and performance budgets. Defaults below are conservative pilot assumptions, not user commitments.

## 5. Phases, dependencies and gates

### Phase 0 — Baseline, decisions and contracts

1. Measure effective free capacity and usage for ARM root, /storage and all container paths; map torrent staging, HLS, local prefetch, VFS cache, databases and logs. Measure baseline network routes, per-interface traffic, CPU/RAM and playback behavior.
2. Verify mounted filesystem identity inside the container, permissions and propagation during remount. Identify exact image, runtime configuration, auth, Drive quota/account and filesystem support without exposing secrets.
3. Agree node identity, task and upload state machine, source retention, library identity (`library_id` plus normalized relative object path or Drive ID), collision policy, authorization, cache visibility and version compatibility. Specify central DB failure policy and migration/rollback. Define measurable resource budgets and test media.
4. Decide acceptance thresholds and deployment windows; document how to block writes when a mount is absent and how to restore the current relay behavior.

Gate: approved decisions and measured baseline; record unknowns and prohibit unsafe operations until closed.

### Phase 1 — Drive playback on each node, read-only

1. Configure independent read-only mount and persistent, isolated cache on ARM, no production write access; use a safe filesystem path, startup ordering and verified mount health.
2. Extend edge routing to serve local media using node-local mount, with no change to ownership of downloads or singleton tasks. Include local browser, preview, direct Range, HLS session affinity, subtitles, ACLs and hidden content.
3. Disable or bypass whole-file prefetch with a verified supported mechanism; `local_cache_gb=0` means default, not off. Bound all caches including HLS; start VFS at 4–6 GiB only as a test target, not a hard cap. Abort on free-space floor.
4. Test both nodes independently with authorized media, including 206/seek, HLS, subtitles, restart, mount loss/recovery and visibility of an independently published disposable fixture. Measure Drive-to-node and node-to-client flows, CPU, RAM and disk; verify media bytes do not transit the homeserver when ARM selected.

Gate: verified behavior and approved numerical budgets; revert edge media routes and mounts if tests fail. A read-only mount still incurs network/API/cache use.

### Phase 2 — Safe publish protocol

Prerequisite to deleting local staging or claiming upload completion, regardless of where downloads execute.

1. Specify durable states: staged, publishing, remotely verified, published, failed/retry; persist ownership, destination and recovery information.
2. Implement a publisher that transfers from local staging using the Drive API/rclone remote rather than treating FUSE writeback as confirmation. Use isolated temporary object naming, explicit collision/duplicate policy and a per-destination single-writer mechanism; verify size and supported remote checksum, or a documented stronger verification fallback, before deleting source. Never treat a mere matching filename as proof.
3. Recover across crash/restart, partial uploads, quotas, credentials, network loss and cancellation. Establish who can publish and how another node detects new files; avoid assumptions of immediate FUSE metadata visibility.
4. Validate source-retention guarantees with injected failures; publish same-name and simultaneous-write attempts; verify upload integrity and no premature delete. Keep staging when verification is inconclusive.

Gate: all failure cases preserve at least one complete copy; demonstrate remote verification and repeatable recovery. Initially allow a single active publication globally; the publisher executes on the owning node so that node supplies upload bandwidth. Concurrent publication requires explicit coordination and the same guarantees.

### Phase 3 — Node-owned downloads

Prerequisites: approved schema and mixed-version deployment design, phase 2 publication guarantee, disk admission budgets.

1. Add stable `node_id` and ownership to existing jobs and transfers; backfill existing work to homeserver. Scope scheduler, mutation endpoints, reconciliation, recovery, events and path resolvers to owner. Decide duplicate torrent semantics; cover the existing uniqueness constraint.
2. Design crash-safe job ownership with database-backed lease and fencing or equivalent, including clock/expiry, renewals, split-brain, node identity duplication and paused/lost nodes. No automatic takeover of inaccessible local staging. Ensure guard applies to background workers, not just HTTP.
3. Gate admission on writable DB, healthy storage and actual free space with reservation for torrent staging, publication, playback, HLS and concurrent services; prevent overcommit. Initially one ARM download, size bounded by measured free capacity and operator reserve. Define safe behavior for sparse/preallocated files.
4. Keep tracker/passkey and seeding policy explicit; avoid concurrent tracker announcements from two IPs. Integrate phase 2 publisher without moving a sole copy into an unverified FUSE cache.
5. Test concurrent workers and separate filesystems against one real PostgreSQL: enqueue, pause, cancel, restart, lease loss, split brain, read-only database, moving/upload interruption and disk full. Assert neither node touches the other's work.
6. Roll out schema first, compatible primary binary next, then edge worker behind a disabled-by-default flag. Rollback blocks ARM assignments and drains/pauses ARM jobs; old binaries must not consume the global queue.

Gate: automated integration/regression tests, failure-injection results and a reversible deployment tested on the actual versions. No edge worker enabled before gate.

### Phase 4 — User selection and controlled rollout

1. Offer explicit node choice separately for download and playback; use server-approved node IDs, never arbitrary URLs. Show node health, available capacity, download status, publication status and unavailability.
2. Ensure node-specific destinations, events, progress and cancel actions cannot silently operate on the other node. Preserve existing authentication, per-user mount ACL and token scope.
3. Run small end-to-end downloads on each node and playback on each node, verify remote object integrity and cross-node visibility; measure full path traffic, seek, startup time, resource peaks and error handling.
4. Roll out behind flags with alerting for mount failure, DB degradation, capacity floor, publication backlog and verification failures. Provide runbook and independently exercise rollback.

Gate: E2E, regression and agreed performance/resource/security criteria pass; no deletion before verified publication; independent review resolved.

## 6. Parallel work and dependency graph

```
0 baseline/contracts ──► 1 read-only playback ─────────────────┐
          ├────────────► 2 publisher/integrity ──► 3 node jobs ─┼─► 4 UI + rollout
          └────────────► ownership design/tests ──► 3          │
```

After phase 0, playback, publisher design/isolated implementation, node ownership design/tests and observability/runbooks may proceed in parallel in separate worktrees with one writer per worktree. UI prototypes may proceed against agreed APIs, but integration depends on phases 1–3. Do not deploy a second worker or delete operational staging before phase 2 and the phase 3 gate; phase 2 may test cleanup using disposable fixtures only. Reconcile shared schema/API contracts before merging lanes; serialise migrations, rollout and production changes. Parallel execution requires operator authorization and isolated resources.

## 7. Verification and definition of done

- Automated tests per changed API and UI behavior; full regression suite and build pass. Two-node PostgreSQL integration tests demonstrate task fencing, cancellation and failure recovery with independent disks.
- Real controlled E2E: select each node to download, verify bytes received on that node; verify Drive content via a supported checksum or approved fallback; play from each node with network evidence. Record actual sizes, timings, resource peaks and thresholds against the baseline.
- Fault tests: disconnection, mount absent/remount, DB read-only, disk full, node restart, duplicate job/destination, failed remote verification and cache pressure. No data loss or cross-node task takeover.
- Security review covers credentials, ACL, node routing, tokens and tracker policy. Meet repository delivery gates; record independent review and unresolved risks.
- Deliver versioned implementation and migration, operations/rollback runbook, monitoring, test evidence and updated user documentation. A plan alone is not an implemented or tested feature.

## 8. Risks and decisions still open

There is no guarantee of torrent files larger than available ARM staging without a separately validated architecture. No cache setting guarantees a hard bound on open or dirty files. Google API limits, upload throughput, metadata consistency and auth lifetimes require measurement. Seeding from cloud storage can generate heavy reads and violate tracker/IP expectations. Shared DB or home connectivity may remain a dependency. User must approve operational changes and answer the decisions in section 4 before deployment.

## 9. Direct publication (swarm → Drive)

Each node (primary or edge) can publish a torrent file straight to a Drive destination without first downloading it to disk:

- `POST /api/publication/direct` creates one intent per file (`swarm/<hash>/<idx>`, original file name as `display_name`), owned by the node the user is on.
- The node's swarm stager opens a `publicationstream.Source` in swarm mode (vetted public trackers, PEX, optional DHT, private peer addresses blocked) whose pieces pass through a bounded LRU cache (`JACKUI_PUBLICATION_CACHE_MB`) into the resumable upload; the Executor's observed SHA-256 and the Drive readback prove the bytes as before.
- Private torrents are refused where `JACKUI_PUBLICATION_REFUSE_PRIVATE` is on (default on the edge); such a node resolves metainfo with no tracker at all.
- Cancel (`DELETE /api/publication/intents/:id`) fences the running worker through the revision; asking again restages an intent that failed before any remote object was recorded.

- Live progress is shared between nodes (migration 0039, `publication_progress`): the node running an upload writes its bytes read and speed every 5 s (`cmd/server/publication_progress_shared.go`) and removes the row when the upload ends; every node answers `progressBytes`/`rateBps` on `GET /publication/intents` and `/packs` from its own counters first, then from the other nodes' rows not older than 30 s. The Downloads card of an upload run on the edge shows the same speed, bytes and ETA on the primary.
- Listing a torrent's files on a node (the download modal) does not make that node seed it: a seed-tracker torrent is persisted in `seeds` only once it holds a verified piece there, and a persisted seed showing no data on the node for 3 gc ticks in a row, with no download row and no relocated copy, is forgotten (`internal/streamer/seed_data.go`). Before, the primary resumed such torrents at every boot and listed them as active torrents next to the Drive card of an upload the edge ran.

Known limits (follow-up issues) — all closed under #350/#356: a retry resumes from the latest SHA-256 checkpoint at or before Drive's acknowledged offset (migration 0030); the fixed swarm port is the base of a port range; a pack publishes as a Drive folder; a file a cancel left behind is trashed by the cancel-orphan sweep.

## 10. Seeding from Drive (primary only)

After a direct publication reaches `remote_verified`, its owner may keep seeding the torrent from the copy on Drive instead of from local disk. **v1 supports single-file torrents only.**

- `POST /api/publication/intents/:id/seed` (or `"seed": true` on `POST /api/publication/direct`) sets `seed_requested`; `DELETE …/seed` clears it. Refusals carry a stable `code`: `not_found` (404), `not_direct_publication` / `publication_failed` / `publication_busy` (409), `destination_not_seedable` (422: disabled or no `seed_path`), `not_granted` (403: the owner lost the destination's grant). Both routes work from either node; intents expose `seedRequested`, `seeding` and `seedError`, destinations `seedable`.
- An operator sets a destination's `seed_path` (admin `POST`/`PATCH /api/publication/drive/destinations…` `{"seedPath": "/mnt/gdrive/jackui"}`): the directory where its Drive folder is rclone-mounted **on the primary**. Only its syntax is checked (absolute, clean, no `..`, not `/`) — any node may serve the admin request; a path that is not mounted on the primary shows up as `drive copy unavailable — mount missing?` on each request.
- The primary's `publicationseed.Reconciler` (every minute) runs under a PostgreSQL advisory lock (`pg_try_advisory_lock(hashtext('jackui.publicationseed'))` on a dedicated connection, per tick), so two primaries overlapping during a start-first rollout never reconcile together:
  - stats each `seed_path` once per tick with a 5 s deadline (a hung FUSE mount is reported, never waited on; the streamer's relocated-file and completed-file stats are bounded the same way, but only for paths under a destination `seed_path` (`boundedfs.DriveMounts`; the reconciler refreshes the roots every tick, even without the lock) — local disks keep the plain stat; concurrent stats of one path share the one in flight);
  - checks `seed_path/display_name` (one path component, no symlink, regular file of `content_size` bytes);
  - requires the primary to cache the torrent's metainfo with ONE file; missing metainfo is fetched in the background (`ResolveMetainfo`, bare infohash, 90 s, one per torrent, retried at most every 10 minutes after a failure) while the request shows `torrent metadata not available yet`;
  - records a completed `keep_seeding` downloads row and links it. It reuses only a live `keep_seeding` row (the same file published to another destination); the owner's own download of the file is refused (`you already have this file downloaded; seed it from Downloads`), any other existing row too (`a download of this file already exists`);
  - pins the torrent and re-adds it so it opens on the relocated storage, which reads the copy read-only and verifies it by hash. A torrent already active elsewhere (someone streaming it) keeps its cache handle: `the torrent is in use; seeding from Drive starts when it is released`, retried every tick;
  - every tick re-checks live seeds: a missing copy or a torrent not active on the relocated storage sets `seed_error` (and re-activates it), a healthy one clears it;
  - undoes withdrawn requests (row and torrent kept while another link uses them; the torrent is only unpinned, not stopped, while another completed download or a seed-tracker needs it). A row the user removed (re-read to be sure) or stopped clears the request with `the seed's download was removed` / `the seed was stopped from Downloads`. Kept rows no intent links for 5 minutes are swept.
- Every failure lands in `seed_error` and is retried; rows with an error are scanned after fresh requests.
- `keep_seeding` rows are re-pinned and re-seeded at boot like seed-tracker torrents; the worker's lifecycle drops spare pinned torrents, and promoting such a row is refused (409) — the move would delete the Drive copy.
- Disabling a destination (or clearing its `seed_path`) stops NEW seeds only: linked seeds keep running from the mount until their owner stops them (`DELETE …/seed`) or removes the row.

Limits: single-file torrents only (`seeding from Drive supports single-file torrents only`); the metainfo may have to come from the DHT when the intent was created on the edge (`torrent metadata not available yet` until it does); the FIRST activation hash-reads the whole file from Drive (later boots reuse the persisted piece completion); reads go through rclone's cache (see §8 on cloud seeding). Rolling back migration 0027 drops `keep_seeding`, leaving those rows as plain completed downloads pointing at the mount (no longer pinned or re-seeded) — delete them by hand if unwanted.
