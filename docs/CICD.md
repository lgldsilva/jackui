# CI/CD — JackUI

> **Source of truth is GitHub** — [github.com/lgldsilva/jackui](https://github.com/lgldsilva/jackui).
>
> Active workflows live in [`.github/workflows/`](../.github/workflows/).
> Former Gitea Actions pipelines are archived under [archive/gitea-workflows/](archive/gitea-workflows/).

## Pipeline overview

```
GitHub (PR / push main / tag v*)
   │
   ├─ CI (.github/workflows/ci.yml)
   │    on: pull_request, push@main, workflow_call
   │    ├─ ARM stack `scripts/ci-arm.sh all`
   │    │    └─ Go + Postgres + race gate + frontend + Electron typecheck
   │    │       + golangci + /healthz smoke
   │    ├─ Trivy fs dependency scan (HIGH/CRITICAL)
   │    ├─ SonarCloud consumes the immutable ARM coverage artifact
   │    │    (skipped when SONAR_TOKEN is unset)
   │    ├─ E2E smoke (Playwright) `scripts/e2e-smoke.sh` — PR and push@main only
   │    └─ Benchmarks (informational)
   │
   ├─ Dependabot auto-merge (.github/workflows/dependabot-automerge.yml)
   │    on: pull_request_target (Dependabot PRs only)
   │    └─ scripts/dependabot-automerge.sh → gh pr merge --auto --squash
   │
   ├─ CodeQL (.github/workflows/codeql.yml)
   │    on: push@main, pull_request, weekly
   │    └─ Go + JavaScript/TypeScript security-extended + security-and-quality
   │
   ├─ Mutation (.github/workflows/mutation.yml)
   │    on: nightly schedule, workflow_dispatch
   │    └─ gremlins on the pure business-logic packages (non-blocking report)
   │
   └─ Release (.github/workflows/release.yml)
        on: push tags v*, workflow_dispatch (main or a v* tag only)
        ├─ semver          scripts/semver.sh + scripts/release-guard.sh
        │                  (a published <semver> is never overwritten from another commit)
        ├─ ci              calls ci.yml; build/push needs it green
        ├─ build default   amd64+arm64, pushed BY DIGEST only (no tag)
        ├─ Trivy gate      CRITICAL, on that digest: linux/amd64 and linux/arm64
        ├─ build nvidia    amd64 (Dockerfile.nvidia), pushed BY DIGEST only
        ├─ Trivy gate      CRITICAL, on the nvidia digest
        ├─ promote         scanned digests → :{version,latest} and
        │                  :{version-nvidia,nvidia} — moving :nvidia DEPLOYS (see Deploy)
        ├─ SBOM            CycloneDX via Trivy, one per scanned image/platform
        └─ GitHub Release  changelog + bom-*.json
```

### Release image gate

The gate scans the artifact that is published, not a look-alike build
(`scripts/release-images.sh`, contract-tested by `scripts/release-images_test.sh`):

1. Each image is built once and pushed to GHCR **by digest only**
   (`push-by-digest=true`): the manifest exists in the registry but no tag
   points at it.
2. `release-images.sh scan` runs Trivy against that digest from the registry,
   once per platform (`linux/amd64` and `linux/arm64` for the default image,
   `linux/amd64` for the NVIDIA image), failing on any fixable `CRITICAL`, and
   writes that platform's CycloneDX SBOM. It refuses a reference that is not
   digest-pinned.
3. Only after **every** scan passed, `release-images.sh promote` points
   `:<semver>`, `:latest`, `:<semver>-nvidia` and `:nvidia` at the scanned digests
   (`docker buildx imagetools create`) and reads each tag back to confirm the
   registry serves exactly the scanned digest.

If a gate fails, the job fails, no tag moves, and the GitHub Release is not
created. The rejected manifest stays in GHCR untagged (reachable only by its
digest) until the package version is deleted. Do not bulk-delete "untagged"
versions: the per-platform children of a tagged multi-arch image are untagged
too.

The NVIDIA image shares the gate: a fixable `CRITICAL` in its `nvidia/cuda`
base blocks the whole release, default image included, until the base is
bumped (Dependabot ignores `nvidia/cuda`, so that bump is manual).

SBOMs attached to the GitHub Release: `bom-linux-amd64.json`,
`bom-linux-arm64.json` (default image) and `bom-nvidia-linux-amd64.json`.

## Images

| Tag | Platform | Notes |
|-----|----------|-------|
| `ghcr.io/lgldsilva/jackui:latest` | amd64, arm64 | rolling mainline |
| `ghcr.io/lgldsilva/jackui:<semver>` | amd64, arm64 | release |
| `ghcr.io/lgldsilva/jackui:<semver>-nvidia` | amd64 | NVENC image of a release (`Dockerfile.nvidia`), after v0.128.1 |
| `ghcr.io/lgldsilva/jackui:nvidia` | amd64 | the NVENC image production runs |

A version is never overwritten from another commit, but re-running a release on
the tagged commit rebuilds it, so only a digest is an exact reference. Such a
re-run also moves `:nvidia`, that is, it deploys that old version.

Pull (after `gh auth login` / PAT with `read:packages` if private):

```bash
docker pull ghcr.io/lgldsilva/jackui:latest
# or
docker pull ghcr.io/lgldsilva/jackui:nvidia
```

## Deploy (homelab)

**Publishing a release deploys it.** The release moves `:nvidia`, and
`watchtower-jackui` on the production host (scope `jackui`, 120 s interval) pulls
the new digest and recreates only the `jackui` container. The primary applies
pending migrations at that boot, so before a release that carries a migration
make sure a recent database dump exists.

**Rollback:** run the *Promote image* workflow (`promote.yml`) with the previous
version. `vX.Y.Z` means `:vX.Y.Z-nvidia`; releases up to v0.128.1 have no such
tag and need a `sha256:` digest. Every promotion writes the digest it replaces to
the job summary (`nvidia was sha256:…`); older ones are in the Release run log,
step "Promote scanned digests to tags". v0.128.1 is
`sha256:5ac854211662f0d37696e0286a7281f4aae73987052e778221ee2be05d5a73ee`.

- The workflow refuses an image without NVENC, but a digest skips the Trivy gate:
  use only one that was released.
- Cancel any running Release first, and publish nothing until the fix is in: the
  next release moves `:nvidia` forward again.
- It never reverts the schema: see the runbook below.

Without watchtower, the same swap by hand on the host:

```bash
docker pull ghcr.io/lgldsilva/jackui:nvidia
docker compose -f <prod-config-dir>/docker-compose.yml up -d --no-deps jackui
```

The Makefile targets build from the working tree and bypass the release gates;
they are for development hosts, from a machine with the right Docker context:

```bash
make deploy-auto        # GPU auto-detect, no VPN
make deploy-auto-vpn    # + gluetun overlay
```

> [!IMPORTANT]
> The deploy only swaps the **image**. New env vars / volumes / ports added to the
> **repo** compose do **not** reach prod by themselves — edit the server-side
> hand-file too.

> [!NOTE]
> The author's production instance runs **behind gluetun** (`network_mode: container:gluetun`).
> `watchForwardedPort` in `cmd/server/wiring.go` triggers a graceful restart to rebind when the VPN port rotates.

## Schema rollback runbook

Migrations live in `internal/db/migrations` and are embedded in the binary.
The primary runs them at boot (`internal/db/migrate.go`); edges only check the
schema (`appdb.CheckSchema`) and tolerate a newer primary.

**Rule: migrations are additive and N-1 compatible; destructive changes need two
releases.** Add a new `NNNN_name.up.sql` (and its `.down.sql`), never rewrite an
applied one. This is what makes an image rollback survivable.

### Symptom

- **On an image without this fix**, after rolling the deployment back to a
  previous image, boot failed with `PostgreSQL migrate failed` and, with
  `restart: unless-stopped`, the container crash-looped (the old binary did not
  embed the schema version the newer release applied).
- The primary refuses to boot because a migration failed mid-DDL and the schema
  is marked dirty (this one is still true: a dirty schema is always refused,
  by design).

### What the binary does now

- **Newer schema, not dirty:** one `WARNING: schema version <have> is newer
  than this binary's <want> ...` line and the server **boots normally**
  (migrations are additive; the fix is to roll the deployment forward to a
  release that embeds that version).
- **Dirty schema:** boot is **refused** with an actionable error naming the
  current version, the highest version the binary embeds and the manual remedy
  below (before the fix this surfaced as the raw golang-migrate message).

### Manual procedure

Connect to Postgres and inspect the state:

```sql
SELECT version, dirty FROM schema_migrations;
```

- **Version newer than the binary, not dirty:** nothing to fix in the database —
  roll the deployment forward to a release that embeds that migration version.
- **`dirty = true`:** golang-migrate records `(target, dirty=true)` when a
  migration fails, so first `SELECT version, dirty FROM schema_migrations;` and
  inspect the failed migration's DDL by hand; then:
  - **(a) DDL fully applied** → `UPDATE schema_migrations SET dirty = false;`
    (the row stays at the failed version — the equivalent of
    `force <version>`);
  - **(b) DDL fully reverted** → `UPDATE schema_migrations SET version =
    <previous>, dirty = false;` (the equivalent of `force <previous>`, so the
    next boot re-applies it).

  Never point `version` at a migration whose DDL is NOT fully applied, and
  never skip a migration that IS applied; the binary never runs `Down` or
  `Force` for you.

## Local quality gates (before opening a PR)

```bash
# Default context. Override only through the documented JACKUI_CI_* settings.
scripts/ci-arm.sh all
```

The command builds a disposable image whose source is copied into the Docker
build context from a temporary snapshot of the Git index; it never bind-mounts
the checkout. It refuses unstaged tracked changes and untracked non-ignored
files, so stage the exact snapshot before invoking it. It works with a local
Docker context and an SSH/remote context alike. Each run derives a unique Compose
project and image tag, copies coverage, service logs and `/healthz` output into
`$CI_ARTIFACT_DIR` (or a printed temporary directory), then runs only:

```bash
docker --context "$JACKUI_CI_DOCKER_CONTEXT" compose \
  -p <unique-jackui-ci-project> -f docker-compose.ci.yml \
  down --volumes --remove-orphans
```

No production Compose file, volume, network, bind mount or credential is used.
`JACKUI_CI_POSTGRES_PORT=0` is an ephemeral loopback diagnostic port; the test
container always connects to `postgres:5432` on its private network.
On pull requests, the workflow always uses GitHub-hosted `ubuntu-24.04-arm`,
Docker context `default` and the ephemeral port. Trusted pushes and reusable
workflow calls may override runner labels, Docker context and diagnostic port
through repository variables.

### Playwright page smoke

The `E2E smoke (Playwright)` job (`e2e-smoke` in `ci.yml`) runs on
`ubuntu-latest`, outside the ARM image, so the pinned CI image carries no
browser. It builds the web bundle and the server binary, boots the server with
auth **enabled** against the job's Postgres service, then runs two suites
against it with per-run generated admin credentials. First the Go HTTP route
specs in `e2e/` (`go test -tags e2e ./e2e/`): every registered API route
answers its pinned status, anonymous callers get 401, plain users get 403 on
admin routes, and the register/playlist/session flows round-trip. Then
`web/e2e/pages.smoke.spec.ts` on Chromium: every SPA route renders with no
uncaught JS error, protected routes redirect anonymous visitors to `/login`,
and the admin logs in through the real form. The ARM gates also
`go vet -tags e2e ./e2e/`, so a suite that stops compiling fails there. The
admin is bootstrapped only on an empty database, so every run needs a fresh
one. On failure the HTML report,
traces, screenshots and the server log are uploaded as `jackui-e2e-smoke`.

It is **not a required check** yet and is skipped when `ci.yml` is called from
the release workflow, so it cannot block a merge or a release until it has
proven stable.

Locally, against a **disposable** database. The script runs the server on port
18989 (it refuses a port that is already in use) from an empty directory with a
scrubbed environment, and never reads `config.yaml` or `.env`. Two guards run
before anything is built or started:

- `E2E_DATABASE_URL` must be the URL form with an explicit database
  (`postgres://user:pass@host[:port]/<database>[?params]`) whose name is `test`
  or carries it as an underscore-separated token (`jackui_test`, `test_jackui`).
  Keyword DSNs, URLs without a database path and fragments are rejected: the
  server migrates the schema and starts every worker against that database.
- Outside CI, `E2E_ALLOW_HOST_NETWORK=1` is required. The server has no switch
  to disable its BitTorrent client, so the smoke process opens the default peer
  port and joins the DHT on the host's network — not something to do by
  accident on a machine that keeps torrent traffic behind a VPN.

```bash
(cd web && ./node_modules/.bin/playwright install chromium)
E2E_ALLOW_HOST_NETWORK=1 \
E2E_DATABASE_URL='postgres://user:pass@127.0.0.1:55432/jackui_test?sslmode=disable' \
  make e2e-smoke
```

Optional Sonar (homelab, with an explicitly configured safe `SONAR_HOST_URL` and token):

```bash
make sonar-scan
```

## Dependabot

[`.github/dependabot.yml`](../.github/dependabot.yml) opens weekly PRs for:

- npm (`/web` and desktop root `/`)
- Go modules
- GitHub Actions
- Docker base images

Majors listed in its `ignore` blocks never open a PR at all.

### Auto-merge policy

[`.github/workflows/dependabot-automerge.yml`](../.github/workflows/dependabot-automerge.yml)
enables **squash auto-merge** on qualifying Dependabot PRs. The decision lives in
[`scripts/dependabot-automerge.sh`](../scripts/dependabot-automerge.sh) (tested by
`scripts/dependabot-automerge_test.sh` in the ARM CI job):

| Ecosystem | patch | minor | major |
|-----------|-------|-------|-------|
| npm (`/web`, `/`; production and development) | auto | auto | human |
| Go modules | auto | auto | human |
| GitHub Actions | auto | auto | human |
| Docker base images | auto | human | human |
| No semver type (e.g. digest-only bump), unknown ecosystem | human | human | human |
| Critical dependency on the denylist (`github.com/anacrolix/*`, including `torrent`), alone or inside a group | human | human | human |
| Package names missing from the metadata (fail closed) | human | human | human |

The **denylist** is the `DENYLIST` array at the top of
`scripts/dependabot-automerge.sh` (`name` = exact, `prefix/` = whole subtree).
Dependabot still opens those PRs; they are simply never auto-armed. A grouped
PR is denied if any member matches. Add an entry there to protect another
dependency.

Grouped PRs are judged by their **highest** update type. A PR labelled
`do-not-auto-merge` is skipped on Dependabot's next push; to stop one already
armed, run `gh pr merge --disable-auto <pr>`. If a later Dependabot push turns
a PR into a non-qualifying one, the workflow withdraws auto-merge.

Safety:

- Runs on `pull_request_target`, so the workflow and the policy script come from
  `main`; the PR head is never checked out or executed. The job runs only when
  the PR author is `dependabot[bot]` and the head branch lives in this
  repository. `github.actor` is deliberately not trusted: it names whoever
  triggered the event and can read `dependabot[bot]` on someone else's PR
  ("Dependabot confusion", Sonar `githubactions:S8232`).
- Workflow permissions are `{}`; only the job gets `contents: write` and
  `pull-requests: write`. Actions are pinned by full SHA.
- Auto-merge only arms the merge: GitHub merges after the required checks of the
  `main` branch protection pass (`ARM CI stack`, `SonarCloud`, `Analyze (go, manual)`,
  `Analyze (javascript-typescript, none)`, branch up to date). Those checks are the
  real gate. A PR that falls behind `main` waits until it is rebased
  (`@dependabot rebase`).
- The merge is made with `GITHUB_TOKEN`, so it does not trigger the `push@main`
  workflows (CI, CodeQL) for that commit; the next human merge or the weekly
  CodeQL run covers it.
- Requires the repository setting "Allow auto-merge".

## Secrets & variables

| Name | Where | Purpose |
|------|-------|---------|
| `GITHUB_TOKEN` | automatic | GHCR push, releases, CodeQL |
| `SONAR_TOKEN` | optional secret | SonarCloud analysis in CI (the job is skipped when unset) |
| `SONAR_ORGANIZATION` / `SONAR_PROJECT_KEY` | optional repo variables | SonarCloud organization / project key overrides |
| `SONAR_TOKEN` / `SONAR_HOST_URL` | optional local env | `make sonar-scan` against a self-hosted Sonar, outside GitHub CI |
| `JACKUI_CI_DOCKER_CONTEXT` | optional env/repo variable | Docker context for the disposable CI stack (default `default`) |
| `JACKUI_CI_COMPOSE_PROJECT` | optional env/repo variable | CI project prefix (default `jackui-ci`) |
| `JACKUI_CI_RUNNER_LABELS` | optional GitHub variable | JSON ARM runner labels (default `["ubuntu-24.04-arm"]`) |
| `JACKUI_CI_IMAGE` | optional env/repo variable | Base tag for unique per-run CI images |
| `JACKUI_CI_POSTGRES_PORT` | optional env/repo variable | Ephemeral diagnostic Postgres port (`0` by default) |

Never hardcode internal hostnames, registry URLs, or credentials in workflows.

## Branch policy

- **Default branch:** `main`
- Prefer PRs over direct pushes (branch protection should require CI).
- Stale feature branches should be deleted after merge (`scripts/branch-hygiene.sh`).

## Historical note

Before 2026-07 the project used Gitea Actions (+ briefly Jenkins) on a homelab
runner with SonarQube, Dependency-Track, Telegram notify and in-place deploy.
Those workflows are preserved under `docs/archive/` for reference only.
