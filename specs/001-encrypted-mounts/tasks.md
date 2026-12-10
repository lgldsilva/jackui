# Tasks: Encrypted Mounts

**Input**: Design documents from `/specs/001-encrypted-mounts/`
**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/api.md

**Tests**: Required by the project constitution (≥ 90% line and branch on pure-logic packages,
property-based and mutation tests on business logic, `-race` on concurrency). Test tasks are part of
the plan, not optional.

**Organization**: Tasks are grouped by user story; the foundation blocks all stories.

**Increment 1 (landed on `feature/encrypted-mounts`)**: T001–T003, T005–T010, T012, T014 (real `torrent.Client` coverage now in `internal/streamer/encrypted_download_e2e_test.go`), T015 and T016. T022's scope guard now lives in `vault.Store.BootCheck`, wired by `cmd/server/init_vault.go`.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run in parallel (different files, no dependency)
- **[Story]**: US1…US5 from spec.md
- Every task names the exact repository path

## Phase 1: Setup

- [x] T001 Create `internal/atrest/doc.go` with the format contract (version, header, unit, name layer) as package documentation
- [x] T002 Add `Encrypt bool` to `ExternalMount` in `internal/config/config.go`, parse `JACKUI_ENCRYPTED_MOUNTS` (CSV of mount names) and `JACKUI_ATREST_MASTER_KEY` in `internal/config/config_env.go`
- [x] T003 Validate configuration at boot in `internal/config` (master key = base64 of 32 bytes when any mount is encrypted; refuse enable/disable transitions that would orphan data) plus tests in `internal/config/*_test.go`
- [x] T004 Document the new variables in `.env.example` (names only, no values) and `docs/`

## Phase 2: Foundational (blocking for every story)

- [x] T005 [P] Implement header seal/open in `internal/atrest/header.go` (magic, version, sizes, file identity, wrapped file key, AAD) with round-trip, tamper and unknown-version tests
- [x] T006 [P] Implement the unit codec in `internal/atrest/unit.go` (fresh random nonce per seal, tag verification, damage errors) with property tests for arbitrary offsets and lengths
- [x] T007 Implement the plaintext view in `internal/atrest/view.go` (`io.ReaderAt` + `io.ReadSeeker`, decrypted-unit cache, sparse-unwritten-unit semantics) with tests for seek/read patterns and last-unit trimming
- [x] T008 Implement the writer in `internal/atrest/writer.go` (unit merge for sub-unit writes, seal on completion, `Sync`, no seal-then-rewrite with the same nonce) with `FuzzCrashResume`
- [x] T009 [P] Implement the name codec in `internal/atrest/names.go` (keyed digest per parent identity, sealed directory marker, sealed per-directory index, listing) with long-name, non-ASCII and case-difference tests
- [x] T010 Implement the vault keystore in `internal/vault/keys.go` (master key, per-user X25519 identity, mount scope key, wraps, HKDF subkeys) with unit tests and property tests
- [x] T011 Add migrations `internal/db/migrations/0031_atrest_identities` … `0035_atrest_jobs` and their down migrations; add store tests in `internal/vault/store_test.go` and `internal/dbtest/`
- [x] T012 Implement access evaluation in `internal/vault/access.go` (allowed list, user-subpath ownership, share identity match, admin path) with table tests covering every decision branch
- [x] T013 Wire encrypted open into `internal/local` (`Browser.OpenFileFor`, `Browser.DiskPathForWrite`, `MountCrypto`) with the name namespace in `internal/atrestfs` and barriers declared for its Resolve/Ensure methods; consumer conversion remains in US2
- [x] T014 Implement the anacrolix adapter in `internal/atreststorage/client.go` (`storage.ClientImpl` over plaintext files that do not exist, `PieceImpl` that seals on write and fsyncs before `MarkComplete`, readback for verification) with a real-torrent integration test
- [x] T015 Select storage per torrent in `internal/streamer/seedstorage.go` / `streamer_add.go` (encrypted scope → adapter; plaintext → existing paths) with tests for both branches. Done: `downloadStorage` picks the adapter for an encrypted spec and `relocatedStorage` the read-only encrypted seed storage; the adapter receives namespace-resolved paths contained by `Spec.LayoutRoot` (the mount root), never plaintext names. Covered by `downloadstorage_test.go`, `seedstorage_encrypted_test.go` and the real-swarm e2e below.
- [x] T016 Promote spike instrumentation from research.md into a benchmark in `internal/atreststorage/bench_test.go` (write-size histogram, seal/open cost)

