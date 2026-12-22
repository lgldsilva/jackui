# Security Policy

## Supported versions

Only the latest release is supported with security fixes.

## Reporting a vulnerability

Please **do not open a public issue** for security problems.

Use the repository's **private vulnerability reporting** ("Report a vulnerability" under the Security tab on GitHub) so the report stays private until a fix is available. Include:

- a description of the issue and its impact;
- steps to reproduce (a proof of concept helps);
- the version/commit you tested.

You should get an initial response within a week. Please allow a reasonable window for a fix before public disclosure.

## Scope notes

- JackUI is **not hardened for direct public-internet exposure**. The supported deployment is behind a reverse proxy on a trusted network, ideally with auth enabled (`JACKUI_AUTH_ENABLED=1`).
- Reports about torrent/media content itself are out of scope — JackUI is a neutral tool; what you access with it is your responsibility (see the Legal section in the README).

## Security audit (M0.5) — 2026-07-10

### Route inventory

**233 routes** registered in `cmd/server/routes.go` + `internal/transmissionrpc/handler.go`.

| Category | Count | Auth |
|---|---|---|
| Admin (user management) | 9 | REQUIRED + ADMIN |
| API (protected) | ~207 | REQUIRED + GuestRestrict |
| Auth self-service | 9 | Public (login/register/forgot) |
| Public endpoints | 3 | Public (`/healthz`, `/status`, `/api/auth/config`) |
| Special | 3 | Alternative auth (static token / conditional) |
| Transmission RPC | 2 | Own session token |

**Conclusion: zero sensitive routes without authentication** when `JACKUI_AUTH_ENABLED=1`. The protection is structural — the whole `/api` group gets `auth.Required` + `auth.GuestRestrict` as global middleware (`cmd/server/routes.go:209-212`). Administrative routes additionally carry `auth.AdminOnly()`.

### Browser protections

Implemented in `internal/middleware` and applied to every route. They act on what browsers send; native clients (Sonarr/Radarr, the Android/TV app, VLC, curl) send no `Origin` header and are not affected.

**Credentials.** API calls carry a Bearer JWT that the page adds itself, so a browser never attaches it for another site. Two credentials are attached automatically: the refresh cookie (`HttpOnly`, `Secure`, `SameSite=Strict`, sent only to `/api/auth`) and Basic Auth on the opt-in Transmission RPC. With `JACKUI_AUTH_ENABLED=0` there is no credential at all and the network position is what grants access.

| Protection | Variable | What it prevents |
|---|---|---|
| Origin check on POST/PUT/PATCH/DELETE (403) | `JACKUI_ORIGIN_CHECK` | A page of another origin changing state: any mutation when auth is off, the RPC, and refresh/logout requests from a sibling subdomain, which `SameSite` treats as the same site |
| CORS from an explicit list | `JACKUI_ALLOWED_ORIGINS` | A page of another origin reading API responses |
| `frame-ancestors` + `X-Frame-Options` | `JACKUI_FRAME_ANCESTORS` | Clickjacking: a logged-in JackUI placed inside another page |
| `X-Content-Type-Options: nosniff` | — | A response being run as a script or stylesheet it was not declared as |
| `Referrer-Policy: strict-origin-when-cross-origin` | — | URL paths and `?token=` reaching other sites through `Referer` |
| Expected hosts, reported in the log | `JACKUI_ALLOWED_HOSTS` | Nothing is blocked: it shows which host names the server is reached by |

**How your own address is recognized**, in order: no `Origin` header; a request relayed by an edge node, which has already checked it; `Sec-Fetch-Site: same-origin` (set by the browser, so it holds behind a proxy that rewrites `Host`); the origin of `JACKUI_BASE_URL` or an entry of `JACKUI_ALLOWED_ORIGINS`; and, when the browser sent no `Sec-Fetch-Site` (plain-http addresses), an `Origin` that matches `Host`, or `X-Forwarded-Host` when the peer is in `JACKUI_TRUSTED_PROXIES`. The scheme is not compared, because TLS usually ends at the proxy. `Origin: null` and `*` cannot be listed.

**If the UI answers `cross-origin request refused`**, the proxy rewrites `Host` and the page is on plain http: set `JACKUI_BASE_URL` to the address in the browser, or make the proxy preserve `Host`. `JACKUI_ORIGIN_CHECK=off` disables the check.

**CORS details.** `Access-Control-Allow-Credentials` is never sent. Media routes (`isMediaPath`, GET/HEAD only) also answer any origin that presents a `?token=` while auth is on, and Google's Cast receiver (`https://www.gstatic.com`), because a receiver loads playlists, segments and subtitles from an origin of its own.

**Also in place:** the Transmission RPC keeps its session-id handshake, and the `?token=` fallback is restricted to media paths.

### Rate-limiting

**There is no generic rate-limiting on the `/api/*` endpoints.** The only limiters in place are:
- **Login lockout**: 5 attempts → 15 min lock (`internal/auth/lockout.go`)
- **Bandwidth throttling**: anacrolix rate.Limiter (torrent bytes only)
- **AI client RPM cap**: optional, per model provider

**Decision (CA-0.5.2):** Accept the risk of having no generic rate-limiting, with the following justifications:
1. The supported deployment is behind a reverse proxy on a trusted network; rate-limiting is best implemented at the proxy layer (nginx/Caddy) for external exposure scenarios.
2. Adding rate-limiting in Go would introduce configuration complexity, shared state, and sliding-window vs. fixed-window decisions with no clear benefit for the current deployment model.
3. Auth endpoints (register, forgot, reset) have login lockout — the most critical vector. Email spam via register/forgot would be mitigated by a frontend CAPTCHA when needed.
4. External API consumption (TMDB, Jackett, OpenSubtitles) is already handled ad hoc via per-provider RPM config.

**Accepted risks:**
- User enumeration via `/api/auth/register`, `/api/auth/forgot`, `/api/auth/reset`
- Abuse of `/api/search` and `/api/tmdb/*` without throttling, potentially overloading external services
- `/api/subtitles/download/:fileId` without throttling
