# Distributed Drive plan — review findings and amendments

Status: three independent reviews received; amendments below are normative alongside `PLAN_DISTRIBUTED_DRIVE.md`. Third-round amendments have not been independently re-reviewed. No production changes.

## Critical amendments

1. Read-only playback is a narrowly scoped capability, not wholesale registration of local routes: existing routes include delete, upload and promote. Preserve ACLs, hidden content and `UserSubpath`; constrain media tokens. Route Range, HLS manifest and segments, preview and subtitles to the selected node for the life of the session. No arbitrary destination URLs, and no silent cross-node fallback.
2. Owner scope applies to **all physical operations**, not just queue listing: startup reconciliation, transfer records, move recovery, dedup/link, recheck, seed stop, cancel and batch; global lists may remain globally visible only with authorization. An expired lease never authorizes taking over files on another disk. Reject all commits with stale fencing generations; also reconcile remote side effects that fencing cannot undo.
3. Existing global dedup `(user, hash, file_index)` can silently return a job assigned elsewhere. In the pilot return an explicit conflict instead; document and test any later duplicate policy. Preserve user quota semantics.
4. A Drive publication must have a durable idempotent intent keyed by asset and version, per-file sizes and full supported digests, remote object IDs and ownership. Verify each remote file using a full supported remote hash or an explicitly approved full-read verification, not the existing partial content fingerprint. Separate verified remote existence from visibility in each cached mount. Recover from crash between remote completion and database commit, and clean orphan temporary objects only after safe reconciliation. A failed or uncertain verification retains the source.
5. Publishing and seeding are separate. During the pilot only authorized public torrents; private trackers remain on the primary pending an explicit policy and tested exclusivity across downloads, playback, restart and all seed paths. Do not seed from the Drive FUSE mount and do not delete source merely because publication completed; retention depends on the approved seeding policy.
6. Mount read-only at both rclone and container layers for playback; separate playback credentials from publication credentials. Explicitly validate FUSE identity and fail closed if absent. Read-only standby is not a writable queue. Stop worker on lost DB lease, but do not claim this cancels already-started external I/O.
7. Roll back by disabling capabilities and new assignments, preserving schema and compatible binaries, intents and files; drain or pause ARM work. Never roll back to an old globally scanning worker while ARM-owned jobs exist. Any destructive migration rollback requires a separately tested runbook.

## Second review — mandatory design and acceptance amendments

1. Before any pilot, block all legacy direct Drive writes on **both nodes**, including selection, promotion, uploads, moves and pending-operation recovery. Validate absent mount, mid-operation mount loss and rollback without reopening bypass paths. Read-only mount and container permissions are defense in depth, not substitutes for application guards.
2. The publication contract must independently verify and persist the identity and content of the **final object**, not merely a temporary upload. Define provider-supported idempotency and collision handling; demonstrate retry after successful remote operation with lost response, crash before database commit and multifile partial visibility. If provider semantics cannot guarantee this, keep publication disabled until an alternative is approved. Never expose a partial collection as complete.
3. Fencing rejects stale database commits but does not stop already-started external effects. Inventory each effect (torrent peer traffic, filesystem changes, Drive operations, notifications, seeding) and specify prevention, cancellation or isolation and reconciliation after ownership loss. Freeze an active worker, invalidate the lease, resume it, and assert observable traffic, files, events and remote state, not only SQL updates. If an effect cannot be safely isolated, fail closed.
4. Before playback implementation, define a method × route × library × flag matrix covering boot, local read-only Drive routes, relay for other mounts, denied mutations, and restoring legacy relay with flags off. Extend legacy edge route tests.
5. Map legacy `(mount,path)` hide and progress keys to the logical library identity before phase 1. Specify safe migration or compatibility lookup, conflicts and rollback. Test the same asset under different aliases and users, including hidden content, previews and HLS.
6. Define an explicit producer/reader/reconciler version matrix for jobs and publishing intents; legacy transfer reconciliation may discard unknown types. Test upgrade and feature-flag rollback with uploads pending and ARM jobs paused; never run an incompatible old reconciler or worker against new records.
7. Distinguish job deduplication from tracker announce exclusivity. Cover different files in the same torrent, users, streaming, recheck and reseeding, using only an isolated controlled tracker with synthetic credentials. Private tracker support remains disabled until policy and tests pass.
8. Before independent playback, map network namespaces and credential boundaries for host-side FUSE, publisher, clients and torrent peers. Verify egress at the process/interface actually transferring bytes; prohibit tokens in redirects and logs and preserve node-side authorization.
9. Phase 1 uses independently prepared disposable published objects and does not depend on phase 2. Phase 2 may test deletion with disposable fixtures, never operational staging; integrated publication/visibility must pass before general rollout. The active publisher must run at the data owner to preserve the selected node's uplink, with global single-publication concurrency during the pilot.
10. For each gate record exact commands, fixture versions, output, approved numerical limits, and proof that integration tests actually ran without skips. Include build, full suite, race gate, two-node PostgreSQL integration and real E2E smoke. Parallel lanes must use separate disposable DBs, Compose project names, ports, volumes and remote test prefixes; one integrator owns the shared schema and contracts. No parallel production writers.
11. Keep internal hostnames, addresses, capacities and inventory details outside versioned documents; maintain them only in the authorized operational inventory. Re-measure before rollout.