**Checkpoint**: foundation compiles, tests pass, no plaintext path to an encrypted mount exists.

## Phase 3: US1 — Admin turns on encryption (P1, MVP)

- [x] T017 [US1] Write the failing e2e first: enable → download → volume inspection finds 0 readable names and 0 plaintext bytes. Done in-process as `internal/streamer/encrypted_download_e2e_test.go` (real seeder + leecher over loopback, multi-file torrent with canary bytes, empty file, restart without peers, removed container re-downloaded) plus `cmd/server/atrest_direct_test.go` (resolver → adapter → finalize sink → seed layout). The `e2e/` suite only reaches a live stack over HTTP and cannot inspect its volume. It failed first: the adapter refused every namespace-mapped path (containment was checked against the plaintext BaseDir).
- [x] T018 [US1] Route download-to-destination through the adapter. Done: `Worker.ensureActive` passes the resolver's adapter spec (`EncryptedDownloadStorage{ScopeKey, Layout, Root}`); an encrypted destination without a spec fails closed (`errEncryptedStorageMissing`). `tryFinalizeBulk` finalizes in place through the sink (`sealedFinalTarget`), which now requires a header of this scope and every unit sealed (`isSealedContainer`).
- [x] T019 [US1] Implement the cache-then-move transform in `internal/downloads/move.go` (plaintext cache → encrypted destination, scratch + verify + rename). Done: an encrypted destination downloads into the cache and every completion path (single file, whole torrent, aggregate group) seals through `downloads.EncryptedSink` → `encmigrate.SealFile` (stage, SHA-256 verify, commit, drop the cache copy; idempotent on retry). Download-to-bulk finalize and the AI rename are skipped for encrypted destinations (the rename would create plaintext directory names). Open: leftover `.migrating-*` scratch from a crash mid-seal is reclaimed only by the migration runner (boot reconciliation is T033).
- [x] T020 [US1] Handle integrity check and piece completion for adapter-backed torrents. Done in the adapter (`internal/atreststorage/piece.go`): a "complete" verdict from the shared, info-hash-keyed completion store is trusted only when the containers hold sealed units at both ends of every file segment (a verdict from a plaintext download of the same torrent, or a deleted container, reads incomplete). Verify/recheck already hash through the decrypted view, and the GC only stamps/evicts entries under DataDir, so `streamer_verify.go`/`streamer_gc.go` needed no change.
- [x] T021 [US1] Add the mount toggle to the admin UI in `web/src/components/ExternalMountsCard.tsx` with tests, and surface `encrypt_requires_master_key`. Done: `MountEncryptionToggle` (on/locked once saved, disabled without a key store), `PUT /api/mounts` answers 400 `encrypt_requires_master_key` when a mount is newly encrypted on a node without a key store and 409 `encrypt_disable_blocked` on a disable; minimal admin `GET /api/enc/status` (`masterKeyConfigured` + per-mount `encrypted`). The contract's `formatVersion`/`recipients`/`migration`/`plaintextFiles` and `encrypt_volume_layer` remain open.
- [x] T022 [US1] Add fail-closed boot behavior and operator-facing error in `cmd/server/main.go` / `cmd/server/wiring.go` with a boot test. Done in `cmd/server/init_vault.go` (`bootVault`, error-returning and tested against Postgres): no key + stored scope, malformed key (never echoed), orphan scope, and — new — a master key that does not open a stored scope key (`vault.Store.BootCheck` → `ErrMasterKey` naming the mount).

**Checkpoint**: MVP works — new downloads into an encrypted mount are unreadable outside JackUI and playable inside.

## Phase 4: US2 — Everyday use is unchanged (P2)

