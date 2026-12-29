// Pure helpers for the Drive packs on the Downloads page: one card per
// multi-file torrent sent to one Drive destination, however many files.
import type { PackFilter, PublicationPack } from '../api/publication'
import type { Tab } from '../components/downloads/tabs'

type PackCounts = Pick<PublicationPack, 'total' | 'running' | 'waiting' | 'verified' | 'cancelled' | 'failed' | 'archived' | 'seedPending'>

// packActive counts the files still to upload (running or queued).
export function packActive(p: PackCounts): number {
  return p.running + p.waiting
}

// packTab is the Downloads tab a pack belongs to besides "all": archived when
// every file is; otherwise downloading while a file is still to upload,
// failed when one was refused or cancelled, completed once all are on Drive.
export function packTab(p: PackCounts): Tab {
  if (p.total > 0 && p.archived >= p.total) return 'archived'
  if (packActive(p) > 0) return 'downloading'
  if (p.failed > 0 || p.cancelled > 0) return 'failed'
  return 'completed'
}

// packsForTab filters the packs a Downloads tab shows (the same rules as
// single publications: paused and network list none).
export function packsForTab<T extends PackCounts>(list: readonly T[], tab: Tab): T[] {
  if (tab === 'paused' || tab === 'network') return []
  if (tab === 'all') return list.filter(p => packTab(p) !== 'archived')
  return list.filter(p => packTab(p) === tab)
}

// addPackCounts adds each pack ONCE to the badges of the tabs listing it.
export function addPackCounts(counts: Readonly<Record<Tab, number>>, list: readonly PackCounts[]): Record<Tab, number> {
  const out = { ...counts }
  for (const tab of Object.keys(out) as Tab[]) out[tab] += packsForTab(list, tab).length
  return out
}

// packsNeedPolling is true while a pack still has files to upload.
export function packsNeedPolling(list: readonly PackCounts[]): boolean {
  return list.some(p => packTab(p) !== 'archived' && (packActive(p) > 0 || (p.seedPending ?? 0) > 0))
}

// packFilterFor picks the files a pack's expanded list starts with: the
// ones the tab is about.
export function packFilterFor(tab: Tab): PackFilter {
  if (tab === 'downloading') return 'active'
  if (tab === 'failed') return 'failed'
  if (tab === 'completed') return 'done'
  return 'all'
}

type PackBytes = Pick<PublicationPack, 'totalBytes' | 'verifiedBytes' | 'progressBytes'>

export function packDoneBytes(p: PackBytes): number {
  return Math.max(0, Math.min(p.totalBytes, p.verifiedBytes + (p.progressBytes ?? 0)))
}

// packPercent is how much of the pack's bytes reached Drive (including the
// bytes read so far of the files uploading now), 0-100.
export function packPercent(p: PackBytes): number {
  if (p.totalBytes <= 0) return 0
  return packDoneBytes(p) * 100 / p.totalBytes
}

// kind: a rate limit (minutes), the daily upload quota (resets by itself) or
// a FULL Drive (only freeing space ends it; the node keeps retrying hourly).
export type PackThrottle = { readonly node: string; readonly until: string; readonly kind: 'rate' | 'quota' | 'full' }

const QUOTA_REASONS = new Set([
  'dailyLimitExceeded', 'quotaExceeded', 'uploadLimitExceeded', 'downloadQuotaExceeded', 'QUOTA_EXCEEDED',
])

function throttleKind(reason: string | undefined): PackThrottle['kind'] {
  if (reason === 'storageQuotaExceeded') return 'full'
  return QUOTA_REASONS.has(reason ?? '') ? 'quota' : 'rate'
}

// packThrottle is the Drive throttle pausing the pack's account on one of
// its nodes now (rate limit or daily quota): its uploads wait, nothing failed.
export function packThrottle(
  p: Pick<PublicationPack, 'throttledUntil' | 'throttleReason' | 'throttledNode'>, now = Date.now(),
): PackThrottle | null {
  if (!p.throttledUntil || !p.throttledNode || Date.parse(p.throttledUntil) <= now) return null
  return { node: p.throttledNode, until: p.throttledUntil, kind: throttleKind(p.throttleReason) }
}

// packKey identifies a pack in React lists and state.
export function packKey(p: Pick<PublicationPack, 'infoHash' | 'accountId' | 'logicalId'>): string {
  return `${p.infoHash}\u0000${p.accountId}\u0000${p.logicalId}`
}
