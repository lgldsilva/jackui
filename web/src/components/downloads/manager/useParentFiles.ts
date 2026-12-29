import { useEffect, useMemo, useRef, useState } from 'react'
import { useVisiblePolling } from '../../../lib/useVisiblePolling'
import { downloadDetails, WHOLE_TORRENT_FILE_INDEX } from '../../../api/downloads'
import { streamInfo } from '../../../api/client'
import { flattenQueue, liveSwarmVisible, type FileRow } from './files'
import { advanceSamples, fileEta, type RateRow, type RateSample } from './rates'

import type { Row } from './queue'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'

// Compact per-PARENT file list for the Details 'files' tab: ONE row per file
// of the selected parent only — flattenQueue([row], tab), never the global
// queue. Partial selections stay file-scoped (no same-hash siblings, even
// with fetched metadata); whole (-2) locals and streams expand through
// parent-scoped metadata. Speed/ETA come from rates.ts per-byte deltas and
// expire after 10 s stable (same stall fix as useManagerFiles v0.127.0).

const POLL_MS = 5000
const STALL_AFTER_MS = 10_000

/** One parent-scoped metadata request, ALREADY identity-validated: adopted
 * only when it carries files AND belongs to the parent's hash. */
async function fetchParentFiles(needDetails: boolean, wholeId: number | undefined, hash: string): Promise<TorrentInfo | undefined> {
  if (needDetails && wholeId !== undefined) {
    const d = await downloadDetails(wholeId)
    if (d.torrent?.files?.length && d.download.infoHash.toLowerCase() === hash.toLowerCase()) return d.torrent
    return undefined
  }
  const t = await streamInfo(hash)
  if (t.files?.length && (!t.infoHash || t.infoHash.toLowerCase() === hash.toLowerCase())) return t
  return undefined
}

/** Metadata for one parent: fetched/refreshed by visible polling,
 * identity-checked, and DISCARDED on parent switch (owner gate + request
 * token supersede in-flight answers). Anonymous sessions whose metadata
 * never arrives keep the entry's real per-line bytesDownloaded. */
function useParentMeta(row: Row, whole: DownloadEntry | undefined, needDetails: boolean, needStreamInfo: boolean): TorrentInfo | undefined {
  const [meta, setMeta] = useState<TorrentInfo>()
  const metaFor = useRef<string | null>(null)
  if (metaFor.current !== row.id) { // parent switch: clear BEFORE the stale rows paint
    metaFor.current = row.id
    setMeta(undefined)
  }
  const fetching = useRef(false)
  const [tick, setTick] = useState(0)
  useEffect(() => {
    if (!needDetails && !needStreamInfo) return
    let cancelled = false
    fetching.current = true
    void (async () => {
      try {
        const found = await fetchParentFiles(needDetails, whole?.id, row.hash)
        if (!cancelled) setMeta(found) // superseded answers never land
      } catch { /* metadata unavailable: the parent keeps its own fields */ }
      finally { if (!cancelled) fetching.current = false }
    })()
    return () => { cancelled = true; fetching.current = false }
  }, [row.id, row.hash, needDetails, needStreamInfo, whole?.id, tick])
  useVisiblePolling(() => {
    if (!fetching.current) setTick(t => t + 1)
  }, POLL_MS, needDetails || needStreamInfo)
  return meta
}

/** Per-file rate sampling over the parent's rows: positive `downloaded`
 * deltas only, gated by a (id, downloaded, state) fingerprint so a rebuilt
 * row object never re-samples; ONE bounded timer re-evaluates the SAME data
 * after 10 s so a stable file loses its estimate. */
