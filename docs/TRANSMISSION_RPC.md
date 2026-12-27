# Transmission RPC — `*arr` compatibility

## Overview

JackUI can expose a `/transmission/rpc` endpoint compatible with the Transmission RPC
protocol, so **Sonarr**, **Radarr**, **Prowlarr** (and any Transmission-RPC client) can
treat JackUI as if it were a Transmission daemon.

This removes the need to run a separate Transmission — JackUI manages the downloads
directly through its internal worker (anacrolix/torrent), sharing the same storage.

## Enabling the endpoint (opt-in — default OFF)

> [!WARNING]
> The RPC layer is **not exposed by default** — it's a sensitive RPC surface, so it
> ships disabled. Until enabled, `POST /transmission/rpc` returns **404** and the `*arr`
> apps can't connect.

To turn it on, set the env var on JackUI and redeploy:

```yaml
# docker-compose.yml (jackui service)
environment:
  - JACKUI_TRANSMISSION_RPC_ENABLED=1   # accepts "1" or "true"
```

Then `make deploy-auto`. Confirm it's live:

```bash
# 409 = enabled (handshake); 404 = still disabled (flag not applied / no redeploy)
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://jackui:8989/transmission/rpc \
  -d '{"method":"session-get"}'
```

The endpoint only mounts when the flag is on **and** the downloads/streamer stores
exist (always the case in a normal deploy).

## Architecture

```
Sonarr/Radarr/Prowlarr
        │
        ▼  POST /transmission/rpc
┌───────────────────────────────┐
│  internal/transmissionrpc/    │ ← Gin handler (outside /api, no JWT)
│  ┌─────────────────────────┐  │
│  │  dispatch():            │  │
│  │  session-get            │  │
│  │  session-stats          │  │
│  │  torrent-add            │  │
│  │  torrent-get            │  │
│  │  torrent-set            │  │
│  │  torrent-remove         │  │
│  │  port-test              │  │
│  └─────────────────────────┘  │
└──────────────┬────────────────┘
               │
    ┌──────────┴──────────┐
    ▼                     ▼
internal/downloads/     internal/streamer/
(SQLite store)         (anacrolix/torrent)
```

## Implemented RPC methods

### Selecting torrents (`ids`)

| `ids` | Selects |
|-------|---------|
| absent (or `null`) | every torrent in the caller's scope; `torrent-remove` and `torrent-set-location` refuse it |
| number | the download row with the `id` torrent-get reports |
| info-hash string (40 hex digits, any case) | every row of that torrent the caller owns (what Sonarr/Radarr send) |
| list | the union of its numbers and hashes; an empty list selects nothing |
| `"recently-active"` | rows transferring now, or added, queued again, started, finished, archived or whose seed was stopped in the last 60 s. A pause or a failure is not recorded with a time, so such a row is missed until the next full poll; refused by `torrent-remove` and `torrent-set-location`. torrent-get does not return the `removed` array |

Anything else (an unknown id, another type) selects nothing — never everything.

Each download row is reported as a torrent with its own numeric `id`, so a torrent
downloaded as separate files shows several entries sharing one `hashString`. Scope is the
caller's own rows; an admin also sees other users' rows and acts on them by number, but
a hash still means the admin's own rows. With auth off, a hash means every row.

`torrent-remove` narrows a hash further: it takes only rows added through this RPC, never
an archived one or one kept seeding (now or once completed). A download the user added by
hand stays even when `torrent-add` answered with it as a duplicate, and repeating a removal
succeeds and does nothing. A number removes the row it names, whatever it is.

### session-get
Returns session configuration. Used by the `*arr` apps to test connectivity.

**Fields:** 61 fields, same names as Transmission 4.1.1 (rpc-version 19). Includes
`version`, `rpc-version`, `rpc-version-semver`, `download-dir`,
`download-dir-free-space`, `seedRatioLimit`, `units`, `speed-limit-*`, `peer-limit-*`,
`queue-*`, `script-torrent-*`, etc.

`speed-limit-down`/`-up` and their `-enabled` flags are the limits configured in JackUI
(Settings), not the ones a scheduled window has in force. `peer-limit-per-torrent` is the
configured connection limit.

