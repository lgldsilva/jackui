import type { DownloadEntry, TorrentInfo } from '../api/client'
import { viewGroupFiles, type GroupView } from './groupFileView'

// CompletedGroup bundles all files of one torrent (same infoHash). The name is
// kept generic ("Group") since groupByHash now feeds every lifecycle section
// (downloading/queued/paused), not just completed.
export type CompletedGroup = {
  key: string
  name: string
  files: DownloadEntry[]
  seeding: boolean
}

// Sorts files from the SAME torrent in natural (numeric) order by path, so
// episodes read S01E01, S01E02, … S01E10 instead of raw alphabetical order
// or arrival order. The order BETWEEN groups follows the global sort (arrival order of
// the list already sorted by the backend).
function naturalFileCompare(a: DownloadEntry, b: DownloadEntry): number {
  return (a.filePath || a.name).localeCompare(b.filePath || b.name, undefined, { numeric: true, sensitivity: 'base' })
}

// countTorrents counts DISTINCT torrents in a set of download rows. A multi-file
// torrent is N rows (one per file) but ONE torrent — the badges/counters must
// count torrents, not files, so a 778-file pack reads as 1 (matching the grouped
// card view). Hashless rows (pre-metadata) count individually, mirroring the
// backend grpKey id-fallback.
export function countTorrents(rows: readonly { infoHash: string; id: number | string }[]): number {
  const seen = new Set<string>()
  for (const d of rows) seen.add(d.infoHash || `id:${d.id}`)
  return seen.size
}

// groupByHash groups downloads by infoHash, preserving first-seen order, with no
// status filter — so it works for ANY lifecycle section (Downloading/Queue/Paused/
// Completed). A single-file torrent and a whole-torrent (-2) item each land in a
// group of one (rendered as a plain card, no wrapper). `seeding` is true when the
// torrent is still live in the streamer. Pure + exported for unit tests.
export function groupByHash(items: readonly DownloadEntry[], torrents: readonly TorrentInfo[]): CompletedGroup[] {
  const byKey = new Map<string, CompletedGroup>()
  const order: string[] = []
  for (const d of items) {
    const key = d.infoHash || `id:${d.id}`
    let g = byKey.get(key)
    if (!g) {
      g = { key, name: d.name || d.filePath, files: [], seeding: !!d.infoHash && torrents.some(t => t.infoHash === d.infoHash) }
      byKey.set(key, g)
      order.push(key)
    }
    g.files.push(d)
  }
  // Episodes in order within each multi-file torrent.
  for (const g of byKey.values()) {
    if (g.files.length > 1) g.files.sort(naturalFileCompare)
  }
  return order.map(k => byKey.get(k) as CompletedGroup)
}

// groupCompleted is the completed-only view kept for completedViewCounts: same
// grouping, the caller pre-filters to status==='completed'.
export function groupCompleted(items: readonly DownloadEntry[], torrents: readonly TorrentInfo[]): CompletedGroup[] {
  return groupByHash(items, torrents)
}

// groupProgress aggregates a multi-file group's progress: sum(bytes_downloaded) /
// sum(file_size), clamped to [0,1]. A group with no known sizes reports 0.
export function groupProgress(g: CompletedGroup): { downloaded: number; total: number; pct: number } {
  let downloaded = 0
  let total = 0
  for (const f of g.files) {
    downloaded += f.bytesDownloaded || 0
    total += f.fileSize || 0
  }
  const pct = total > 0 ? Math.max(0, Math.min(1, downloaded / total)) * 100 : 0
  return { downloaded, total, pct }
}

// completedViewCounts derives the chip counts for the completed view: "seeding"
// = live torrents not yet on a completed row + completed groups still seeding;
// "onDisk" = completed groups whose torrent is no longer live. Pure + exported so
// the filter-chip behaviour is unit-testable without rendering the page.
export function completedViewCounts(
  downloads: readonly DownloadEntry[],
  torrents: readonly TorrentInfo[],
): { seeding: number; onDisk: number } {
  const completed = downloads.filter(d => d.status === 'completed')
  const groups = groupCompleted(completed, torrents)
  const streamingOnly = torrents.filter(t => !completed.some(d => d.infoHash === t.infoHash))
  return {
    seeding: streamingOnly.length + groups.filter(g => g.seeding).length,
    onDisk: groups.filter(g => !g.seeding).length,
  }
}

/** The groups of a tab, by section. A torrent with files in several states is one
 * group in each of theirs. */
export type DownloadSections = {
  readonly moving: DownloadEntry[]
  readonly downloading: CompletedGroup[]
  readonly queued: CompletedGroup[]
  readonly seeding: CompletedGroup[]
  readonly onDisk: CompletedGroup[]
  readonly other: CompletedGroup[]
}

export function downloadSections(downloads: readonly DownloadEntry[], torrents: readonly TorrentInfo[]): DownloadSections {
  const of = (...statuses: DownloadEntry['status'][]) => groupByHash(downloads.filter(d => statuses.includes(d.status)), torrents)
  const completed = of('completed')
  return {
    moving: downloads.filter(d => d.status === 'moving'),
    downloading: of('downloading'),
    queued: of('queued'),
    seeding: completed.filter(g => g.seeding),
    onDisk: completed.filter(g => !g.seeding),
    other: of('paused', 'failed'),
  }
}

/** The sections the completed-view filter leaves on the page. filter is the effective
 * one: 'all' when the tab has nothing completed. */
export function filterSections(all: DownloadSections, filter: 'all' | 'seeding' | 'ondisk'): DownloadSections {
  if (filter === 'all') return all
  const none = { moving: [], downloading: [], queued: [], seeding: [], onDisk: [], other: [] }
  return filter === 'seeding' ? { ...none, seeding: all.seeding } : { ...none, onDisk: all.onDisk }
}

/** The state of the cards of torrents with several files. */
export type GroupViews = {
  readonly isOpen: (key: string) => boolean
  readonly toggle: (key: string) => void
  /** id: see groupViewId. */
  readonly view: (id: string) => GroupView
  readonly setView: (id: string, view: GroupView) => void
}

/** One torrent has a card per section, each with its own filter. */
export const groupViewId = (section: string, g: CompletedGroup) => `${section}:${g.key}`

/** The files a group's card shows, and so the ones that can be picked: a file alone
 * always, several only while the card is open, and as its own filter leaves them. */
export function shownFiles(section: string, g: CompletedGroup, views: GroupViews): DownloadEntry[] {
  if (g.files.length === 1) return g.files
  if (!views.isOpen(g.key)) return []
  const { status, sortKey, sortDir } = views.view(groupViewId(section, g))
  return viewGroupFiles(g.files, status, sortKey, sortDir)
}

/** Every row with a card of its own on the page. */
export function shownDownloads({ moving, ...groups }: DownloadSections, views: GroupViews): DownloadEntry[] {
  return [...moving, ...Object.entries(groups).flatMap(([section, list]) => list.flatMap(g => shownFiles(section, g, views)))]
}
