# Implementation Plan: Encrypted Mounts

**Branch**: `001-encrypted-mounts` | **Date**: 2026-12-08 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/001-encrypted-mounts/spec.md`

## Summary

Add per-mount at-rest encryption of media content and file/directory names, transparent to every
existing feature. Writes never leave plaintext on an encrypted mount, even mid-download; the
anacrolix storage seam encrypts each protected unit as it is written. Keys are per user and sealed
by a server master key from environment configuration, so password and OAuth logins keep working
and password resets lose nothing. Sharing is explicit per item (read and edit), with the mount's
scope key wrapped for each recipient, so granting access never rewrites media. An existing plaintext
library is migrated by a crash-safe, resumable admin job, and an offline recovery CLI guarantees the
library is not locked inside the application.

## Technical Context

**Language/Version**: Go 1.27.4 (`github.com/lgldsilva/jackui`); React 18 + TypeScript + Vite for the frontend.

**Primary Dependencies**: `github.com/anacrolix/torrent` v1.63.0 (the `storage.ClientImpl` / `storage.PieceImpl` seam already wrapped by `internal/streamer/seedstorage_readonly.go`), `golang.org/x/crypto` for X25519/HKDF, Go stdlib `crypto/aes` + `cipher` for AES-256-GCM, `pgx` via `internal/dbutil`, ffmpeg/ffprobe.

**Storage**: PostgreSQL for key material, grants, shares and migration state (new migrations after `0025_publication_drive_grants`); filesystem mounts through `Browser.ResolvePathFor`; ciphertext on the mount in a per-file container format.

**Testing**: `go test ./...` plus `-race` on concurrency-bearing packages, property-based and mutation tests for the format and key packages, Postgres-backed store tests in `internal/dbtest`, HTTP e2e in `e2e/`, ARM gates via `scripts/ci-arm.sh all`.

**Target Platform**: Linux server container (amd64 and arm64), no new native dependencies; frontend embedded via `ui/embed.go`.

**Performance Goals**: encrypted sequential read ≥ 70% of plaintext baseline; playback start ≤ 1 s slower; ciphertext expansion ≤ 0.2%; no plaintext buffered beyond one protected unit per in-flight writer.

**Constraints**: fail closed on key errors; no `#nosec`; every new path barrier declared in `.github/codeql/extensions/barriers.yml` with a proving unit test; functions ≤ ~40 lines, files ≤ ~300 lines, complexity ≤ 10; zero key material in logs, errors or API responses.

**Scale/Scope**: mounts up to multi-TB, season packs of thousands of files, directories with ~10k entries, several concurrent users per mount.

## Constitution Check

*GATE: must pass before Phase 0 and be re-checked after Phase 1.*

- **I. Git workflow**: work happens on `feature/encrypted-mounts`, integrated by PR with Conventional Commits; no hook bypass. **PASS**.
- **II. Testing pyramid**: pure-logic packages (`internal/atrest`, `internal/vault`) carry the ≥ 90% line/branch floor plus property-based tests (round-trip, arbitrary offsets, truncation) and mutation runs; concurrency packages run with `-race`; the format gets fuzz targets. **PASS by design**, verified in tasks.
- **III. Quality gates**: `scripts/ci-arm.sh all`, Sonar quality gate and OWASP dependency-check run before merge; no new dependency without a check. **PASS**.
- **IV. Untrusted content**: all path resolution stays inside `Browser.ResolvePath`/`ResolvePathFor`; the name codec runs behind that barrier and gains a proving test; no manual path concatenation; logs sanitized (`SanitizeForLog`) and never carry key material. **PASS**, with a mandatory barrier test task.
- **V. Homelab operations**: CI hosts stay in `.env` (`JACKUI_CI_*`); `TZ` untouched; the 20 s shutdown budget is unaffected; boot reconciliation (`RescueStuckMoving`, `resumeSeeding`, piece verification) must understand encrypted files, covered by tasks. **PASS**.

No constitution violations; no complexity exceptions requested. If the storage adapter must exceed the function-length limit, it is split by responsibility rather than annotated.

## Project Structure

### Documentation (this feature)

```text
specs/001-encrypted-mounts/
├── plan.md            # this file
├── spec.md            # requirements
├── research.md        # Phase 0 spikes and measurements
├── data-model.md      # format, key hierarchy, SQL entities, state machines
├── contracts/api.md   # HTTP and CLI contracts
├── checklists/
│   └── requirements.md
└── tasks.md           # generated after this plan
```

### Source Code (repository root)

```text
internal/atrest/            # container format: header, protected units, plaintext view, name codec
internal/vault/             # master key, per-user identities, scope keys, wraps, grants, shares
internal/atreststorage/     # anacrolix storage.ClientImpl adapter over internal/atrest
internal/encmigrate/        # resumable migration job
internal/local/              # Browser: mount flag, encrypted open, name codec integration
internal/handlers/local/     # read/write paths, shares endpoints, thumbnails/subtitles via loopback
internal/downloads/          # move/worker: destination-aware encrypt/decrypt transforms
internal/streamer/           # storage selection per torrent, seeding of encrypted files
internal/config/             # ExternalMount.Encrypt, env overrides, validation
internal/db/migrations/      # 0026+ tables for identities, scopes, grants, shares, migration jobs
cmd/server/                  # wiring, boot reconciliation, admin routes
cmd/atrestctl/               # offline recovery/export CLI
web/src/                     # mount setting, "shared with me", share dialog, migration status
e2e/                         # encrypted-mount route and flow coverage
docs/                        # operator guide, format description, recovery runbook
```

