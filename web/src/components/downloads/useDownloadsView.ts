import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { DownloadEntry, TorrentInfo } from '../../api/client'
import { applyDownloadSort } from '../../lib/downloadSort'
import { countTorrents, completedViewCounts } from '../../lib/downloadGroups'
import { withoutDriveGhosts, withoutDriveSeeds } from '../../lib/drivePublications'
import { splitArchived } from '../../lib/archive'
import type { CompletedFilterKey } from './CompletedFilterChips'
import type { Tab, TabDownloads, TabTorrents } from './tabs'

// useDownloadsView — derives every read-only view model the page renders from the
// raw download rows + live torrents: per-status groups (memoized), summary
// totals, tab badge counts, per-tab lists and the completed-view filter counts.
// Pure computation — no mutations live here.
export function useDownloadsView(params: {
  readonly items: DownloadEntry[]
  readonly torrents: TorrentInfo[]
  readonly sortCol: string
  readonly sortDir: string
  readonly maxActive: number
  readonly activeTab: Tab
  readonly completedFilter: CompletedFilterKey
  // The admin's id in the all-users view: other users' Drive seed rows stay
  // listed there. Undefined hides every Drive seed row.
  readonly allUsersViewerId?: number
  // Torrents the caller sends to Drive: a live torrent of one with no data
  // here is not listed (its Google Drive card stands for it).
  readonly driveHashes?: ReadonlySet<string>
}) {
  const { items: allItems, torrents: rawTorrents, driveHashes, sortCol, sortDir, maxActive, activeTab, completedFilter, allUsersViewerId } = params
  // The caller's rows that only seed a Drive publication are shown by its Google Drive card.
  // Archived rows are listed only under the "Archived" tab: every count, list
  // and total below works on the live rows.
  const { live: items, archived } = useMemo(
    () => splitArchived(withoutDriveSeeds(allItems, allUsersViewerId)),
    [allItems, allUsersViewerId],
  )
  const { t } = useTranslation()
  const torrents = useMemo(
    () => (driveHashes ? withoutDriveGhosts(rawTorrents, driveHashes) : rawTorrents),
    [rawTorrents, driveHashes],
  )

  // Hides the STREAMING card when ANY download row exists for the same
  // hash — including `completed`. We used to filter only `downloading|queued`, and
  // once the download finished the streaming card reappeared next to the
  // download card (both saying 4GB/4GB) — an obvious duplicate. Now the download
  // row is the canonical source and the streaming card only shows for torrents that were NOT
  // enqueued as a background download (pure stream).
  // Every row counts here, Drive seed rows included: their live torrent must not
  // come back as a streaming card.
  const bgHashes = new Set(allItems.map(d => d.infoHash))
  const displayTorrents = torrents.filter(t => !bgHashes.has(t.infoHash))

  // Torrent status helpers
  const torrentStatus = (t: TorrentInfo) =>
    t.status || ((t.progress || 0) >= 1 ? 'complete' : 'downloading')

  const streamingActiveTorrents = displayTorrents.filter(t => torrentStatus(t) === 'downloading')
  const streamingPausedTorrents = displayTorrents.filter(t => torrentStatus(t) === 'paused')
  const seedingTorrents = displayTorrents.filter(t => {
    const s = torrentStatus(t)
    return s === 'seeding' || s === 'complete'
  })

  // Sorting by LIVE metric (speed ↓/↑, seeds) is client-side: those
  // values aren't persisted, so the backend doesn't sort by them (ORDER BY). The
  // other keys (date/name/...) stay server-side; here the order is preserved.
  // Sections/groups derive from sortedItems to inherit the chosen order.
  const sortedItems = useMemo(
    () => applyDownloadSort(items, sortCol, sortDir),
    [items, sortCol, sortDir],
  )
  const sortedArchived = useMemo(
    () => applyDownloadSort(archived, sortCol, sortDir),
    [archived, sortCol, sortDir],
  )

  // Per-status download groups (memoized — poll every 2s would otherwise rebuild)
  const downloadsByStatus = useMemo(() => ({
    downloading: sortedItems.filter(d => d.status === 'downloading' || d.status === 'queued'),
    paused:      sortedItems.filter(d => d.status === 'paused'),
    completed:   sortedItems.filter(d => d.status === 'completed'),
    failed:      sortedItems.filter(d => d.status === 'failed'),
  }), [sortedItems])
  const completedDownloads = downloadsByStatus.completed

  const queuedDownloads = items.filter(d => d.status === 'queued')

  // Stalled: downloading but no progress (downRate === 0 or null)
  const stalledCount = items.filter(
    d => d.status === 'downloading' && (d.downRate ?? 0) === 0 && d.bytesDownloaded < d.fileSize
  ).length

  // Summary stats: Calculated solely from the active torrents list (`torrents`).
  // Since `items` contains individual file rows of the same torrent (which all
  // share the torrent's aggregate down/up rate and peers), summing from `items` or
  // mixing both would cause double-counting. Using `torrents` ensures each active
  // torrent is counted exactly once.
  const totalDown = torrents.reduce((sum, t) => sum + (t.downRate || 0), 0)
  const totalUp = torrents.reduce((sum, t) => sum + (t.upRate || 0), 0)
  const totalPeers = torrents.reduce((sum, t) => sum + (t.activePeers ?? t.peers ?? 0), 0)
  // Counts are by TORRENT, not by file row (a 778-file pack is 1 torrent) — see
  // countTorrents. Keeps the badges/indicators aligned with the grouped cards.
  const activeCount = streamingActiveTorrents.length + countTorrents(downloadsByStatus.downloading)
  const seedingCount = seedingTorrents.length
  // Background downloads actually running vs waiting (downloadsByStatus.downloading
  // groups both for tab counts, so split them here for the "X/N active" indicator).
  const downloadingNowCount = countTorrents(items.filter(d => d.status === 'downloading'))
  const queuedCount = countTorrents(items.filter(d => d.status === 'queued'))
  let queueSubtitle: string | undefined
  if (queuedCount > 0) queueSubtitle = t('downloads.page.queuedCount', { count: queuedCount })
  else if (seedingCount > 0) queueSubtitle = t('downloads.page.seedingCount', { count: seedingCount })
  const activeValue = maxActive > 0
    ? t('downloads.page.activeOfMax', { current: downloadingNowCount, max: maxActive })
    : t('downloads.page.activeCount', { count: activeCount })

  // Tab badge counts
  const tabCounts: Record<Tab, number> = {
    all:         displayTorrents.length + countTorrents(items),
    downloading: streamingActiveTorrents.length + countTorrents(downloadsByStatus.downloading),
    paused:      streamingPausedTorrents.length + countTorrents(downloadsByStatus.paused),
    completed:   seedingTorrents.length + countTorrents(completedDownloads),
    failed:      countTorrents(downloadsByStatus.failed),
    archived:    countTorrents(archived),
    network:     0,
  }

  // Items for the currently-selected status tab.
  // 'downloading' shows only active lifecycle rows (downloading + queued);
  // paused/failed have their own tabs so a pause actually moves the card out of
  // the "Baixando" view.
  const tabDownloads: TabDownloads = {
    all:         sortedItems,
    downloading: downloadsByStatus.downloading,
    paused:      downloadsByStatus.paused,
    completed:   completedDownloads,
    failed:      downloadsByStatus.failed,
    archived:    sortedArchived,
    network:     [],
  }
  const tabTorrents: TabTorrents = {
    all:         displayTorrents,
    downloading: streamingActiveTorrents,
    paused:      streamingPausedTorrents,
    completed:   seedingTorrents,
    failed:      [],
    archived:    [],
    network:     [],
  }

  // Counts for the completed-view filter chips, computed at page level (so the
  // chips can sit at the TOP, above the active cards). Seeding = live torrents
  // not yet on disk + completed groups still seeding; on-disk = completed groups
  // whose torrent is no longer live.
  // The archived tab has no seeding/on-disk split: nothing seeds there.
  const { seeding: seedingCountForTab, onDisk: onDiskCountForTab } =
    completedViewCounts(activeTab === 'archived' ? [] : tabDownloads[activeTab], tabTorrents[activeTab])
  const hasCompletedForTab = seedingCountForTab > 0 || onDiskCountForTab > 0
  const effectiveCompletedFilter: CompletedFilterKey = hasCompletedForTab ? completedFilter : 'all'

  return {
    downloadsByStatus,
    completedDownloads,
    queuedDownloads,
    stalledCount,
    totalDown,
    totalUp,
    totalPeers,
    queueSubtitle,
    activeValue,
    tabCounts,
    tabDownloads,
    tabTorrents,
    seedingCountForTab,
    onDiskCountForTab,
    hasCompletedForTab,
    effectiveCompletedFilter,
  }
}
