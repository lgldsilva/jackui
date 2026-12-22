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

Implemented in `internal/middleware` and applied to every route. They act on what browsers send; native clients (Sonarr/Radarr, the Android/TV app, VLC, curl) send neither `Origin` nor `Sec-Fetch-Site` and are not affected.

**Credentials.** API calls carry a Bearer JWT that the page adds itself, so a browser never attaches it for another site. Two credentials are attached automatically: the refresh cookie (`HttpOnly`, `Secure`, `SameSite=Strict`, sent only to `/api/auth`) and Basic Auth on the opt-in Transmission RPC. With `JACKUI_AUTH_ENABLED=0` there is no credential at all and the network position is what grants access.

| Protection | Variable | What it prevents |
|---|---|---|
| Origin check on POST/PUT/PATCH/DELETE (403) | `JACKUI_ORIGIN_CHECK` | A page of another origin changing state: any mutation when auth is off, the RPC, and refresh/logout requests from a sibling subdomain, which `SameSite` treats as the same site |
| CORS from an explicit list | `JACKUI_ALLOWED_ORIGINS` | A page of another origin reading API responses |
| `frame-ancestors` + `X-Frame-Options` | `JACKUI_FRAME_ANCESTORS` | Clickjacking: a logged-in JackUI placed inside another page |
| `X-Content-Type-Options: nosniff` | — | A response being run as a script or stylesheet it was not declared as |
| `Referrer-Policy: strict-origin-when-cross-origin` | — | URL paths and `?token=` reaching other sites through `Referer` |

`JACKUI_ALLOWED_HOSTS` is **not a protection**: it is a log report of the `Host` headers the server receives that are not on the list, and every request is served. Use it to learn which names your deployment is reached by.

**What the origin check accepts**, in order:

1. a request relayed by an edge node, because the edge is the one that talks to the browser and checks it. **When upgrading, upgrade the primary first and the edge right after it**: an edge refuses to start on a database schema older than its own, and an edge on an older release does not check the requests it relays;
2. `Sec-Fetch-Site: same-origin` or `none`. The browser sets it, so it holds behind a proxy that rewrites `Host`; with `same-site` or `cross-site` only step 4 can accept the request;
3. neither `Origin` nor `Sec-Fetch-Site`, which is a native client;
4. the origin of `JACKUI_BASE_URL` or an entry of `JACKUI_ALLOWED_ORIGINS`;
5. without `Sec-Fetch-Site` (browsers omit it on plain-http addresses), an `Origin` that names the received `Host` or the first `X-Forwarded-Host`. When that host carries a port, the port must match too; when the proxy stripped it, the name decides. The scheme is not compared, because TLS usually ends at the proxy.

`Origin: null`, `*` and wildcard entries are not accepted in `JACKUI_ALLOWED_ORIGINS`; an unusable entry is reported in the log at startup.

**If the UI answers `cross-origin request refused`**, set `JACKUI_BASE_URL` to the address in the browser, or make the proxy preserve `Host` or send `X-Forwarded-Host`. `JACKUI_ORIGIN_CHECK=off` disables the check.

**Embedding.** A dashboard that shows JackUI in an iframe (Homarr, Organizr, Home Assistant...) needs its origin in `JACKUI_FRAME_ANCESTORS`. `https://*.example.com` is accepted; a bare `*` host is not. With an edge node, the setting of the node the browser talks to is the one that applies.

**CORS details.** `Access-Control-Allow-Credentials` is never sent. Media routes (`isMediaPath`, GET/HEAD only) also answer any origin that presents a `?token=` while auth is on, because a media receiver loads playlists, segments and subtitles from an origin of its own.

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