**Structure Decision**: single Go module, new packages beside the existing subsystems they extend
(`internal/atrest` is pure logic, `internal/atreststorage` is the adapter, `internal/vault` owns
key material). Handlers keep thin and delegate to `vault`/`atrest`; the `Browser` remains the only
path authority.

## Phase 0 — Research and spikes (`research.md`)

Measurement-first, because two numbers decide the format:

1. **Observed write pattern**: instrument a throwaway `storage.ClientImpl` and run a real torrent to
   record `WriteAt` sizes, alignment and ordering. Decides protected-unit size and the memory bound
   for partially written units.
2. **Throughput and latency on ARM**: benchmark seal/open on the ARM CI node and one real playback
   through the adapter; freeze SC-004's thresholds from the measurement.
3. **Sparse/padded units on mounts**: verify padded units and sparse holes behave on ext4, NFS and an
   rclone/FUSE mount (`--vfs-cache-mode full`), including crash behavior.
4. **Name codec at scale**: 10k-entry directory, 255-byte names, non-ASCII, case-only differences;
   measure listing cost and collision margin.
5. **Direct-path consumers**: confirm ffprobe/ffmpeg, thumbnail and subtitle extraction can consume a
   loopback Range source (the pattern `serveSource` already uses) with acceptable added latency.

Gate: numbers recorded in `research.md`; no format decision left as "assume".

## Phase 1 — Design outputs (`data-model.md`, `contracts/api.md`)

- **Format**: fixed self-describing header (magic, version, plaintext size, stable file identity,
  wrapped per-file key) plus protected units with random nonces, so out-of-order writes are safe and
  a partially written file is decryptable for completed regions. Files stay portable: moving or
  renaming does not rewrite content; moving between encrypted mounts only rewraps the header.
- **Key hierarchy**: master key → per-user X25519 identity → per-mount scope key wrapped per allowed
  user; file key wrapped by the scope key in the header; item shares reuse the scope wrap plus an ACL
  row, so grants never rewrite media and revocation is immediate at the ACL layer with rotation as
  the explicit cryptographic step.
- **Names**: on-disk names are keyed digests of the plaintext name within the parent directory's
  identity, with an encrypted per-directory index for listing. Directory moves keep descendant
  names unchanged because the identity travels with the directory.
- **Data**: tables for user identities, mount scopes, grants, item shares and migration jobs, plus
  the state machine for migration (idle → running → paused → completed/failed, resumable).
- **Contracts**: share CRUD and listing, rotation job, migration control, mount setting, and the
  offline recovery CLI; error model states what is refused and when (fail closed).

Gate: contracts reviewed against the spec's 41 requirements; every requirement maps to a contract,
a stored entity, or a stated non-goal.

## Phase 2 — Task plan (`tasks.md`)

Ordered by user story after a blocking foundation:

1. **Foundation**: format package with tests and fuzz, vault + migrations, config flag and env,
   storage adapter spike promoted to production code, `Browser` encrypted-open and name codec behind
   the barrier, boot validation of the master key.
2. **US1 (P1)**: download-to-encrypted-mount end to end (direct-to-destination and cache-then-move),
   no plaintext at any point, volume-inspection test.
3. **US2 (P2)**: read parity — direct play, HLS, thumbnails, subtitles, preview, text edit, dedup,
   seeding, boot reconciliation, moves across encryption settings, `*arr` refusal.
4. **US3 (P3)**: shares API + UI listing/dialog, ACL evaluation on every path, key wraps, revocation,
   rotation job with progress.
5. **US4 (P4)**: migration job, pause/resume, crash injection, progress UI.
6. **US5 (P5)**: `cmd/atrestctl` export/decrypt, docs, runbook, key-backup warning at enable time.
7. **Polish**: performance validation against SC-004, Sonar/OWASP, docs, e2e route coverage.

## Risks and mitigations

- **Nonce reuse on rewrite** (piece fails hash, bytes are written again): every protected unit gets a
  fresh random nonce; a unit is never sealed twice with the same nonce. Covered by a property test.
- **Memory from partially written units**: bounded by completing a unit before sealing; spill only to
  the local stream dir (allowed plaintext) if the research shows out-of-order writes span many units.
- **Long-tail consumers** (promote, publication/Drive upload, edge relay): each read path is audited
  in tasks; anything missed fails loudly instead of returning ciphertext as media.
- **Performance on FUSE mounts**: require `--vfs-cache-mode full` for encrypted mounts, warn in docs,
  and keep unit reads within the existing read-ahead window.
- **Key loss**: enable-time warning plus mandatory documented export; recovery CLI tested on a machine
  without JackUI.
- **Multi-instance boot**: DB migrations and master-key validation are idempotent; a row-level lock
  keeps the rotation and migration jobs single-owner.
- **Layout drift**: `.env.example` documents the new variables; no secrets in versioned files.

## Rollout

Feature flag off by default. Pilot on one non-critical mount, measure SC-004, then allow other mounts.
Rollback is safe: disabling the flag stops new encrypted writes, existing encrypted files stay
readable while the key is configured, and nothing is converted back without an explicit job.