function useFileRates(rows: readonly FileRow[]): ReadonlyMap<string, number> {
  const sig = useMemo(() => rows.map(r => `${r.id}:${r.downloaded ?? -1}:${r.state}`).join('|'), [rows])
  const samples = useRef(new Map<string, RateSample>())
  const [rates, setRates] = useState(new Map<string, number>())
  const sigRef = useRef<string | null>(null)
  const forcedRef = useRef(-1)
  const [stallTick, setStallTick] = useState(0)
  const stallTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useEffect(() => {
    const forced = forcedRef.current !== stallTick // the timer's run is NOT a render sample
    if (forced) forcedRef.current = stallTick
    if (!forced && sigRef.current === sig) return
    sigRef.current = sig
    const inputs: RateRow[] = rows.map(r => ({ id: r.id, downloaded: r.downloaded, state: r.state }))
    const { samples: next, rates: out } = advanceSamples(samples.current, inputs, Date.now())
    samples.current = next
    setRates((prev: Map<string, number>) => (prev.size === out.size && [...out].every(([k, v]) => prev.get(k) === v)) ? prev : out)
    if (stallTimer.current) clearTimeout(stallTimer.current)
    stallTimer.current = out.size > 0 ? setTimeout(() => setStallTick((t: number) => t + 1), STALL_AFTER_MS) : null
  }, [sig, rows, stallTick])
  useEffect(() => () => {
    if (stallTimer.current) clearTimeout(stallTimer.current)
  }, [])
  return rates
}

export function useParentFiles(row: Row, tab: string): {
  rows: (FileRow & { down?: number; eta?: number; predictedAt?: number })[]
  rates: ReadonlyMap<string, number>
  /** File PATHS of the known files (whole -2 / stream parents only; empty
   * otherwise — a partial selection never reports siblings). */
  paths: readonly string[]
} {
  const whole = row.files.find(f => f.fileIndex === undefined || f.fileIndex === WHOLE_TORRENT_FILE_INDEX)
  const needDetails = !row.live?.files?.length && !!whole
  const needStreamInfo = !row.live?.files?.length && !row.files.length && !row.pack && !row.pub && liveSwarmVisible(row)
  const meta = useParentMeta(row, whole, needDetails, needStreamInfo)
  // Swap in ONLY the fetched file list — the live swarm keeps its own
  // scalars; a parent that already carries files is untouched.
  const live = useMemo<TorrentInfo | undefined>(() => meta && !row.live?.files?.length
    ? ({ ...(row.live ?? { infoHash: row.hash, name: row.name }), files: meta.files } as TorrentInfo)
    : row.live, [meta, row.live, row.hash, row.name])
  const raw = useMemo(() => flattenQueue([{ ...row, live }], tab), [row, tab, live])
  const rates = useFileRates(raw)
  // Decorate NON-drive rows with the estimate (down/eta/predictedAt) so sort
  // and the mobile summary see it without recomputing; Drive rows (rateBps =
  // upload) are untouched, exactly like the flat view's decorateRows.
  const rows = useMemo(() => {
    const now = Date.now()
    return raw.map((r: FileRow) => {
      if (r.kind === 'drive') return r
      const rate = rates.get(r.id)
      const { eta, predictedAt } = fileEta({ size: r.size, downloaded: r.downloaded, state: r.state }, rate, now) ?? {}
      return { ...r, down: rate, eta, predictedAt }
    })
  }, [raw, rates])
  const paths = useMemo(() => (whole || !row.files.length) && live?.files?.length
    ? live.files.map((f: { path: string }) => f.path).filter((p: string | undefined): p is string => !!p)
    : [], [whole, row.files.length, live])
  return { rows, rates, paths }
}

/** Known-files notification for the panel: fires ONCE per real change with
 * the parent and its file paths (row names as fallback), ONLY for the parents
 * the caller gates (whole -2 / stream — a partial selection never reports
 * same-hash siblings and Drive is not a local file list). Works in read-only
 * sessions too: known files feed the scope's file search. */
export function useKnownFiles(
  { row, rows, paths, enabled }: { row: Row; rows: readonly FileRow[]; paths: readonly string[]; enabled: boolean },
  onKnownFiles?: (parent: Row, names: string[]) => void,
) {
  const sig = useRef('')
  useEffect(() => {
    if (!enabled || !onKnownFiles) return
    const names = paths.length ? [...paths] : rows.map((x: FileRow) => x.name)
    if (!names.length) return
    const next = row.id + '|' + names.join('\n')
    if (sig.current === next) return // same parent, same files: no repeat
    sig.current = next
    onKnownFiles(row, names)
  }, [row.id, row, rows, paths, enabled, onKnownFiles])
}
