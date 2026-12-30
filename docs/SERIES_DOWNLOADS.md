# Downloading a series

To download any show, type its name in the field of the Discover page and pick it from **TV shows found**: poster, year and original title tell namesakes apart. The names come from TMDB.

You can also open **View episodes** on a TV title in Discover or on a search result matched to TMDB. The page requires search, streaming, playback and download permissions.

Leave **All seasons** selected and choose **Download all** to look up sources for the entire show. When several seasons have released episodes, you can also pick one season and choose **Find sources**. JackUI still searches by show title for multi-season packs, but only episodes from your chosen season appear in the preview.

Review each episode, switch sources or clear its checkbox, then choose **Confirm downloads** to start the downloads. The options below apply to your selection. Missing sources are reported and left out. If a submission fails, retry sends only the failed groups.

## Options

- **Destination**: a homelab folder or a Google Drive destination granted to the account. With a chosen folder or Drive, each torrent goes to `Show (Year)/Season NN`, or `Show (Year)` when its selected episodes span seasons, and keeps its own layout inside. The default destination keeps the usual per-user layout, without a folder for the show.
- **Start**: now, at the top of the queue (episodes stay in order, ahead of the user's other downloads of the same priority) or paused. **Priority** and **keep seeding** apply to the queue too.
- A torrent already in the queue keeps its priority, place and folder: only the missing files are added. When its files go to several folders, the page asks for one before a retry.
- **Google Drive** has no priority or paused start. Torrents are registered one at a time, so the page must stay open until it finishes. An episode found without a file list gets one first; if that fails it is reported and the torrent is never sent whole. A file already on Drive stays in its folder, and the result names it.
- Episodes already in downloads or on Drive, archived ones included, cannot be ticked again. A cancelled or failed Drive upload starts unticked.

## What the preview covers

- TMDB provides regular seasons and dated episodes through the server's current day. Specials, unknown air dates and future episodes are excluded. A failed season request fails the catalog instead of presenting it as complete.
- Searches ask each TV indexer separately, for up to 15 seconds each and 40 seconds in all, and use what arrived. An indexer that is slower or stuck behind a challenge is left out. They use the existing audio preferences. Normal history and incognito rules apply. Metadata lookups can contact indexers, trackers and peers. They can populate the metadata cache without starting a video download or creating a library entry.
- A season pack or a search for one season needs file metadata identifying individual episodes. Only **All seasons** allows automatic file selection for a cold magnet naming a single episode. Its displayed size is an estimate for the release. Ambiguous ranges and unrecognized layouts may leave episodes without a source.
- Resolution and audio badges come from release metadata. Missing labels are shown as unknown. They are not a verification of the actual tracks.
- A Jackett link is resolved by the server. Confirmation checks its hash again before caching the reviewed torrent and enqueuing by hash. A changed source needs a new preview.
- Existing files of the same torrent, including paused and archived rows, are preserved. A different release of the same episode may have a different hash. An existing automatic or whole-torrent selection protects that torrent from another addition.
- Each torrent is submitted in its own transaction. Leaving the page stops further submissions. Requests already sent may have succeeded. Reopen Downloads to inspect the queue.

## Multi-node rollout

Upgrade the primary API and download worker before serving the new UI on edges. Older workers and APIs may ignore the duplicate protection flag, refuse priority and top of the queue for a series, or ignore the Drive sub-folder. Drive uploads run on the picked node, or the one serving the page: an edge may not find the metadata of a source that exists only as a private link on the primary. Series catalog, preview searches and metainfo confirmation run on the primary. Ordinary searches stay local.

## Routes behind the page

All need a login and answer for the caller only. The queue route, `POST /api/downloads/batch`, is in `docs/api/openapi.yaml`.

- `POST /api/downloads/lookup` `{infoHashes}` (1 to 1000) answers `[{infoHash, fileIndex}]`: every file of those torrents in the caller's downloads, archived included.
- `POST /api/publication/files/lookup` `{infoHashes}` (1 to 1000) answers `[{assetId: "torrent:<hash>:<index>", state, accountId, logicalId}]`: every file of those torrents published to Drive, cancelled and archived included.
- `POST /api/publication/direct/batch` takes `subdir`, a relative folder under the destination for the new files. A file already published there keeps its folder. `restage` lists the only files whose cancelled publication is sent again; the others stay cancelled and come back as `skipped` (absent: every cancelled one is sent again). The page sends the cancelled files it showed for that destination, so one it was not told about, because it is hidden, stays cancelled. The job (`GET /api/publication/direct/batch/:id`) lists in `files` those it did not create, as `{index, status: failed | existing | skipped, error?, folder?}`; the list is absent above 1000 files.