### session-set
Admin only (see [Authentication](#authentication)). An omitted field changes nothing.

| Argument | Effect |
|----------|--------|
| `speed-limit-down`, `speed-limit-up` | Global limits in kB/s (1 kB = 1000 bytes, the `speed-bytes` of `units`), saved in Settings. Each direction is independent. A limit alone does not switch a disabled direction on: it is remembered (until a restart) for the day it is enabled. `0` is ignored: JackUI cannot block all transfer |
| `speed-limit-down-enabled`, `speed-limit-up-enabled` | Switches the direction off or back on at its limit. Without a known limit it stays off, and session-get says so |
| `alt-speed-down`, `alt-speed-up`, `download-queue-size`, `seed-queue-size` | Kept in memory and reported back; no effect on transfers |
| anything else, including `alt-speed-enabled`, `download-queue-enabled`, `seed-queue-enabled` and `start-added-torrents` | Ignored. session-get reports what is true: `false`, `true`, `false` and `true` |

`group-set` on the group `Default` takes the same speed arguments, and `group-get` reports
them; other groups do not exist (setting one succeeds and does nothing).

### session-stats
Returns session statistics. Used by Prowlarr to test connectivity.

**Fields:** `activeTorrentCount`, `downloadSpeed`, `uploadSpeed`, `pausedTorrentCount`,
`torrentCount`, `cumulative-stats`, `current-stats`.

### torrent-add
Adds a torrent to download. Accepts:

| Type | Example |
|------|---------|
| Magnet URI | `magnet:?xt=urn:btih:<hash>&dn=...` |
| Bare infohash | `abcdef0123456789abcdef0123456789abcdef01` |
| .torrent URL | `https://example.com/file.torrent` |

**Params:** `filename` (required), `download-dir` (→ mapped to category), `paused`
(start paused).

**Response:** `{ "torrent-added": { "id", "hashString", "name" } }`

### torrent-get
Lists torrents with selectable fields. Used by the `*arr` apps to poll progress.

**50 supported fields:** `id`, `hashString`, `name`, `status` (TR_STATUS_*),
`totalSize`, `percentDone`, `rateDownload`, `rateUpload`, `downloadDir`, `addedDate`,
`doneDate`, `error`, `errorString`, `leftUntilDone`, `haveValid`, `peersConnected`,
`eta`, `isFinished`, `isStalled`, `labels`, `trackers`, `uploadRatio`, `queuePosition`,
`bandwidthPriority`, `recheckProgress`, `secondsDownloading`, `secondsSeeding`,
`files`, `fileStats`, etc.

- `rateDownload` and `rateUpload` are in bytes/s.
- `labels` holds the category and nothing else. The tracker is never a label.
- `trackers`, `trackerStats` and `trackerList` hold announce URLs only. They are empty for a
  torrent whose row names no tracker, and while a torrent whose tracker is an indexer name
  is not loaded.
- `peerLimit` (also `peer-limit`, `maxConnectedPeers`) is the limit the torrent runs with,
  or resumes with when paused.
- Always the default, whatever torrent-set received: `downloadLimited` and `uploadLimited`
  (`false`), `seedRatioMode` and `seedIdleMode` (`0`, the session's), `honorsSessionLimits`
  (`true`), `sequentialDownload` (`false`), `bandwidthPriority` (`0`, even though it can be
  set).

**Filter:** `ids` (optional) — see [Selecting torrents](#selecting-torrents-ids).

### torrent-set
Modifies properties of existing torrents. An omitted field changes nothing.

| Argument | Effect |
|----------|--------|
| `labels` | The first label becomes the category. An empty list is ignored |
| `paused` | Pauses or resumes (JackUI extension) |
| `bandwidthPriority` | Priority of the wanted files, while the torrent is loaded |
| `peer-limit` (also `peerLimit`) | Connection limit, 1 to 65535, while the torrent is loaded. A paused torrent stays paused and resumes with it |
| `trackerList` | Replaces the trackers of the loaded torrent. Not saved; never touches the category |
| `trackerAdd` | Adds trackers to the loaded torrent. Not saved |
| `trackerReplace` | Adds the new URL; the old one stays |

JackUI rejects a protected tracker in `trackerList`, `trackerAdd` or
`trackerReplace` if the open torrent has served a completed download to Drive
over loopback. The torrent engine counts those local reads as uploaded bytes.
Sending that counter to a private tracker would report upload to the swarm
that never happened. Wait for publication to finish and close and reopen the
torrent before attaching the tracker. JackUI also refuses local publication
of private torrents and torrents known to use protected trackers.

Accepted and ignored, because JackUI cannot honour them: `downloadLimit`,
`downloadLimited`, `uploadLimit`, `uploadLimited`, `honorsSessionLimits`,
`seedRatioLimit`, `seedRatioMode`, `seedIdleLimit`, `seedIdleMode` (JackUI's own seeding
rules apply), `sequentialDownload`, `queuePosition`, `group`, `trackerRemove`, `location`,
`files-wanted`, `files-unwanted` and `priority-*`.

### torrent-verify
Re-hashes the row's file, or every file of a whole-torrent row, in the background: the
call returns at once. Only a torrent that is loaded is checked. Progress is not reported
(`recheckProgress` stays `0`).

### torrent-remove
Removes torrents from the download queue.

**Params:** `ids` (required, numbers or hashes), `delete-local-data` (optional, default `false`: the
torrent keeps running and its files stay).

With `delete-local-data: true` every other download row is read first (an unreadable
one fails the call before anything is deleted). Then the rows are removed, the torrents
no row uses any more are dropped with their persisted seed, and the files are deleted:

- **Only the torrent's own files** go: the file a finished row names, otherwise the
  files listed in the torrent's cached metainfo (with their `.part` names). Folders are
  removed only once empty. Without the metainfo a folder is kept.
- **A file something uses stays**: another row (any user, any status, also through a
  symlink, bind mount or hard link), an active torrent, or a publication or promotion not
  finished yet (queued, running, or waiting for a retry or a restart).
- **A move in progress keeps both its ends**: while files are being moved or promoted in
  JackUI (queued or running, by any user), neither the source nor the destination is deleted.
  A promoted folder that a restart cut short and that then found other content at its
  destination blocks both too, until that conflict is resolved and JackUI, restarted,
  finishes the move.
- **The files are looked at once, during the request.** What is in use at that moment, or
  written afterwards by a download that was just stopping, stays on disk; removing the
  last user later does not delete it. The tables are read again at least every 100 ms
  while files are deleted, so a use that begins within that window can still lose a file.

Row removal succeeds in any case; files are left in place, with the reason in the log,
when they are outside the download and cache roots, reached through a symlink, part of a
published Drive copy, of another size than the torrent or the row says, or when the row is
archived, linked (dedup), a kept seed, or was never placed by the download worker.

In the shared library only what auto-promote put there is deleted (an `*arr` download in
the folder frozen for it, even if its label changed since). What a user promoted by hand
never is. A torrent an `*arr` added stays its own even if a user later asks for the same
one: they share the row, and the `*arr` removing it removes it for both.

### Other methods

| Method | Behaviour |
|--------|-----------|
| `port-test` | Returns `{ "port-is-open": true }` |
| `blocklist-update` | No-op, returns `{ "blocklist-size": 0 }` |
| `free-space` | Returns free space in `download-dir` |
| `torrent-set-location` | Succeeds only for the location the torrent already has (its folder or the reported `downloadDir`); any other one, with or without `move`, is refused with an error: JackUI does not move the data yet and never records a path the data is not at |
| `torrent-rename-path` | No-op (accepted without error) |

## Authentication

The endpoint follows the Transmission handshake:

1. Request without `X-Transmission-Session-Id` → **HTTP 409** with the
   `X-Transmission-Session-Id` and `X-Transmission-Rpc-Version` headers.
2. Client retries with the header → request processed.

When JackUI auth is **enabled** (`JACKUI_AUTH_ENABLED=1`):
- The client must send **Basic Auth** (a JackUI username/password).
- The session-id is only issued after valid credentials.
- Downloads are associated with the authenticated user's **userID**.
- Only **active** accounts are accepted: `guest`, `pending` and `disabled`
  accounts get **HTTP 401**, even with the right password.
- A session lasts **1 hour** from the handshake (absolute, not idle). After
  that the client gets a 409 and re-authenticates transparently — this is what
  makes a disabled account, a role change or a new password take effect.
- `session-get` reports only the caller's own `session-id` (empty when auth is
  off).
- `session-set` and `group-set` change settings shared by every user (global
  rate limits, queue, alt-speed), so they are **admin-only**; other users get
  `"result": "forbidden: admin only"`.

> **MFA limitation.** Transmission clients can only send Basic Auth, so an
> account with MFA (TOTP) enabled authenticates here with its
> **password alone** — the second factor does not protect this endpoint. If
> that matters, give the `*arr` a dedicated non-admin account without MFA and
> a long random password, and keep the endpoint off the public internet.

A web page of another origin is refused with **HTTP 403** before the handshake;
`*arr` clients send no `Origin` header. To use a web Transmission frontend
hosted elsewhere, add its origin to `JACKUI_ALLOWED_ORIGINS`; it can then read
and send `X-Transmission-Session-Id`. A browser extension needs its own origin
there: `chrome-extension://<id>`, or `moz-extension://<uuid>`, which Firefox
generates for each installation.

When auth is **disabled**:
- Any request is accepted (there's no auth store to validate against).
- All downloads are associated with **userID 0** (system).
- To associate downloads with a specific user, **enable auth**
  (`JACKUI_AUTH_ENABLED=1`) — the RPC endpoint uses the same auth store.

## Status mapping

| JackUI status | Transmission status | Code |
|---------------|--------------------|------|
| `queued` | TR_STATUS_DOWNLOAD_WAIT | 3 |
| `downloading` | TR_STATUS_DOWNLOAD | 4 |
| `completed` | TR_STATUS_SEED | 6 |
| `paused` | TR_STATUS_STOPPED | 0 |
| `failed` | TR_STATUS_STOPPED | 0 |

## Internal worker integration

`torrent-add` creates a row in `internal/downloads/` with `FileIndex = -2`
(`FileIndexWholeTorrent`) so an *arr client gets **Transmission semantics**: the
ENTIRE release is downloaded, not just one file. This matters for season packs and
any multi-file release — Sonarr/Radarr import every file, so fetching only the
"best file" would import broken. When the worker (`worker.go`) processes it:

1. Calls `streamer.EnsureActive()` to add it to the anacrolix swarm.
2. Waits for metadata (GotInfo).
3. Calls `t.DownloadAll()` — marks every piece of every file as wanted.
4. Tracks aggregate progress over the whole torrent.
5. On completion, `moveCompletedTorrent()` moves the full directory tree to the
   download dir (preserving the torrent's internal structure).

> The JackUI **UI** download path is unchanged: a play/download started inside
> JackUI still uses `FileIndexAuto` (-1) → `pickBestFile()` (single best media
> file) for streaming, or an explicit `FileIndex` when the user picks one file.
> The Transmission-RPC entry point, the watch folder and the watchlist
> auto-download take the whole torrent.

## Configuring Sonarr/Radarr

Settings → Download Clients → **+** → **Transmission**:

| Field | Value |
|-------|-------|
| **Type** | Transmission |
| **Host** | JackUI host/IP (e.g. `jackui` on the NPM bridge, or the server IP) |
| **Port** | `8989` (JackUI's port — **not** a separate Transmission port) |
| **Url Base** | `/transmission/` — the `*arr` POSTs to `<UrlBase>rpc`, yielding `/transmission/rpc`. ⚠️ Do **not** enter `/transmission/rpc` here (it becomes `/transmission/rpc/rpc` → 404). |
| **Use SSL** | only if you reach JackUI over HTTPS (e.g. via NPM with TLS) |
| **Username / Password** | a JackUI user's credentials **if** `JACKUI_AUTH_ENABLED=1`; blank if auth is off |
| **Category** | e.g. `tv-sonarr` / `radarr` (becomes the `download-dir` → subfolder/category) |

Click **Test** — the `*arr` performs the 409 → session-id handshake and a
`session-get`. Green = OK. "Unable to connect" is almost always the flag being off
(404) or a wrong Url Base.

## Configuring Prowlarr

Prowlarr uses `session-stats`/`session-get` only to test connectivity — same fields as
Sonarr/Radarr (Settings → Apps, or as a test download client). The actual download flow
happens in Sonarr/Radarr, which receive the release from Prowlarr.

## Files created/modified

| File | Kind | Description |
|------|------|-------------|
| `internal/transmissionrpc/handler.go` | New | Gin handler + RPC methods |
| `internal/transmissionrpc/*_test.go` | New | Unit tests |
| `cmd/server/main.go` | Modified | Init + route registration (behind the opt-in flag) |
| `internal/downloads/worker.go` | Modified | `FileIndex=-1` support + `pickBestFile()` |
| `internal/downloads/store.go` | Modified | `SetFileIndex()` |
| `docs/TRANSMISSION_RPC.md` | New | This document |

## Testing

```bash
# transmissionrpc package tests
go test ./internal/transmissionrpc/... -v

# worker tests (include pickBestFile)
go test ./internal/downloads/... -v

# curl against a running server
curl -s -X POST http://localhost:8989/transmission/rpc \
  -H "Content-Type: application/json" \
  -d '{"method":"session-get"}'

# full handshake (409 → session-id → request)
SESSION_ID=$(curl -s -D - -X POST http://localhost:8989/transmission/rpc \
  -d '{"method":"session-get"}' 2>&1 | grep X-Transmission-Session-Id \
  | awk '{print $2}' | tr -d '\r')
curl -s -X POST http://localhost:8989/transmission/rpc \
  -H "Content-Type: application/json" \
  -H "X-Transmission-Session-Id: $SESSION_ID" \
  -d '{"method":"session-get"}'
```

## Limitations / TODO

- [ ] `uploadRatio` / `uploadedEver` return 0 (we don't track per-torrent upload).
- [ ] `torrentFile` returns empty (we don't store `.torrent` files on disk).
- [ ] `torrent-set` ignores per-download seed limits (accepted without error).
- [ ] `files` `begin_piece`/`end_piece` are generic (don't reflect the real torrent layout).
- [ ] Frequent `*arr` polling (~every 10s) over `ListAll()` + `streamer.Get()` can be
      costly with many torrents — consider caching the response.