- [x] T023 [P] [US2] Direct play through the decrypted view in `internal/handlers/local/local.go` (size mapping for `Content-Length`/Range)
- [x] T024 [P] [US2] HLS source through the decrypted view in `internal/handlers/local/local_hls.go`, segments stay on the stream dir
- [x] T025 [P] [US2] Thumbnails via loopback Range source (HEIC still needs a real path and answers 204) in `internal/handlers/local/local_thumb.go`
- [x] T026 [P] [US2] Subtitles. Done: embedded extraction, `LocalProbe`, `LocalSidecars`, `LocalSidecarRead`, the auto search and the auto-fetch status resolve through the crypto layer (`internal/handlers/local/local_subtitles_crypt.go`); the OpenSubtitles hash is computed over the decrypted view (`AutoFetcher.StartLocalFrom`).
- [x] T027 [P] [US2] Text/NFO read and edit in `internal/handlers/local/local_text.go` (encrypted writes go through Browser.WriteFileFor; optimistic concurrency for plaintext kept)
- [x] T028 [P] [US2] Archive preview in `internal/handlers/preview.go` and `internal/preview/*`
- [x] T029 [P] [US2] Dedup and content identity in `internal/handlers/local/local_dedup.go` and `internal/contentid/contentid.go` (decrypt before hashing; no hard links across settings). Done: `Browser.Walk` descends through the name layer on an encrypted mount (plaintext names, paths and sizes); the duplicate scan fingerprints the decrypted view (`fingerprintPath`) and the duplicate delete goes through `RemovePath`. There are no hard links in the codebase; the closest thing, the download dedup LINK (a completed row pointing at an existing file), never crosses settings: encrypted mounts are not offered or accepted as link targets (`errLinkEncrypted`, `dropEncryptedCandidates`) and the worker neither links a row headed for an encrypted destination nor links to a file inside one (`linkMatch`). `contentid` needed no change.
- [x] T030 [US2] Seeding and re-verification for encrypted completed files: `EncryptedSeedLayout` + `atreststorage.Spec.SeedPaths` read the containers; `resumeSeeding` uses the same path
- [x] T031 [US2] Moves, promote and upload across encryption settings in `internal/handlers/local/local_move.go`, `local_promote.go`, `local_upload.go` and `internal/downloads/move.go`. Done: `lh.TransferPathJob` lets the destination decide — plain↔plain keeps `MovePathJob`; inside one encrypted mount it is a namespace rename (no content or descendant name rewritten); across settings or between two encrypted mounts each file is read through its own view, written through the destination's (`MountCrypto.SealFrom` → `encmigrate.SealReader`, staged + SHA-256 verified) and re-read before the source is removed; an existing identical destination resumes, a different one is a conflict. Used by move, rename, local promote and the downloads promote (which before this sent plaintext into encrypted promote destinations by `os.Rename`/`os.MkdirAll`); delete and upload go through `RemovePath`/`CreateFromReader`. A node without a key store answers 503. `internal/downloads/move.go` needed no change (completion already seals through the sink, T019). Known gaps: encrypted → encrypted between two mounts re-seals content (a header rewrap would avoid it); the pending-promote boot resume (`transfer_reconcile.go`) still uses raw paths, so an interrupted encrypted promote is not resumed automatically (re-running it resumes file by file); the AI rename context lists the protected names of an encrypted promote base.
- [x] T032 [US2] Refuse `*arr` destinations on encrypted mounts in `internal/transmissionrpc/` and `internal/handlers/downloads*.go`. Done: `internal/transmissionrpc/encrypted_dest.go` (mounts wired by `Handler.SetMounts(cfg.MountsSnapshot)` in `cmd/server/routes.go`) refuses, with a Transmission `result` string (`<field> is on an encrypted mount; *arr clients cannot read encrypted media`), `torrent-add` whose requested `download-dir` or effective destination (auto-promote `sharedDir/<category>`, else the server download dir) is inside an encrypted mount, `torrent-set` labels that move the auto-promote target into one, `torrent-set-location` onto one and `session-set` `download-dir` onto one; matching is `config.EncryptedMountForPath` (deepest, component-aware). The downloads handlers have no *arr create path (only the RPC creates `SourceArr` rows); `PUT /api/downloads/settings` refuses turning `autoPromoteArr` on while `SharedDir` is inside an encrypted mount (off→on only, so an env-set value never blocks saving other knobs). UI downloads and the encrypted promote (`downloads_promote_crypt.go`) are unchanged. Known gap: a download added while its target was plaintext and whose mount is later marked encrypted is still sealed on completion (the *arr then fails its import).
- [x] T033 [US2] Boot reconciliation for interrupted encrypted writes in `cmd/server/` (`RescueStuckMoving` path) with a restart test. Done: at boot, before any writer exists, `reclaimEncryptedLeftovers` (`cmd/server/atrest_boot.go` → `atrestfs.ReclaimLeftovers`, called from `initVaultStore`) removes exact-name staging leftovers (`<digest>.migrating-<hex>`, `.jackui-atrest-<n>`; regular files only, no symlink follow, only under a marked namespace root). A provably abandoned partial at an incomplete download's name (header unreadable under this scope, or wrong size AND not fully sealed) is replaced instead of blocking the download forever (`atreststorage.Spec.Replaceable` ← `downloads.Store.PathHeld`: never while a completed row or another torrent's active row holds the path, never in seed mode; a fully sealed container of another size fails closed). Removing an unfinished encrypted download purges only that torrent's own UNFINISHED containers (`Worker.PurgeEncryptedPartial` → `Namespace.RemovePartial`, hooked in `notifyRemoved`) and prunes only directories it emptied; fully sealed files, untracked neighbours and anything another row covers are kept. Reclaim runs from `initVaultStore`, independent of the streamer and downloads store. Restart test: `internal/downloads/encrypted_restart_test.go` (crash mid-seal → reclaim → boot rescue → one verified container, no staging, no plaintext). The boot rescue is `registerExistingDownloads` → `rescueInterruptedMove` (there is no `RescueStuckMoving`). Also fixed: a panic when anacrolix's hasher called `MarkComplete` after the adapter closed (`atreststorage.ErrClosed`), and the adapter mapping file names from the already-protected directory (listings showed digests).
- [x] T034 [US2] Extend the regression matrix and run the full feature suite against an encrypted fixture mount in `e2e/`. Done: `e2e/encrypted_matrix_test.go` runs one table (plaintext row + encrypted row) of mkdir, upload, list (plaintext name + plaintext size), `GET /api/local/file` full and Range, `PUT /api/local/text`, rename, async move, delete, thumbnail (JPEG that decodes, or 204/404) and archive-entry preview (the plaintext entry or a 4xx/5xx), then walks the mount's host dir: a per-run token embedded in every name and content must appear on the plaintext mount and never on the encrypted one (names or bytes); `TestEncryptedMountCrossMove` moves plaintext → encrypted → plaintext. Rows skip unless `E2E_PLAIN_MOUNT` / `E2E_ENCRYPTED_MOUNT` (`<name>:<host dir>`) are set; `scripts/e2e-smoke.sh` now boots the server with both fixture mounts and a per-run `openssl rand -base64 32` master key. Open: not yet run against a live stack from this branch (the smoke script needs `E2E_ALLOW_HOST_NETWORK=1` on a workstation); the CI `e2e-smoke` job runs it.

