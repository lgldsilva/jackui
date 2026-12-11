# JackUI for Android TV (and phones / tablets)

Native Android TV client for JackUI — with an adaptive touch layout for phones and tablets — epic [#203](https://github.com/lgldsilva/jackui/issues/203).
Kotlin + **Compose for TV** (`androidx.tv:tv-material`), **Media3 ExoPlayer** (+ HLS, MediaSession), OkHttp, Hilt, DataStore + Android Keystore, Coil.

## Status

| Slice | Scope | State |
|-------|-------|-------|
| **1** | Gradle monorepo, typed API client, secure credential storage, **Server Setup** (manual URL + mDNS), **device-code pairing** (code + QR, polling with backoff/expiry/cancel), profile PIN, logout/change server, D-pad shell with placeholders, CI | ✅ #375 |
| **2** | **Home** (Continue Watching, Trending, Favorites rails), **Search** (keyboard with debounce + voice via `RecognizerIntent`, category filter), **Details** (header, file tree, Watch/Resume, favorite/unfavorite), authenticated card art | ✅ #378 |
| **3** | **Player**: Media3 ExoPlayer, device caps (`MediaCodecList` + `AudioCapabilities`) → probe → **direct play or HLS transcode** (decoder failure → HLS fallback), audio/subtitle side panel (embedded, sidecar, OpenSubtitles; per-file memory), viewer lease, progress every 15 s + on pause/stop, D-pad HUD with hold-to-scrub, MediaSession; Details/Home show the new resume point; saveable page stack; Compose UI tests with `performKeyInput` (Robolectric) | ✅ #380 |
| **3.1** | D-pad Compose UI tests for the screens outside the player (Setup, Pairing, PIN, Home, Search, Details, Settings, the session status screens, shell Back/double-Back); the TV forgets its device key **only** on `401 invalid_device_key` (#379); opt-in signed release | ✅ #385 |
| **3.2** | **Multi-profile** (`GET /api/auth/device/profiles`: picker in Settings / PIN / pairing, one stored key per profile, add a profile by pairing it) and the launcher's **Watch Next** row (Continue Watching, signed deep links back into the player) | ✅ #387 |
| **4** | **Adaptive phone / tablet layout** (bottom navigation, responsive spacing and posters, touch everywhere incl. a touch player with a draggable seek bar, landscape + immersive on phones; TV/D-pad unchanged); pairing asks for a **new code when the server burnt the old one** (503/500 on `/device/token`); the profile list no longer holds the session lock | ✅ this PR |

## Layout

```
android/
  core/   pure-JVM module — everything that is not pixels (compiled + tested on any JDK)
          server/     ServerUrl: strict http(s) URL validation + same-origin resolve
          api/        JackuiApi (OkHttp, no redirects, 1 MiB body cap), typed errors, ErrorKind
          session/    SessionManager (restore/renew/logout, profiles: list/switch/add), EncryptedCredentialStore
                      (active key + the other profiles' sealed keys), Keyring (pure transitions), ProfilePicker,
                      ProfileListing (who asks for the profile list, what its late answer means)
          layout/     FormFactor (TV / PHONE / TABLET) resolved from plain DisplayTraits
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
          watchnext/  WatchNextSync (launcher row ↔ Continue Watching, owner per profile), WatchNextPlanner
                      (pure diff: order, dedupe, limit), WatchNextLinks (signed `jackui://` deep links)
  app/    Android app — Compose for TV screens (adaptive: ui/adaptive + common/Touch.kt), Hilt wiring, DataStore, Keystore cipher, NsdManager discovery,
          Media3 player (ui/player), AndroidCapabilitiesProvider, profile picker (ui/profiles),
          TvProviderWatchNextStore (native `TvContract.WatchNextPrograms`), ProfileScope (ViewModels per profile)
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

The Go handlers are the contract; since #379 `docs/api/openapi.yaml` describes the device
endpoints field-for-field (camelCase, like the server) and is validated against real handler
responses in the server's tests:

| Step | Call |
|------|------|
| Probe | `GET /status` (must carry `status`), `GET /api/auth/config` → `{enabled}` |
| Pairing start | `POST /api/auth/device/start` `{deviceId,name,model}` → `{deviceCode,userCode,verificationPath,expiresIn,interval}` |
| Pairing poll | `POST /api/auth/device/token` `{deviceCode}` → 400 `{error: authorization_pending \| slow_down(+interval) \| expired_token \| access_denied}` or 200 `{deviceKey,deviceKeyId,deviceId,access,expiresAt,mediaToken,mediaExpiresAt,user}`; 503/500 `{code: "pairing_consumed"}` = the server **consumed the single-use code** but failed to finish (see below) |
| Session | `POST /api/auth/device/session` with `Authorization: Device <deviceKey>` (+ `{pin}`) → 200 bundle, 401 `{pinRequired}`, 401 `{code: "invalid_device_key"}`, 429 locked, 403 inactive, 503 transient |
| Profiles | `GET /api/auth/device/profiles` with `Authorization: Device <deviceKey>` → `{deviceId, profiles: [{deviceKeyId, userId, username, hasPin}]}`, 401 `{code: "invalid_device_key"}`, 503 transient |

What the TV does with the device key on each session answer (`JackuiApi.openSession` → `SessionManager`):

| Answer | Key | Screen |
|--------|-----|--------|
| 401 `code: "invalid_device_key"` (unknown/revoked key, or its user is gone) | **forgotten** (server and device id kept) | Pairing |
| 401 without that code and without `pinRequired` (server before #379, where a failed key lookup looked the same) | kept | Pairing + "try the saved key again" |
| 503, other 5xx, 429 without `pinRequired`, network/TLS/timeout | kept | "Server unavailable" + Retry (start-up), or the call fails and the next one retries (renewal) |
| 401/429 `pinRequired` | kept | PIN |
| 403 `status: pending\|disabled` | kept | Account inactive |

**A spent pairing code** (#386): `/device/token` consumes the code before it loads the approver,
stores the key and signs the session, so a 503 (database failing) or 500 (signing) there means the
code is gone — polling it again could only say `expired_token`. The server marks exactly those
failures with `code: "pairing_consumed"` (`codePairingConsumed`, pinned in `docs/api/openapi.yaml`),
and `JackuiApi.pollPairing` checks that code on a 5xx **first**, whatever the message. Without it — a server
from before the code — only the two legacy answers count: 503 `{error: "device session temporarily
unavailable"}` and 500 `{error: "token signing failed"}`, each on its own status. Everything else
stays transient and the same code keeps being polled: an edge's read-only guard (503 `{error:
"primary unavailable (read-only)"}`), a proxy's 502/503/504 or a panic's bare 500 answer before the
code was touched, and never carry `pairing_consumed`. The TV never retries a spent code:
it fetches a fresh code at once and shows it with "approve this new code" (the approval has to be
repeated). After two such replacements in a row it stops and leaves "Get a new code" to the viewer
(a new code only pays off once the server recovers); going to the background and back keeps that
count and the notice.

If the store cannot be written when a key is revoked, the key stays (and the Pairing screen
offers to retry it); the next attempt gets the same answer and tries to forget it again.

### Profiles

The server keeps one live device key per (device, user); the TV stores the **active** profile's key
plus the keys of the other profiles paired on it (each sealed like the first one; older single-key
data loads as the active profile). *Settings → Switch profile* (also offered on the PIN screen, the pairing
screen and the "account inactive" screen when other keys are stored) asks `GET /api/auth/device/profiles` with the active
key (or another stored one when none is active) and merges the answer with the local keys:

| Row | Pick |
|-----|------|
| current profile (listed first) | closes the picker |
| stored on this TV | switches: the previous profile's screens close ("Loading…") and the session reopens with that key (its PIN, if any, is asked; the PIN screen offers *Switch profile* again) |
| listed by the server but not stored here (stale key or another TV's data) | pairs it: the code/QR screen, approved as that user; "Back to the current profile" (focused first) or the remote's Back withdraws the code and reopens the current profile |
| "Add a profile" | same pairing; the new profile becomes active and the others stay (an older key of the same user is replaced) |

The listing follows the session's key rule: only `401 invalid_device_key` forgets the key that asked
(the active one ends the session; the other profiles stay and the pairing screen offers them);
an ambiguous 401, 503, 5xx or a network error keep every key and show the stored profiles with the
error. The request runs **without the session lock** (token renewals for API calls never wait on a
slow list); its answer is judged against what is stored when it arrives: after a logout or a server
change it is dropped, a key forgotten meanwhile makes it stale (nothing changes), and a revocation of
a key the viewer switched away from meanwhile only removes that key (the new session goes on). Keys the server did not list are kept too (only that 401 forgets one). **Log out** now forgets
every profile stored on the TV. Each server + profile gets its own ViewModel scope (`ProfileScope`): Home rails,
Details and the page stack never carry over a switch or a server change, and they are dropped
on sign-out.

### Watch Next (launcher row)

`WatchNextSync` writes Continue Watching to the Android TV launcher's *Watch Next* row through the
platform contract (`android.media.tv.TvContract.WatchNextPrograms`; apps write their own rows
without a permission):

- **Home** mirrors its Continue Watching rail (the server's view: unfinished titles) into the row;
  the **player**, when it closes, updates that title's resume point (or removes it once watched, ≥ 90 %).
- One row per info-hash, newest engagement first, at most 16; duplicate/stale rows are deleted and
  unchanged rows are not rewritten (`WatchNextPlanner`).
- A row opens `MainActivity` **explicitly** (an `intent:` URI with the component; there is no
  `jackui://` intent filter) with `jackui://play?h=&f=&t=&n=&k=` (or `details` when the file is not known).
  The link carries a per-install random secret (`k`), checked in constant time with strictly validated
  values, so another app cannot make the TV play something by forging one. The player opens like a
  restored page (bare info-hash magnet, the server activates it); Back returns Home.
- A different profile, a sign-out or a server change **empties the row** (every row of the app)
  **and rotates the secret**, so the previous profile's titles and links are gone. Each write carries
  the profile it was made for; one that lands after the switch (a player closing late, a slow Home
  answer) is dropped.
- Devices without the TvProvider (phones, some emulator images) or a provider that refuses us turn
  the feature off for the process; any other failure (a rejected row write, local storage) is
  retried on the next update. Nothing throws into the UI.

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

## Signed release

`assembleRelease` signs the APK only when **all four** values are given, as Gradle properties or
environment variables. A Gradle property wins over the variable; an empty value counts as missing.
Keep them out of `android/gradle.properties` (it is committed; Gradle reads it too) and out of the
repo (`*.jks`/`*.keystore` are git-ignored). A relative `storeFile` is resolved against `android/app/`.

| Gradle property | Environment variable |
|-----------------|----------------------|
| `jackui.release.storeFile` | `JACKUI_RELEASE_STORE_FILE` |
| `jackui.release.storePassword` | `JACKUI_RELEASE_STORE_PASSWORD` |
| `jackui.release.keyAlias` | `JACKUI_RELEASE_KEY_ALIAS` |
| `jackui.release.keyPassword` | `JACKUI_RELEASE_KEY_PASSWORD` |

```bash
keytool -genkeypair -keystore ~/jackui-tv.jks -alias jackui-tv -keyalg RSA -keysize 4096 -validity 10000
export JACKUI_RELEASE_STORE_FILE=~/jackui-tv.jks JACKUI_RELEASE_KEY_ALIAS=jackui-tv
read -rs JACKUI_RELEASE_STORE_PASSWORD && export JACKUI_RELEASE_STORE_PASSWORD   # not in shell history
read -rs JACKUI_RELEASE_KEY_PASSWORD && export JACKUI_RELEASE_KEY_PASSWORD
./gradlew :app:assembleRelease
# → app/build/outputs/apk/release/app-release.apk (check: apksigner verify --print-certs)
```

With none of them (CI, default builds) the result is `app-release-unsigned.apk`, as before. A partial
set, or a store file that does not exist, fails release builds (at `preReleaseBuild`) instead of quietly
producing an unsigned APK; debug builds and tests ignore the signing values.
Keep the keystore: an update must be signed with the same key. CI does not sign (no secrets in the workflow).

## Security notes

- **Only the device keys are persisted** (the active profile's and the other stored profiles'),
  each sealed with AES-256-GCM under a non-exportable Android Keystore key; access/media JWTs and an entered PIN live in memory only. If the key no longer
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
- Logout forgets every stored profile key locally. Revoke it server-side from the web UI (*Settings → Account → Devices*):
  `amr=device` tokens are not allowed to manage devices.

## Phones and tablets (adaptive layout)

The same APK runs on a TV, a phone and a tablet. `FormFactor` (`:core/layout`) decides, from the
configuration and the width the content actually gets (so split screen counts):

| Device | Form factor | Layout |
|--------|-------------|--------|
| `uiMode` television, a `android.software.leanback` device, or **no touchscreen** (a remote-driven box that does not report TV mode) | `TV` | the original 10-foot layout: side rail, initial focus on every screen, D-pad HUD — unchanged |
| touch, window narrower than 600 dp (a phone held upright) | `PHONE` | bottom navigation bar, 16 dp margins, 112 × 162 dp posters, search field on its own row with the buttons under it, category chips scroll sideways, pairing code with the QR under it, wrapping action rows |
| touch, 600 dp or wider (tablet, phone on its side) | `TABLET` | the side rail (narrower), medium spacing and posters |

On every touch layout: tv-material's Button / Card / ListItem only click on the D-pad's Enter,
so `Modifier.tapToClick` adds the tap (with the component's own pressed look, no second focus
target — remote navigation is unchanged); lists and rails scroll under the finger; no button is
focused on arrival (a keyboard's first arrow key still enters the screen); session screens scroll;
content stays clear of the system bars, cutouts and the keyboard (target SDK 36 phones draw edge
to edge). The manifest no longer locks the orientation.

Rotating a phone switches bottom bar ⇄ rail without losing the tab's state (it is moved, not
rebuilt); the search field is laid out by touch vs TV, never by width, so it keeps the keyboard.

**Touch player**: a tap on the video shows/hides the controls (or closes an open track panel), a
double tap on the left/right half seeks −/+10 s. The controls: Back + title on top, −10 s /
Play-Pause / +10 s in the middle, and at the bottom the source line, a **seek bar** (tap to jump,
drag to preview and seek on release, the thumb waiting on the target until the player gets there;
accessibility services can set it too; every control keeps the controls up) and Audio / Subtitles
(the panels take the full width on a narrow screen). On a phone (smallest width < 600 dp) the
player turns the screen to landscape (sensor) and hides the system bars; leaving it gives both
back. The D-pad HUD, hold-to-scrub and remote keys are what a TV still gets.

## Known gaps (tracked for later slices)

- The client is hand-written against the Go handlers. Since #379 the OpenAPI device schemas match
  them (camelCase), so generating the device client from the spec is now possible but not done.
- Phone / tablet: still tv-material components (dark 10-foot theme, no Material 3 phone widgets,
  no ripple, the pressed look instead); no picture-in-picture, no Chromecast; Watch Next and voice
  search only where the platform offers them; the touch layouts were tested on Robolectric
  viewports, not yet on a real phone.
- Compose UI tests run on the JVM (Robolectric). The TV ones are remote-only (key events, no touch): the player
  overlays (`PlayerUiTest`) and the other screens through their stateless composables —
  `ServerSetupUiTest`, `PairingUiTest`, `PinUiTest`, `HomeUiTest`, `SearchUiTest`, `DetailsUiTest`,
  `SessionStatusUiTest` (server unavailable / storage failing / account inactive), `ShellUiTest`
  (side rail, Settings, Back to Home, double-Back to exit) and `ProfilesUiTest` (picker rows, Back,
  stored-only list, storage failure); `TvProviderWatchNextStoreTest` runs the Watch Next adapter
  against an in-memory TvProvider (and without one). Not covered: the full-screen player itself
  (ExoPlayer surface), the plain "Loading…" message, and `HomeShell`'s page stack (Back popping
  Details/Player — `PageStackSaverTest` covers only its saved state). They cover initial focus, D-pad moves
  between rows/cards, focus restored on return from Details, and the empty / loading / error states.
  `TvUiTestSupport.press` sends the keys from a physical D-pad `InputDevice`, as a TV remote does
  (Compose only moves focus out of a text field for such events). The Hilt wrappers (`*Screen`) and
  `AppRoot`'s routing are not composed in tests. There is no emulator job yet (manual remote-only script below).
  The phone ones (`ui/adaptive`: `AdaptiveLayoutTest`, `PhoneShellUiTest`, `PhoneScreensUiTest`,
  `PhonePlayerUiTest`) run on a 411 × 891 dp portrait finger-touch viewport (`PHONE_QUALIFIERS`) and
  drive everything with real touch input (`performClick`, swipes, drags on the seek bar), plus the form
  factor per configuration (landscape, `notouch`, TV) and `DeviceConfigurationOverride.ForcedSize`.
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
- Watch Next rows have no poster: card art needs the session's bearer and the launcher cannot
  send it (a `?token=` URL would hand a media token to the launcher). A server-side public,
  short-lived art URL would fix it.
- There is no "remove this profile only" action (the server lets device tokens list profiles but not
  manage devices; Logout forgets every profile on the TV, revocation stays in the web UI).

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
