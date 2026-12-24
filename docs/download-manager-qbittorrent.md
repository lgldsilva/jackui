# qBittorrent to JackUI capability map

Scope is the native web application. The external qBittorrent and Transmission send actions remain independent. A scheduler slot represents one torrent even when the list shows many files. Each manager action must identify its actual target before it runs.

Sources for the comparison are the [desktop feature list](https://www.qbittorrent.org/), [WebUI API reference](https://github.com/qbittorrent/qBittorrent/wiki/WebUI-API-%28qBittorrent-5.0%29), [API changes](https://github.com/qbittorrent/qBittorrent/blob/master/WebAPI_Changelog.md) and [release notes](https://www.qbittorrent.org/news). Rows group related operations by user task. This is a product comparison, not a promise of API compatibility or certification of a particular libtorrent build.

P0 is the current implementation target under review. Keep means preserve the existing JackUI path. P1 and P2 are recommendations for subsequent work. External covers capabilities better left to the external client, browser, operating system or service operator.

## Transfer manager

| qBittorrent workflow | JackUI equivalent or gap | Recommendation and acceptance |
| --- | --- | --- |
| Transfers table, sidebar and lower details | Manager, classic view, monitor | P0. Keep footer visible and last row reachable with details open and closed. Check phone, desktop and keyboard resizing. |
| Torrent row and content tree | Queue grouped by hash, files in details, Drive packs | P0. The table always shows the grouped queue (torrent, pack or stream per row); the flat file list lives only in the details panel, which opens on the tab used last (files the first time) and keeps it when the parent changes. The old filesView preference is ignored. Keep queue slots, per-file controls in the panel and distinct Drive accounts. |
| Name, size, done, status, remaining | Manager files endpoint plus legacy queue | P0. Show actual file names, distinguish pending metadata from zero bytes and avoid using allocated space as progress. |
| Speeds, ETA, finish time and completion date | Torrent rates and publication progress | P0. Sample positive file deltas, distinguish upload and download, leave estimates blank on verification or insufficient samples. |
| Seeds, peers, availability, ratio, active time | Live torrent details and monitor | P0. Show shared metrics once per torrent. P1 for availability and historical activity where the engine provides samples. |
| Peer client, address, direction, speed and traffic | Download inspection | P0. Show who sends and receives using connection counters. Only authenticated interactive administrators may see complete endpoints. Mask all other views. |
| Add peer, ban peer, permanent IP filter | Shared engine with multiple owners | Planned, not implemented (owner decision, 2026-12-21): offer adding and banning peers natively, with restrictions. Banning is admin-only, because the engine is shared and a personal command must never disconnect other users. The permanent IP filter stays external. |
| Tracker status, seeds, leeches and errors | Tracker domains and stream scrape | P0. Keep domains when live data is unavailable. Exclude passkeys and private query strings. |
| Add, edit, remove trackers, force announce | No equivalent manager editor established | P1. Require ownership and network policy checks before enabling mutations. |
| Search, state, tracker and category filters | Sidebar with one count per torrent: the server's display state, activity, H&R risk, archive, category tree, tracker host and Drive server, combined with AND and remembered in the browser. Search by name, path or hash with wildcards or a regular expression | Keep. A refused expression is explained and never empties the list. Tags and tracker status need the backend first. |
| Sorting, column picker and saved widths | Transfers table: 27 columns, 11 shown at first; order, widths, two-level sort and look (stripes, state colors, hidden zeros, compact rows) kept in the browser | Done for transfers and for the file list, each with its own preferences and reset. Tags, availability, popularity, per-transfer limits and reannounce have no column: the list API does not carry them. |
| Multiple selection, context menu, keyboard | Row menu (right click, Menu key, Shift+F10) and toolbar with an overflow button. Both offer the actions the cards have, only where they apply. A right click on a selected row acts on the whole selection and each item states how many rows it reaches. Ctrl/Cmd click toggles a row and Shift click takes a range; Ctrl+A selects all and the table menu inverts. Arrows, Home and End walk the rows (with Shift they select), Esc clears the selection and then closes the details, Ctrl+F goes to the search. Delete asks to remove the selection, or the focused row; Shift+Delete asks with the files ticked. | P0. Deduplicate by target, confirm package effects, suppress unsupported commands and report partial failures in one message. P1 for a configurable double click, and for rename, reannounce and queue keys once those actions exist. |
| Start, stop, remove, delete data | Pause, resume, stop seed, archive and delete are distinct items of the row menu. On a Drive row, stop seeding and cancel upload are separate too. Remove asks once, takes the whole torrent whatever the tab shows (archived items only from the Archived tab) and can also delete the files of the local downloads (off by default, permanent), then says which files stayed and why | Keep. Today stop seed removes the row and retains disk data. Planned, not implemented (owner decision, 2026-12-21): stop seed keeps the row, and Remove becomes a separate action. Never equate stopping a seed with pause. |
| File selection, priority, sequential and first or last pieces | File priorities and on-demand playback | Keep playback. P1 for explicit per-file queue controls and streaming priority explanations. |
| Queue position, forced start and concurrency | Worker schedules per torrent | P1. Show effective position and capacity. Preserve fairness between owners. |
| Force recheck and missing files | Download recheck ("Verify data" in the row menu; it queues the download again, even a paused one) and boot recovery | Keep. P1 for verification progress, missing paths and retry history. |
| Piece map, availability and web seeds | Engine-specific diagnostics | P2. Add read-only diagnostics only if affordable for large torrents. |
| Set location, rename, relocate, allocate | Destination picker, mounts and promotion | Keep scoped paths. P1 for safe relocation preview and conflicts. P2 for rename and allocation policy. |
| Categories, tags and automatic management | Category directories and library organization | P1. Separate personal tags from disk paths and preview automatic moves. |
| Global rates, alternative limits and timer | Network panel and bandwidth scheduler | Keep local timezone. P1 for per-transfer limits, effective policy and graphs. |
| Share ratio, seed time, inactive limits | Auto-seed, manual controls and risk warnings | P1. Add scoped goals and explicit actions on completion. |
| Transfer history, statistics and speed graph | Live monitor and stats | P1. Retain bounded samples, handle restarts and avoid double counting packs. |

## Rest of the application

| qBittorrent workflow | JackUI equivalent or gap | Recommendation and acceptance |
| --- | --- | --- |
| Add magnet, URL or torrent, choose files and destination | Search, native add flow and send to external client | Keep external routing. P1 for missing import formats, duplicate preview and per-file choices. |
| Copy magnet, hash, export torrent or session | Row menu: copy name, info hash, magnet and path (never an indexer link or the live swarm's trackers); export .torrent for one torrent loaded on the serving node | P1. The copied magnet is the user's own and the exported file is the cached metainfo, so both may carry a passkey: exclude tracker secrets by default. P2 for portable export and restore. |
| Federated search, categories, plugins | Jackett search, Discover and favourites | Keep provider integration. External for arbitrary plugin installation. |
| RSS feeds, rules, regular expressions and automation | Discovery feeds and watch workflows have different semantics | P2. Preview matches and duplicates before enabling automatic downloads. |
| Watched folders and completion hooks | Library promotion and publication workflows | P2 for scoped import folders and notifications. External for shell execution. |
| Create torrent, private flag, version, pieces and trackers | No native creation flow established | P2 only with demand. Start with explicit source selection and privacy controls. |
| Preview and external player | Streaming, HLS and archive preview | Keep. Show readiness and preserve sandboxing for active content. |
| WebUI, authentication, API and synchronization | JackUI web client, sessions, device access and OpenAPI | Keep owner isolation. P1 for incremental updates after measuring polling cost. |
| Event log, execution log, blocked addresses | Service logs and diagnostics | P1 for sanitized owner-visible errors. External for raw operator logs. |
| DHT, PeX, local discovery, encryption and private torrents | anacrolix backend with different controls | P2. Inventory actual engine support before exposing settings. Preserve private tracker constraints. |
| TCP, µTP, ports, NAT traversal and connection limits | Network status, port probes and deployment config | P2 for operator diagnostics. External for automatic router changes. |
| Proxy, VPN, interface binding, IP ranges and anonymous mode | Deployment network including optional Gluetun | External. Keep network configuration with the operator. |
| Disk cache, memory, async I/O and advanced engine settings | Go runtime and streamer configuration | External. Measure before adding backend-specific tuning controls. |
| Themes, language, shortcuts and accessibility | Browser UI and English / Portuguese locales | Keep translations. P1 for shortcut discoverability, focus and table preferences. |
| Tray, startup, file associations, updates and shutdown actions | Browser and container lifecycle | External. One user finishing a download must not shut down the server. |
| No direct desktop equivalent | Drive publication, multi-user mounts, promotion, archive and playback | Keep. Test separate accounts, shared hashes, hidden rows and retained files. |

## Evidence locations

- Server routes and policy live in `cmd/server/routes.go`, `internal/handlers/manager_files*.go` and `internal/handlers/downloads_batch.go`.
- Queue, controls and details live in `web/src/components/downloads/manager/` and `web/src/components/downloadInspect/`.
- Viewport and existing workflow checks live in `web/e2e/dm-layout.spec.ts` and the download manager and Drive pack scenarios.
- Release requires independent review, focused regressions, full ARM checks and a running-server smoke check. The matrix itself records priorities only.
