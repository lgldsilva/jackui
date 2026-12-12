# Watch folder

A `.torrent` or `.magnet` file dropped into a watched folder is added
automatically, as a **whole torrent**, for a configured owner. The sub-folder
it lands in decides the destination. After it is processed, the file leaves the
folder, so it is never added twice. Issue #392 describes the design.

Off by default. It runs only on the **primary** node and needs auth.

## Layout

```
<JACKUI_WATCH_ROOT>/torrents/       must already exist (operator-created)
├─ <alias>/                         e.g. homelab/, drive/ (configured)
│  ├─ _paused/  _review/  _seed/    modifiers (they combine: drive/_paused/_seed/Cartoons/)
│  └─ <Sub folder>/                 becomes a sub-folder at the destination
├─ _done/<YYYY-MM-DD>/              processed files (owner-only), purged after 30 days
├─ _failed/                         failed files + <name>.error.txt (reason)
└─ _processing/                     internal: claimed files (do not touch)
```

- **Alias** = the first folder, defined in `JACKUI_WATCH_ALIASES` (JSON):
  - `{"kind":"local","base":"/path","subdir":"optional"}`: a whole-torrent
    download (one queue row) under `base[/subdir]/<sub-folders>`. `base` must
    be one of the owner's download destinations (an external mount or a
    promote destination). If it is not, the alias's items fail with
    `destination_invalid`. Local downloads always run on the primary's queue.
  - `{"kind":"drive","account":"…","destination":"<logical id>","node":"optional"}`:
    a direct-to-Drive publication of every file, run by `node` (empty = this
    node). The owner needs a grant for that destination. The sub-folders become
    Drive folders above the pack folder: `Cartoons/<torrent> [hash8]/…`. A
    single-file torrent goes into the sub-folder itself.
- A folder starting with `_` is a **modifier**, accepted at any depth after
  the alias; modifiers combine. Any other `_` folder fails with
  `modifier_unsupported`.

  | Modifier  | Local alias                                   | Drive alias                                              |
  |-----------|-----------------------------------------------|----------------------------------------------------------|
  | `_paused` | added paused (resume it in Downloads)         | **held**: nothing is published until it is started       |
  | `_review` | added paused (resuming it is the confirmation) | **held** for review (same as `_paused`, labelled review) |
  | `_seed`   | keeps seeding once completed, until stopped   | keeps seeding from Drive once published (needs a seedable destination) |

- **Held Drive items** are listed at the top of the owner's Downloads page
  ("Watch folder: N items waiting") with **Start** and **Discard**. The file
  goes to `_done/` when it is held (the ledger keeps what to publish). Start
  hands it to the primary's scanner, which publishes it on its next pass
  (same path, limits and retries as a plain Drive drop; started items run
  even while the share is away). Discard drops a held or starting item; a
  later drop of the same torrent is added again (a starting item whose run
  already created Drive uploads keeps them: cancel the pack in Downloads).
  API (owner-scoped; mounted on nodes with `JACKUI_WATCH_ENABLED`, an edge
  included): `GET /api/watch/held`, `POST /api/watch/held/:id/start`,
  `DELETE /api/watch/held/:id`. The list shows at most 200 items.
- Folder names must be printable ASCII (no `/\:*?"<>|`, no leading or trailing
  space), at most 128 bytes, and at most 8 levels below the alias. File names
  may be any UTF-8 up to 200 bytes.
- Files directly in `torrents/` and folders that are not aliases are left
  alone, and so are hidden and NAS system folders under an alias (names
  starting with `.`, `@` or `#`: recycle bins, thumbnails, snapshots).

## Behaviour

- **Polling scan** every `JACKUI_WATCH_INTERVAL` seconds (default 30). It
  works on Samba/NFS/FUSE shares; no inotify is used.
- **Only stable files** are picked up: same size and mtime on two consecutive
  scans, and not empty. These are ignored: hidden files, `~` files, `.part`,
  `.tmp`, `.crdownload`, and anything that is not `.torrent`/`.magnet`.
- **Claim** = an atomic rename into `_processing/`. The scanner then:
  1. validates the file (64 MiB `.torrent` cap; `.magnet` = one magnet line
     with a v1 infohash, BOM and CRLF accepted);
  2. caches the `.torrent` metainfo on the node;
  3. records the item in the ledger (`watch_folder_items`);
  4. adds it;
  5. moves the file to `_done/<date>/`, or to `_failed/` with a sidecar.
