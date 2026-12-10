# JackUI for Android TV

Native Android TV client for JackUI — epic [#203](https://github.com/lgldsilva/jackui/issues/203).
Kotlin + **Compose for TV** (`androidx.tv:tv-material`), OkHttp, Hilt, DataStore + Android Keystore, Coil.

## Status (3 slices)

| Slice | Scope | State |
|-------|-------|-------|
| **1** | Gradle monorepo, typed API client, secure credential storage, **Server Setup** (manual URL + mDNS), **device-code pairing** (code + QR, polling with backoff/expiry/cancel), profile PIN, logout/change server, D-pad shell with placeholders, CI | ✅ #375 |
| **2** | **Home** (Continue Watching, Trending, Favorites rails), **Search** (keyboard with debounce + voice via `RecognizerIntent`, category filter), **Details** (header, file tree, Watch/Resume → player placeholder, favorite/unfavorite), authenticated card art | ✅ this PR |
| 3 | Player (Media3/ExoPlayer, HLS, caps → probe → direct/HLS, tracks, viewer lease, progress), Compose UI tests with `performKeyInput` | planned |

## Layout

```
android/
  core/   pure-JVM module — everything that is not pixels (compiled + tested on any JDK)
          server/     ServerUrl: strict http(s) URL validation + same-origin resolve
          api/        JackuiApi (OkHttp, no redirects, 1 MiB body cap), typed errors, ErrorKind
          session/    SessionManager (restore/renew/logout), EncryptedCredentialStore
          pairing/    PairingController (RFC 8628 polling state machine)
          setup/      ServerSetupController (manual URL + discovery + probe)
          discovery/  ServerDiscovery interface + `_jackui._tcp` record validation
          qr/         QR matrix (zxing core)
          api/Catalog*  CatalogClient (search, library, trending, favorites, stream/add) + lenient-per-item parsers
          catalog/    CatalogRepository (401 → renew once), Home/Search/Details controllers (state machines),
                      HomeRules (web homeHub port), FileTree, ArtUrls + OwnApiBearerInterceptor, Formats
  app/    Android TV app — Compose for TV screens, Hilt wiring, DataStore, Keystore cipher, NsdManager discovery
```

`:app` is only included when an Android SDK is present (`ANDROID_HOME`, `ANDROID_SDK_ROOT`
or `sdk.dir` in `local.properties`). Without it, `:core` still builds and tests fully.
CI sets `JACKUI_REQUIRE_ANDROID_APP=1`, which turns a missing SDK into a hard failure.

## Build and test

Requirements: JDK 17+ (CI uses 21; JDK 25 works). The Gradle wrapper (9.8.1, checksum-pinned) downloads everything else.

```bash
cd android
./gradlew ktlintCheck              # style for core/ and app/ (works without the SDK)
./gradlew :core:check              # unit tests + Kover gate (≥ 90 % line and branch)
./gradlew :core:koverHtmlReport    # core/build/reports/kover/html/index.html
./gradlew ktlintFormat             # auto-fix style

# with the Android SDK (platform android-37.2):
./gradlew :app:assembleDebug :app:lintDebug
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

### Emulator

Create an Android TV AVD (e.g. *Television 1080p*, API 34+ image) in Android Studio's Device
Manager, start it, then `./gradlew :app:installDebug`. The app shows up in the TV launcher
(banner) and in the regular launcher.

- The emulator reaches the host at `http://10.0.2.2:<port>` (e.g. a `make dev-backend` on `:8989`).
- mDNS usually does **not** cross the emulator NAT: type the address instead.
- Remote: arrow keys = D-pad, Enter = select, Esc = Back.

## How it talks to the server

The Go handlers are the contract (they win over `docs/api/openapi.yaml`, whose device schemas
still use snake_case — see *Known gaps*):

| Step | Call |
|------|------|
| Probe | `GET /status` (must carry `status`), `GET /api/auth/config` → `{enabled}` |
| Pairing start | `POST /api/auth/device/start` `{deviceId,name,model}` → `{deviceCode,userCode,verificationPath,expiresIn,interval}` |
| Pairing poll | `POST /api/auth/device/token` `{deviceCode}` → 400 `{error: authorization_pending \| slow_down(+interval) \| expired_token \| access_denied}` or 200 `{deviceKey,deviceKeyId,deviceId,access,expiresAt,mediaToken,mediaExpiresAt,user}` |
| Session | `POST /api/auth/device/session` with `Authorization: Device <deviceKey>` (+ `{pin}`) → 200 bundle, 401 `{pinRequired}`/invalid key, 429 locked, 403 inactive |

Catalog (slice 2) — every call carries `Authorization: Bearer <access>` (none on open servers); a 401
drops the cached token, renews it from the device key and retries once:

| Screen | Call | Notes |
|--------|------|-------|
| Home · Continue Watching | `GET /api/library?limit=40` | keeps unfinished rows (< 95 %), like the web `homeHub.ts` |
| Home · Trending | `GET /api/tmdb/trending` | 503 (no TMDB key) hides the rail; a poster seeds a search with `originalTitle year` |
| Home · Favorites | `GET /api/stream/favorites` | |
| Search | `GET /api/search?q=&category=` | top-level JSON array; the server has no pagination (the client keeps ≤ 500 rows); categories = the web's Jackett codes |
| Details | `POST /api/stream/add` `{magnet, infoHash}` → `TorrentInfo` | what the web's contents modal does: activates the torrent and, like the web, upserts it into the user's library |
| Favorite / unfavorite | `POST /api/stream/favorite` `{name, infoHash, magnet, reason}` · `DELETE /api/stream/favorite/:name` | unfavorite removes every name the user saved that info hash under |
| Card art | `GET /api/stream/art/:hash` (302 TMDB / 200 / 204) | Coil; bearer added per hop and only to this server's `/api/` paths |

The user approves on a signed-in phone/computer at `<server>/link?code=XXXX-XXXX` (QR shown on the TV).
Server-side discovery is opt-in: `JACKUI_MDNS=1` announces `_jackui._tcp` with TXT `url=`.

## Security notes

- **Only the device key is persisted**, sealed with AES-256-GCM under a non-exportable Android
  Keystore key; access/media JWTs and an entered PIN live in memory only. If the key no longer
  decrypts (keystore wiped, data moved to another device) it is dropped and the TV pairs again.
  Backups and device-to-device transfer exclude all app data.
- **Server URLs** are validated strictly: http/https only; no userinfo, query/fragment,
  whitespace, control or invisible (zero-width/bidi) characters, backslashes. mDNS TXT `url=`
  goes through the same validation; server-provided paths (`verificationPath`) must be
  same-origin paths, so a server cannot point the QR elsewhere.
- **No redirects** on API calls (credentials never leave the origin); bodies capped at 1 MiB;
  tokens must be header-safe printable ASCII before they are stored or sent.
- **Cleartext** is allowed (LAN servers are http; the mDNS URL is http by design) and the
  pairing screen warns about it. HTTPS trusts system CAs only (no user-installed CAs).
- Logout forgets the key locally. Revoke it server-side from the web UI (*Settings → Account → Devices*):
  `amr=device` tokens are not allowed to manage devices.

## Known gaps (tracked for later slices)

- `docs/api/openapi.yaml` describes the device endpoints in snake_case (`device_code`,
  `verification_uri`, …) while the server speaks camelCase; the client follows the server.
  Generating the client from OpenAPI (as the epic suggests) needs the spec fixed first.
- Compose UI tests (`performKeyInput` per screen) and an emulator job land with slice 3;
  slices 1–2 UI is verified by build + lint, and all its logic by `:core` tests.
- Contract smoke against a real server: `CatalogSmokeTest` (skipped unless `JACKUI_SMOKE_URL` +
  `JACKUI_SMOKE_TOKEN`, a paired device's access JWT, are set; `JACKUI_SMOKE_MAGNET` adds a stream/add round trip).
- Details activates the torrent on the server (`/api/stream/add`), exactly like the web contents modal;
  there is no side-effect-free "metadata only" endpoint yet.
- The Player is a placeholder that receives the final `PlayRequest` (info hash, file index, resume); slice 3 plugs Media3 in.
- Profile switching (`GET /api/auth/device/profiles`) is not wired yet.