## Third review — mandatory amendments (not yet independently re-reviewed)

1. Before blocking the legacy Drive path, inventory affected active and pending operations with authorization. Exercise a transition that drains or pauses them, preserves their data and provides a local alternative or obtains explicit user approval for interruption. The read-only pilot and its rollback must not silently disrupt existing jobs or re-enable unsafe writes.
2. Isolate staging from user-facing deletion, modification and cleanup; enforce a reservation across all mutation paths until publication and approved retention policy permit release. Bind the manifest to an immutable source version. Test delete, cancel and cleanup races during uncertain publication and retain the only copy.
3. Bind playback session, Range requests, HLS and all cache keys to the verified object identity **and version**, not only path or node. Test replacement at the same path under warm/cold caches and active sessions. When the requested verified version is not visible at a node, return temporary unavailable rather than serving stale bytes. Confirm implementation feasibility and provider version semantics before promising this property.
4. DB restore is a fenced recovery operation: isolate all writers and external operations first; invalidate pre-restore leases using an epoch or equivalent that cannot regress with the restored snapshot; reconcile node-local staging, publication intents and remote objects; then explicitly authorize resumption and cleanup. Test snapshot rollback with in-flight uploads and stale workers. The durability and storage of the recovery epoch must itself survive the restore.
5. Bind request principal to authorization for the logical write destination at enqueue and at publication execution/retry under an explicit revocation policy. Test cross-user destinations, aliases and permission revocation during a pending intent; reject or pause safely and retain staging.
6. Phase numbering: the main plan's phase 2 (safe publisher) equals review phase 2B; phase 3's ownership/fencing preparation equals review phase 2A. The integrated ARM canary requires successful isolated gates for main phases 1, 2 and 3, and only then may selected pilot users initiate ARM jobs. Main phase 4 is UI/general rollout; no dependency on a publisher for read-only phase 1 fixtures.

## Updated sequencing

- Phase 0 defines measurable p95 startup/seek/publication, CPU, RAM, space and egress limits, codec support, alerts and a tested DB restore/flag-based rollback.
- Phase 1 uses existing media and read-only Drive mounts. Separately verify the traffic counters of both nodes, not merely successful playback; test authorization failures and cold/warm cache.
- After phase 0 contracts, develop phase 2A ownership/fencing and phase 2B durable publisher in parallel in isolated worktrees. Their deployment remains gated. Apply additive schema/backfill and compatible binaries on primary first. Validate backfill counts before enabling any ARM assignment.
- Integrated ARM canary requires phases 1, 2A and 2B: one authorized public torrent and bounded resource budget. Exercise each download-node × playback-node combination, multifile, concurrent upload/playback, reboot, DB/Drive/mount faults, disk full and failures between remote confirmation and DB commit. Do not expose ARM downloads as generally available before the complete workflow passes.
- UI rollout follows the integrated canary. Expose health and explicit node choice; surface publication and visibility separately. Block new ARM jobs and drain/pause existing ones on rollback.

## Minimal contracts requiring design validation

- `Nodes`: server-authorized node IDs, health and supported capabilities; no user-supplied target URLs.
- `Queue.Enqueue`: owner node, logical destination, idempotency key and explicit duplicate/conflict semantics. Worker `Claim/Renew/Commit` uses node ID and fencing generation.
- `Publisher`: durable intent and per-file manifest, temporary object strategy, single-writer/collision protocol, verified completion and reconciliation.
- `Playback.Resolve`: authorize user and node for an asset/version, check node-local visibility, and pin session to that node. Object published but not locally visible yields a temporary unavailable status rather than silent fallback.

## Residual risks

Google quota, revocation, API consistency and later deletion remain possible after verification. PostgreSQL writer remains a shared dependency. ARM disk loss before remote verification can lose its staging copy. Fencing cannot undo external writes already started; orphan cleanup requires a safe reconciler. Simultaneous cold-cache playback, upload and transcoding can still overload ARM. Moving playback between nodes requires a new session.

## Review audit

- Review 1, `openai-codex/gpt-6.2-sol`: REQUEST_CHANGES; static source inspection, no production tests. Findings incorporated above. Original artifact: `/home/lgldsilva/.pi/agent/sessions/--home-lgldsilva--/subagent-artifacts/fc5bebe3-c7d9-40d6-a254-4dd73a100d79_reviewer_output.md` (local, not a portable project dependency).

- Review 2, `openai-codex/gpt-6.2-sol`: REQUEST_CHANGES; static inspection; 10 blocking and 1 minor findings. Amendments recorded above; independent re-review pending.

- Review 3, `openai-codex/gpt-6.2-sol`: REQUEST_CHANGES; 5 medium and 1 minor critiques; amendments recorded above but not independently re-reviewed. Three-review cap reached: unresolved gate, not zero critiques.