**Checkpoint**: no feature listed in spec US2 is broken; parity report attached to the PR.

## Phase 5: US3 — Sharing an encrypted item (P3)

- [x] T035 [US3] Shares store and API in `internal/vault/shares.go` and `internal/handlers/local/local_shares.go` (`POST`, list, `shared-with-me`, `DELETE`) with table tests. Done: `vault.Store` share queries (`Share`, `SharesOnItem`, `SharesForRecipient`, `ActiveShares`, `ScopeOf`) and `lh.Shares` routes `POST/GET /api/local/shares`, `GET /api/local/shares/shared-with-me` (stale when the recorded path no longer holds the item's identity), `GET /api/local/shares/recipients`, `DELETE /api/local/shares/:id`. Shares bind to `atrestfs.Namespace.Identity` (directory marker id / container file id), so they follow renames; legacy (unmigrated) items answer `share_target_not_encrypted`; mounts without per-user folders answer `share_target_not_per_user` (409). Table tests in `internal/vault/shares_test.go` (PG, trigger-injected rollbacks) and `internal/handlers/local/local_shares_test.go`.
- [x] T036 [US3] Wrap the scope key for recipients on grant and drop it on revoke in `internal/vault/grants.go`, no media rewrite. Done: `vault.GrantShare` wraps the scope key for the recipient (nacl box seal) in the same transaction as the share row; `RevokeShare` marks `revoked_at` and drops the wrap once no active share in that scope needs it, both serialized per (scope, recipient) by an advisory lock. No media is touched. Wraps exist for share recipients; the server still opens scopes with the master key.
- [x] T037 [US3] Enforce share rights on read and edit paths in `internal/handlers/local/` (delete and re-share owner-only) with authorization tests. Done: every `/api/local/*` route, the local HLS routes and `?mount=` previews run behind `Shares.Gate`. `?user=<owner>` from a non-admin is honoured (via `scopeUser`) only after `vault.Decide` allowed the item or an ancestor; reads decide from the query, `mkdir`/`rename`/`text`/`upload` authorize their body paths (`authorizeSharedWrite`; a target that does not exist yet is decided on its parent, so a recipient cannot rename the shared root), every other mutating route is `share_owner_only`. Outside a grant the answer is 404. Revocation is effective on the next request (decided per request). Authorization matrix in `local_shares_test.go`.
- [x] T038 [US3] Rotation job in `internal/vault/rotation.go` plus admin routes in `cmd/server/` (header rewrap, progress, pause/resume, lease ownership). Done: `atrestfs.Rotation` rewrites names, markers, indexes and container header wraps (journaled, torn-write safe; markers last so a done subtree is skipped) and is resumable from every interruption point (tested at each file). `vault` keeps the next key in `atrest_scopes.key_sealed_next` (migration 0036) and `CompleteRotation` swaps it in, rewraps recipients and completes the job in one lease-fenced transaction. `rotationRunner` (`cmd/server/atrest_rotation.go`): refuses busy mounts and running migrations, fences the mount while two keys coexist (`ErrMountRotating`, public "re-keyed" error), renews a 1-minute lease, honours pause from any instance, resumes unfinished jobs at boot. Routes: `POST /api/enc/rotate`, `GET /api/enc/jobs/:id`, `POST /api/enc/jobs/:id/{pause,resume}`. Progress counts files visited by the current run (a resumed run skips finished subtrees); completion sets done = total.
- [x] T039 [US3] Shared-with-me listing and share dialog in `web/src/pages/LocalPage.tsx` + `web/src/components/local/` with tests. Done: client in `web/src/api/shares.ts` (recipients, grants, create, revoke, shared-with-me; owner-side calls carry the admin `?user=` override, shared-with-me never does; `shareErrorKey` maps the `share_*` codes to i18n). `ShareDialog` (grants + revoke, recipient select + "can edit") opens from the context menu and the inspector only on an `encrypt`+`userSubpath` mount in the caller's own space (`canShareOnMount`). `SharedWithMeList` sits in the sidebar and the mobile mount sheet (stale entries disabled with a tooltip). Opening a share puts `?share=<id>` next to mount/path and reuses the "view as user" plumbing (`setLocalViewAsUser(owner)`), so every `/api/local/*` call goes to the owner's space with the owner-relative path; `useSharedBrowse` resolves `?share=` on reload and leaves share mode when the path leaves the grant; a shared file shows as a one-entry listing of its folder. Inside a share `localPermissions` turns off admin and owner-only actions (delete, move, promote, keep, batch, clean/duplicates, re-share) and `canWrite` gates edit/mkdir/rename/upload; `SharedShareBanner` shows owner + rights and the way back.
- [x] T040 [US3] Audit trail for grant, revoke, rotation and admin reads in the job/audit tables and `internal/logging`. Done: `atrest_audit` (migration 0036) + `vault.Store.Audit/AuditTrail`, mirrored to the structured log by `logging.Audit` (message `audit`, attribute `action`). Recorded: `share.grant`, `share.revoke`, `rotation.start/pause/resume/complete/fail`, and `admin.read`/`admin.write` when an admin uses `?user=` on an encrypted mount (once per admin, mount, owner and kind per 10 minutes). Rows carry ids and mount names only, never key material or plaintext paths. `GET /api/enc/audit?mount=&limit=` (admin).

**Checkpoint**: two users on a per-user-subpath encrypted mount share a folder; revocation effective on the next request.

## Phase 6: US4 — Migrating an existing library (P4)

- [x] T041 [US4] Migration job in `internal/encmigrate/job.go` (implemented as `migrate.go` with the same guarantees) (walk, already-encrypted skip, scratch→verify→rename→remove source, cursor, byte progress)
- [x] T042 [US4] Lease and crash recovery in `internal/encmigrate/lease.go` reusing the `internal/nodelease` pattern, with a two-process test. Done: the migration is a persisted `atrest_jobs` row (kind `migration`, progress + bytes + cursor; `vault.BeginMigration`/`MigrationJob`/`SaveMigrationProgress`, no new migration — 0035 already had the columns). `encmigrate.RunLeased` runs the job only while holding the row's lease (DB clock), renews every TTL/3, stops at the LOCAL deadline (last good renewal start + TTL, before the DB-side expiry) or on a refused renewal (`ErrLeaseLost`), stops on a pause written by any instance (`ErrPaused`), fences every progress/state write on ownership, and records completed/failed. `migrationRunner` (`cmd/server/atrest_migration*.go`) launches through it, sweeps every 15 s (boot included) to resume a crashed holder's job after its lease expires, and releases leases at shutdown so the next boot resumes at once. Migration and rotation exclude each other in the database (`ErrOtherJobActive`). `TestLeaseTwoProcesses` re-executes the test binary as a second process: it cannot run while the first holds the lease; after a SIGKILL mid-run it takes over and finishes with 0 lost / 0 corrupt files.
- [x] T043 [US4] Playback safety during migration (rename-then-index keeps the plaintext fallback until the container is in place) in `internal/handlers/local/` (open the plaintext source until the rename, then the container)
- [x] T044 [US4] Crash injection test harness in `internal/encmigrate/crash_test.go` (≥ 100 interruption points; 0 corrupt files, 0 lost files). Done: every durable step is a fault point (nil hook in production): `atrestfs` marker/index temp write and rename, protected dir creation, the staged container rename; `encmigrate` each chunk, staged write, verification, commit and directory adoption. `TestCrashInjectionEveryDurableStep` counts the points of a clean run of a 12-file library (nested + unicode names, empty file, multi-chunk files, empty dirs) — 180 today, the test requires ≥ 100 — then for EACH point re-executes the test binary as a migration process that dies with `os.Exit` there (no deferred cleanup, like a real crash), checks the crashed tree (every file still readable as the original plaintext or as a container that decrypts to it), resumes in-process and checks again (byte-identical, no plaintext, no staging leftovers). Result: 180 points, 0 corrupt, 0 lost (~13 s on tmpfs). Swapping the commit order (index before rename) makes it report lost files, so the harness does detect a broken protocol.
- [ ] T045 [US4] Migration UI (start/pause/resume/progress, legacy count) in `web/src/pages/SettingsPage.tsx` and settings components

**Checkpoint**: migration of a mixed library completes, resumes after kill, and leaves no plaintext behind.

## Phase 7: US5 — Recovery without the application (P5)

- [x] T046 [US5] `cmd/atrestctl` with `decrypt` and `verify` in `cmd/atrestctl/main.go` (+ tests, no database, no server); `export-keys` moved to T047 with the admin export endpoint
- [ ] T047 [US5] Recovery runbook and key-export procedure in `docs/ENCRYPTED_MOUNTS.md`; enable-time warning in the admin UI
- [x] T048 [US5] Offline recovery test: `cmd/atrestctl` tests rebuild the tree byte-identically (containers, unicode names and a legacy plaintext file) with no server, and fail without partial output on a wrong key

**Checkpoint**: an operator can restore the library with the application stopped.

## Phase 8: Polish and gates

- [ ] T049 [P] Benchmarks and ARM measurement against SC-004 in `internal/atrest/*_test.go`, `scripts/ci-arm.sh`; record results in `specs/001-encrypted-mounts/research.md`
- [ ] T050 [P] Documentation updates in `docs/ARCHITECTURE.md`, `docs/design-decisions.md` and the README configuration table
- [ ] T051 Coverage, mutation, property-based and fuzz targets for `internal/atrest` and `internal/vault`; keep the floor at 90%
- [ ] T052 Run `scripts/ci-arm.sh all`, Sonar quality gate and OWASP dependency-check; attach results to the PR
- [ ] T053 Route authorization coverage for the new endpoints in `e2e/authz_test.go` and `e2e/routes_*.go`

## Dependencies & Execution Order

- **Setup (Phase 1)** → **Foundation (Phase 2)** blocks every story.
- **US1 (Phase 3)** is the MVP; it needs the adapter (T014), the writer (T008), the vault (T010–T012) and the mount setting (T002).
- **US2 (Phase 4)** depends on US1's writing path; T030/T033 depend on T018/T019.
- **US3 (Phase 5)** needs the vault store and access evaluation; rotation (T038) is independent of the share UI (T039).
- **US4 (Phase 6)** depends on US1's container and US2's read paths (playback during migration).
- **US5 (Phase 7)** depends only on the format (T005–T009).
- **Polish (Phase 8)** after the desired stories; gates must pass before merge.

### Parallel opportunities

- T005, T006, T009, T010 in parallel (independent files).
- T023–T029 in parallel (different handlers) once T013/T014 land.
- T039 and T038 in parallel (UI vs service).
- T046 and T047 in parallel.

### Stops and validations

- After T022: validate US1 independently (volume inspection + playback).
- After T034: parity report; any feature not converted must fail loudly, not serve ciphertext.
- After T045: crash-injection evidence attached to the PR.
- After T048: offline recovery evidence attached to the PR.

## Notes

- No `#nosec`, no suppression: a finding is fixed at the cause or covered by a test.
- Key material never appears in logs, tests fixtures committed to the repo, or error strings.
- Each checkpoint is a commit boundary; Conventional Commits per logical group.
