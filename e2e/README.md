# JackUI e2e specs

E2E suite for the sweep's route inventory, three layers:

- `./` — Go HTTP-integration specs for every registered API route (no browser)
- `../web/e2e/` — Playwright page smoke for every SPA route (see its header)
- `./load/k6.js` — k6 load profile (reads ramp/spike, net-zero writes, logins)

## Layout (Go specs)

| File | What it pins |
| --- | --- |
| `e2e_test.go` | harness: wait healthz, admin login, transport helpers |
| `routes_public_test.go` | routes outside the authed `/api` group |
| `routes_core_test.go` | search/config/AI/history/library/subtitles/TMDB/auth |
| `routes_stream_test.go` | streamer + HLS + sidecars + preview viewer |
| `routes_downloads_local_test.go` | downloads queue, local library, watchlists, playlists |
| `routes_enc_test.go` | at-rest admin surface (`/api/enc/*`: status, migration, rotation jobs, audit) and `/api/local/shares*` |
| `gated_off_test.go` | feature-gated routes (pprof/transmission-rpc/oauth) are NOT registered |
| `authz_test.go` | 401 for anonymous on every `/api` route, 403 for plain users on admin routes (GET and the `/api/enc/*` mutations) |
| `flows_test.go` | user journeys: register→delete, playlist lifecycle, login/refresh/logout, favorites folders |
| `encrypted_matrix_test.go` | local-library regression matrix on a plaintext AND an encrypted fixture mount (see below) |

Run with `-tags e2e` so the suite stays out of `go test ./...`. CI vets it in
the ARM Go gates and runs it in the `e2e-smoke` job (see below).

## Running against a stack

Env:

- `E2E_BASE_URL` — stack base URL (default `http://127.0.0.1:8989`)
- `E2E_ADMIN_USER` / `E2E_ADMIN_PASSWORD` — admin seeded on the stack

Local:

```sh
E2E_BASE_URL=http://127.0.0.1:8989 \
E2E_ADMIN_PASSWORD='…' \
go test -tags e2e ./e2e/ -v
```

From a machine without a Go toolchain, against a Docker-based stack:

```sh
docker run --rm --network <stack_network> \
  -v "$PWD":/work -w /work \
  -e E2E_BASE_URL=http://<app_container>:8989 \
  -e E2E_ADMIN_PASSWORD='…' \
  golang:1.27.4-alpine go test -tags e2e ./e2e/
```

## Encrypted-mount matrix

`encrypted_matrix_test.go` runs the same operations on two fixture mounts and
checks the API result and the bytes on disk. It needs the host directory of
each mount, so it must run on the host of the server under test:

- `E2E_PLAIN_MOUNT=<mount name>:<host dir>` — a plaintext mount
- `E2E_ENCRYPTED_MOUNT=<mount name>:<host dir>` — a mount listed in
  `JACKUI_ENCRYPTED_MOUNTS` (the server also needs `JACKUI_ATREST_MASTER_KEY`;
  generate a throwaway one per run with `openssl rand -base64 32`, never commit it)

A row whose variable is unset is skipped. `scripts/e2e-smoke.sh` sets both
(`E2EPlain`, `E2ESealed`) with a per-run key.

| Operation | API (both rows) | On disk: plaintext | On disk: encrypted |
| --- | --- | --- | --- |
| mkdir, upload | 201 | names as written | digest names only |
| list | plaintext names, plaintext sizes | — | — |
| `GET /api/local/file` full + `Range` | 200 / 206 with the plaintext bytes | — | — |
| `PUT /api/local/text` | 200, read back as written | — | — |
| rename, move (async, 202), delete | applied, visible in the listing | — | — |
| thumb | a decodable JPEG, or 204/404 (fail closed) | — | — |
| archive-entry preview | the plaintext entry, or ≥ 400 (fail closed) | — | — |
| move plaintext → encrypted → plaintext | bytes survive both ways | — | never the plaintext |
| final walk | — | the run token IS present | the run token is in NO name and NO file |

## Expected-status convention

The reference stack is the one `scripts/e2e-smoke.sh` boots (auth on,
`JACKUI_SHARED_DIR` set, Jackett pointed at a dead port, ffmpeg/ffprobe on
`PATH`, empty database).
Every table entry pins the handler's contract for a deterministic probe:
empty stores, no external providers (Jackett/TMDB/AI point at dead
endpoints on the reference stack), well-formed-but-nonexistent placeholders
(`:id` → `999999`, `:hash` → 40 zeros). A pinned 502/503 documents "this
handler fails because the optional provider is not configured"; if a build
changes one of these statuses, the diff is the regression.

## SPA page smoke (web/e2e)

```sh
cd web
E2E_BASE_URL=http://127.0.0.1:8989 E2E_ADMIN_PASSWORD='…' npm run e2e
```

`make e2e-smoke` (`scripts/e2e-smoke.sh`, also the CI `e2e-smoke` job) builds
and boots a disposable server itself, runs the Go route specs above and then
this page smoke; it only needs `E2E_DATABASE_URL` pointing at a fresh
throwaway database. See [docs/CICD.md](../docs/CICD.md).

Every page route renders inside `#route-root` with no uncaught JS error;
protected routes redirect anonymous visitors to `/login`; the admin login
journey runs through the real UI form.

## Load profile (load/k6.js)

```sh
docker run --rm -i -e TARGET=http://HOST:PORT -e ADMIN_PASS='…' \
  grafana/k6 run - < e2e/load/k6.js
```

Full profile ≈ 5m30s: reads ramp to 10 VUs with a 25-VU spike, plus
constant-arrival playlist create/delete (net zero) and login beats.
`SMOKE=1` shortens it to ~20s.
