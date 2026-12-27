# Downloading a series

To download any show, type its name in the field of the Discover page and pick it from **TV shows found**: poster, year and original title tell namesakes apart. The names come from TMDB.

You can also open **View episodes** on a TV title in Discover or on a search result matched to TMDB. The page requires search, streaming, playback and download permissions.

**Download all** looks up sources. It does not submit a download. Review each episode, switch sources or clear its checkbox, then choose **Confirm downloads**. JackUI uses the usual download destination and queue settings. Missing sources are reported and left out. If a submission fails, retry sends only the failed groups.

## What the preview covers

- TMDB provides regular seasons and dated episodes through the server's current day. Specials, unknown air dates and future episodes are excluded. A failed season request fails the catalog instead of presenting it as complete.
- Searches ask each TV indexer separately, for up to 15 seconds each and 40 seconds in all, and use what arrived. An indexer that is slower or stuck behind a challenge is left out. They use the existing audio preferences. Normal history and incognito rules apply. Metadata lookups can contact indexers, trackers and peers. They can populate the metadata cache without starting a video download or creating a library entry.
- A season pack needs file metadata identifying individual episodes. A cold magnet for an explicitly named single episode can use automatic file selection. Its displayed size is an estimate for the release. Ambiguous ranges and unrecognized layouts may leave episodes without a source.
- Resolution and audio badges come from release metadata. Missing labels are shown as unknown. They are not a verification of the actual tracks.
- A Jackett link is resolved by the server. Confirmation checks its hash again before caching the reviewed torrent and enqueuing by hash. A changed source needs a new preview.
- Existing files of the same torrent, including paused and archived rows, are preserved. A different release of the same episode may have a different hash. An existing automatic or whole-torrent selection protects that torrent from another addition.
- Each torrent is submitted in its own transaction. Leaving the page stops further submissions. Requests already sent may have succeeded. Reopen Downloads to inspect the queue.

## Multi-node rollout

Upgrade the primary API and download worker before serving the new UI on edges. Older workers and APIs may ignore the duplicate protection flag. Series catalog, preview searches and metainfo confirmation run on the primary. Ordinary searches stay local.
