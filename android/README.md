# JackUI for Android TV

Native Android TV client for JackUI — epic [#203](https://github.com/lgldsilva/jackui/issues/203).
Kotlin + **Compose for TV** (`androidx.tv:tv-material`), **Media3 ExoPlayer** (+ HLS, MediaSession), OkHttp, Hilt, DataStore + Android Keystore, Coil.

## Status (3 slices)

| Slice | Scope | State |
|-------|-------|-------|
| **1** | Gradle monorepo, typed API client, secure credential storage, **Server Setup** (manual URL + mDNS), **device-code pairing** (code + QR, polling with backoff/expiry/cancel), profile PIN, logout/change server, D-pad shell with placeholders, CI | ✅ #375 |
| **2** | **Home** (Continue Watching, Trending, Favorites rails), **Search** (keyboard with debounce + voice via `RecognizerIntent`, category filter), **Details** (header, file tree, Watch/Resume, favorite/unfavorite), authenticated card art | ✅ #378 |
| **3** | **Player**: Media3 ExoPlayer, device caps (`MediaCodecList` + `AudioCapabilities`) → probe → **direct play or HLS transcode** (decoder failure → HLS fallback), audio/subtitle side panel (embedded, sidecar, OpenSubtitles; per-file memory), viewer lease, progress every 15 s + on pause/stop, D-pad HUD with hold-to-scrub, MediaSession; Details/Home show the new resume point; saveable page stack; Compose UI tests with `performKeyInput` (Robolectric) | ✅ this PR |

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
          api/Player* PlayerClient (probe, sidecars, OpenSubtitles, viewer lease, progress) + parsers
          player/     DeviceCapabilities (caps tokens), PlaybackPlanner (direct vs HLS), PlaybackUrls,
                      TrackMenu, ProgressTracker, PlayerController (state machine + recovery),
                      TrackPreferences, RemoteKeys/Scrubber (key map, hold-to-scrub), PlaybackErrors
  app/    Android TV app — Compose for TV screens, Hilt wiring, DataStore, Keystore cipher, NsdManager discovery,
          Media3 player (ui/player), AndroidCapabilitiesProvider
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
./gradlew :app:assembleDebug :app:lintDebug :app:testDebugUnitTest   # unit tests incl. Compose UI (Robolectric)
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

Player (slice 3) — same bearer rules; media requests get the header from an OkHttp **network**
interceptor (fresh token per request, only this server's `/api/` paths, checked on every hop), so no
token ever lands in a URL, an HLS child playlist or the server's access log:

| Step | Call | Notes |
|------|------|-------|
| Activate | `GET /api/stream/info/:hash`, then `POST /api/stream/add` `{magnet, infoHash}` only if needed | pages restored after process death read the active torrent first and re-add it only when the server dropped it (the restored bare magnet would otherwise replace the library's portable one) |
| Capabilities | `GET /api/stream/probe/:hash/:file?caps=h264,hevc,mkv,eac3,…` | caps = ffprobe names this TV decodes (`MediaCodecList`) or passes through to the AV receiver (`AudioCapabilities`); the server answers `playMethod` + `reason` (older servers: same rules evaluated on the TV). A frame taller than the decoder's max height also goes to HLS (software decoders count up to 1080p only); so does a chosen audio track the TV can't decode (the server only checks the default one) |
| Direct play | `GET /api/stream/:hash/:file` (Range) | any container ExoPlayer demuxes (MKV, MP4, TS, AVI, WebM…) |
| HLS | `GET /api/stream/hls/:hash/:file/index.m3u8?audio=<stream>&playback=<id>` | VOD master; `playback` isolates this player's encoder; the master's audio renditions are switched natively (remembered track included); a single-rendition master reloads with `?audio=` |
| Fallback | decoder error on direct play → HLS once at the same position (other errors are shown, with Retry) | network → ≤ 3 reloads with backoff; 401 → renew token + reload once |
| Subtitles | `/api/stream/subtrack/:hash/:file/:track` (embedded text → VTT), `/api/stream/sidecars/:hash/:file` + `/api/stream/sidecar/:hash/:idx`, `/api/subtitles/auto/:hash/:file?langs=` + `/api/subtitles/download/:id` | direct play shows embedded text straight from the container (no server-side extraction); otherwise the subtitle is **fetched by the app first** (up to 6 min — `subtrack` answers only after ffmpeg read the whole file) and handed to Media3 as a `data:` URI, so a slow, failing or unparseable subtitle shows a HUD status instead of stopping the video; bitmap subs (PGS/VobSub) are not offered |
| Lease | `POST`/`DELETE /api/stream/:hash/viewer?playback=<id>` | owner-keyed (#197); released after Back on an app-level scope |
| Progress | `PUT /api/library/progress` `{infoHash, fileIndex, position, duration}` | every 15 s while playing, on pause/background, on stop and at the end (watched ≥ 90 %); sent on an app-level scope so Back never cancels it; leaving before anything played saves nothing |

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
- Compose UI tests run on the JVM (Robolectric) for the player overlays (track panels, HUD) with
  `performKeyInput`; the other screens are still covered by build + lint and their logic by `:core`.
  There is no emulator job yet (manual remote-only script below).
- Contract smoke against a real server: `CatalogSmokeTest` (skipped unless `JACKUI_SMOKE_URL` +
  `JACKUI_SMOKE_TOKEN`, a paired device's access JWT, are set; `JACKUI_SMOKE_MAGNET` adds a stream/add round trip).
- Details activates the torrent on the server (`/api/stream/add`), exactly like the web contents modal;
  there is no side-effect-free "metadata only" endpoint yet.
- HDR / Dolby Vision and 10-bit capability are not part of `caps` yet (the server probe does not report them):
  a 10-bit HEVC file on an 8-bit-only decoder fails direct play and falls back to HLS.
- A process-death restore of the Player page restarts from the request's resume point (the last
  heartbeat is on the server, so Continue Watching is right either way). The saved page stack keeps
  only a bare info-hash magnet (never an indexer URL or tracker passkey), so a restored torrent
  relies on the server's cached metadata / DHT; going to background updates the saved resume point.
  A configuration change keeps the session and resumes where it was.
- HLS audio renditions that share a `NAME` (two untitled tracks in the same language) are merged
  by Media3; the TV then picks by label/language, which cannot tell them apart (server follow-up:
  unique rendition names).
- Profile switching (`GET /api/auth/device/profiles`) is not wired yet.

## Player: remote-only test script (emulator or TV)

1. Pair, open a title, press **Watch** — "Preparing playback…" then video. The HUD shows *Direct play*
   or *Transcoding on the server (reason)*; it hides after 5 s while playing.
2. HUD hidden: **←/→** scrub ±10 s (hold: 30 s, then 60 s steps; the seek happens on release),
   **center** play/pause, **↑/↓** show the HUD. Media keys (play/pause, FF/REW ±30 s, stop) work anywhere.
3. HUD shown: D-pad over −30/−10/Play/+10/+30/**Audio**/**Subtitles**; the side panel opens on the
   current choice; **Back** closes the panel, a second **Back** leaves the player.
4. Back on Details: **Resume at mm:ss** points at where you stopped; Home's Continue Watching too.
5. Pick a subtitle / audio track, leave, play the same file again: the choice is remembered.
6. On a server with an HEVC/DTS file and a TV without the decoder: the HUD says transcoding (or the
   direct play fails and the player switches to HLS by itself at the same position).

## ffmpeg audio decoders (optional)

Media3's `decoder-ffmpeg` (DTS, TrueHD, AC3 in software) is **not published to Maven**; it has to be
built from the Media3 sources with the NDK ([instructions](https://github.com/androidx/media/tree/release/libraries/decoder_ffmpeg)),
matching the Media3 version in `gradle/libs.versions.toml`. Then:

```bash
./gradlew :app:assembleRelease -Pjackui.ffmpegAar=/path/to/lib-decoder-ffmpeg-release.aar
```

The app detects it at runtime (`FfmpegDecoders`), enables the extension renderers and adds
`ac3,eac3,dts,truehd,…` to `caps`, so those files direct-play instead of being transcoded. Without
the property (CI, default builds) nothing changes: the server transcodes those tracks.