- **Dedup** by infohash + resolved destination (`local:<base>`,
  `drive:<account>/<destination>`). A torrent this folder already added (or
  holds) there, or one the owner already has in Downloads (any status,
  archived included), goes to `_done/` as `<name>.duplicate.<ext>` and is not
  added again. A duplicate is judged again on every drop: once the owner's
  own download is gone, a new drop adds it. To re-add something this folder
  added, an admin deletes its `watch_folder_items` row.
- **Retry**: nothing is retried automatically. Moving a file from `_failed/`
  back into an alias folder retries it. A Drive pack added with some files
  refused (the notification says how many) can be dropped again: the re-run
  only creates the missing files.
- **Drive retries are bounded**: a Drive batch that keeps ending in a
  transient error gives up after 10 attempts (`drive_gave_up`), so it never
  blocks the Drive items behind it.
- If an alias is edited while an item is in `_processing/`, that item
  follows the new destination.
- **Infrastructure errors** leave the file in `_processing/`, and the next
  scan resumes it. Such errors are: the database, the metainfo cache, a busy
  large-parse gate, a Drive batch cut short by a timeout or a shutdown, or a
  failed final move. A restart in the middle is safe: the ledger outcome is
  committed before the file moves, and a local download row is inserted in the
  same transaction as its ledger record.
- **Not blocking**: in each scan, local items run before Drive items. A scan
  stops starting new items after 5 minutes. At most 50 new files are claimed
  per scan. Large items need no confirmation. The notification carries the
  size, the file count and, for Drive, the estimated upload days at
  750 GB/day.
- **Notifications** go to the owner's in-app feed and Web Push, for items
  that are added, already added, or failed. They never carry a magnet or a
  tracker URL.
- **One scanner**: each scan holds a PostgreSQL advisory lock, so two
  primaries that overlap during a rollout never scan at the same time.

## Security

- The folder is opened as an `os.Root` confinement: nothing outside
  `torrents/` can be read, moved or deleted. Symlinks are never followed: a
  symlinked file or folder is skipped, and `torrents/` itself must be a real
  folder. A parent that is swapped for a symlink *inside* the root between
  the walk and the claim may be followed, but it never leaves `torrents/`.
- Moves never overwrite. A taken name gets `.<tag>` before the extension.
- `.torrent` files can carry private-tracker passkeys:
  - announce URLs are never logged;
  - `_done/` and its files are owner-only (0700/0600);
  - stored magnets keep only trackers on public hosts (no peer hints, no LAN
    addresses).

  `_failed/` takes the mode of `torrents/` so the share user can move files
  back from it. Mode changes are best-effort on shares that refuse them.
- Folder and file names are untrusted. Names that are invalid or too long
  fail to `_failed/` (a too-long name gets a shortened one there).

## Known limits

- Drive publication refuses torrents with metainfo over 8 MiB or more than
  65,536 files (`drive_metainfo_too_large`, `drive_too_many_files`). Use a
  local alias for those.
- A private torrent is never sent to another node (`drive_private_remote`).
- A `.magnet` whose metadata cannot be fetched in time fails with
  `drive_unavailable` (no automatic retry): move it back to try again.
- A drop of a Drive pack whose files the owner had cancelled (and that this
  folder did not add) restarts those uploads (the publication service
  restages cancelled files), but it is reported as "already added".
- A held item whose alias is edited to another destination before it is
  started fails (`destination_invalid`) when started: drop it again. A node
  change alone is not detected: the item publishes from the new node.
- Local `_seed` keeps the torrent's handle pinned like a seed-tracker
  torrent; stopping its seed (Downloads → stop seeding) ends it.
- A Drive sub-folder shared by several torrents is one Drive folder. Trashing
  it makes the readback of every pack under it fail until a new upload
  replaces it.
- Two single-file torrents with the same file name in the same Drive
  sub-folder get the same display name, as flat publications already do.
- `_done/<date>` uses the process's local time (the container's `TZ`).
- The repository's `docker-compose.yml` forwards `JACKUI_WATCH_*` but mounts
  no extra folder: put the root under a path the container already sees (a
  storage mount), or add a bind mount. A hand-maintained compose needs the
  variables added by hand.
- A `.magnet`'s trackers are filtered by resolving their hosts when the file
  is read: during a DNS outage they are dropped, and the stored magnet then
  relies on DHT and peer exchange.
- More than 20,000 entries under the aliases are walked over several scans;
  files beyond that in one huge alias wait until the folder shrinks.
- A file the server cannot read (permissions) fails with `unreadable`.

## Extension point (Phase 3)

Automatic category: when an item has no explicit sub-folder, a category
function (for example the existing title classifier) could pick one. It would
plug in where `Route.Subdir()` is read in `watchfolder.Worker.addLocal` and
`addDrive`.
