import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useVisiblePolling } from '../../../lib/useVisiblePolling'
import { useAuthOptional } from '../../../auth/AuthContext'
import type { DownloadEntry } from '../../../api/client'
import type { PublicationDestination } from '../../../api/publication'
import { adaptManagerFiles, legacyFileRows, scopeHashes, tabAdmits, type FileRow } from './files'
import { fetchManagerFilesPage, managerFilesUnavailable, MANAGER_FILES_LIMIT, type ManagerFile } from './filesApi'
import { advanceSamples, fileEta, type RateRow, type RateSample } from './rates'
import { normalizeState } from './files'

import type { Content, Scope } from './queue'

// Flat files view data source: GET /api/downloads/manager/files, ONE bounded
// page per request (never refetching the whole depth), explicit Next/Previous
// paging over a cursor stack, search applied server-side BEFORE pagination —
// a successful empty search page simply shows zero rows. The legacy
// flattened queue takes over only when the endpoint is unavailable (error,
// 404, 401-without-claims: no polling loop, no forced login). The cursor
// stack resets ONLY on identity/search change; page turns fetch separately.
const POLL_MS = 5000
/** Stall expiry window: an estimate not re-confirmed by NEW data within two
 * poll intervals expires via a bounded timer — re-renders are never samples. */
const STALL_AFTER_MS = 2 * POLL_MS
/** Retrying an endpoint the backend does not serve (404/405) or rejects
 * (401 without claims — e.g. auth disabled) every 5 s is noise — back off. */
const UNAVAILABLE_RETRY_MS = 60000

type Options = {
  content: Content
  scope: Scope
  destinations: readonly PublicationDestination[]
  search: string
  tab: string
  /** Flat view active (the hook still runs when off — it just never fetches). */
  enabled: boolean
  /** Active tracker-domain filter: file rows outside it are hidden. */
  domain: string
}



type FetchState = {
  items: ManagerFile[]
  total: number
  nextCursor?: string
  source: 'api' | 'legacy' | 'loading'
  unavailable: boolean
}

const EMPTY: FetchState = { items: [], total: 0, source: 'loading', unavailable: false }

/** One bounded page fetch; resolves into the next fetch state. */
async function fetchPage(tab: string, enabled: boolean, search: string, cursor: string | undefined, signal: AbortSignal): Promise<FetchState> {
  if (!enabled || tab === 'archived') return { ...EMPTY, source: 'legacy' }
  try {
    const res = await fetchManagerFilesPage({ limit: MANAGER_FILES_LIMIT, cursor, search: search || undefined }, signal)
    return { items: res.items, total: res.total, nextCursor: res.nextCursor, source: 'api', unavailable: false }
  } catch (err) {
    return { ...EMPTY, source: 'legacy', unavailable: managerFilesUnavailable(err) || true }
  }
}

const firstPage = [undefined] as (string | undefined)[]

/** Rate inputs from whichever source is live: the API page items or the
 * legacy flattened queue — both map to (id, downloaded, state). */
function sampleInputs(source: FetchState['source'], items: readonly ManagerFile[], legacy: readonly FileRow[]): readonly RateRow[] {
  if (source === 'api') return items.map((it: ManagerFile): RateRow => ({ id: it.id, downloaded: it.downloaded, state: normalizeState(it.status) }))
  return legacy.map((r: FileRow): RateRow => ({ id: r.id, downloaded: r.downloaded, state: r.state }))
}

export function useManagerFiles({ content, scope, destinations, search, tab, enabled, domain }: Options) {
  const auth = useAuthOptional()
  const userKey = auth?.user?.id ?? null
  const authOff = auth !== null && auth.enabled === false
  const [state, setState] = useState<FetchState>(EMPTY)
  const [tick, setTick] = useState(0) // forces a re-poll after actions
  const [cursorStack, setCursorStack] = useState<(string | undefined)[]>(firstPage)
  const [page, setPage] = useState(0)
  const abort = useRef<AbortController | null>(null)
  const navLock = useRef(false) // synchronous double-click guard
  const [navPending, setNavPending] = useState(false)

  /** Cancels the in-flight request, if any (explicit call sites ONLY:
   * reset/navigation/unmount — the poll NEVER cancels a slow request). */
  const cancel = useCallback(() => {
    abort.current?.abort()
    abort.current = null
  }, [])

  /** One page request. Skips when another request is still in flight so the
   * poll cannot cancel it; the controller is released in finally ONLY if it
   * is still the current one. */
  const load = useCallback(async (cursor: string | undefined): Promise<void> => {
    if (navLock.current) return
    if (authOff) { setState({ ...EMPTY, source: 'legacy' }) // auth disabled: no claims-only query, legacy view
      return }
    if (abort.current) return // slow request in flight — let it finish
    const ctrl = new AbortController()
    abort.current = ctrl
    try {
      const next = await fetchPage(tab, enabled, search, cursor, ctrl.signal)
      if (!ctrl.signal.aborted) setState(next)
    } finally {
      if (abort.current === ctrl) abort.current = null
    }
  }, [tab, enabled, search, authOff])

  // THE reset path: mount and search/identity/tick changes cancel explicitly
  // (including a navigation in flight — release its lock FIRST so the reset's
  // own load is not swallowed), reset to page 0, clear stale rows/rates
  // SYNCHRONOUSLY and fetch ONCE.
  useEffect(() => {
    cancel()
    navLock.current = false
    setNavPending(false)
    setCursorStack(firstPage)
    setPage(0)
    setState({ ...EMPTY, source: 'legacy' })
    setRates(new Map<string, number>())
    samples.current = new Map<string, RateSample>()
    void load(undefined)
  }, [load, tick, userKey, cancel])
  // Unmount: drop the in-flight fetch and the stall timer.
  useEffect(() => () => {
    cancel()
    if (stallTimer.current) clearTimeout(stallTimer.current)
  }, [cancel])

  const pageRef = useRef(0)
  pageRef.current = page
  const stackRef = useRef(cursorStack)
  stackRef.current = cursorStack
  const interval = state.unavailable ? UNAVAILABLE_RETRY_MS : POLL_MS
  useVisiblePolling(() => load(stackRef.current[pageRef.current]), interval, enabled && !authOff && tab !== 'archived')

  /** Page turn: fetch FIRST, commit page/cursor only on a real API page, so a
   * transient failure keeps the current page fully consistent. */
  const navigate = useCallback(async (delta: 1 | -1): Promise<void> => {
    if (navLock.current) return // double-click: one navigation at a time
    const target = pageRef.current + delta
    const cursor = delta === 1 ? state.nextCursor : stackRef.current[target]
    if (delta === -1 && target < 0) return
    if (delta === 1 && !cursor) return
    navLock.current = true
    setNavPending(true)
    cancel()
    const ctrl = new AbortController()
    abort.current = ctrl
    try {
      const snapshot = await fetchPage(tab, enabled, search, cursor, ctrl.signal)
      if (ctrl.signal.aborted) return
      if (snapshot.source !== 'api') return // transient failure: keep current page
      setState(snapshot)
      setRates(new Map<string, number>())
      samples.current = new Map<string, RateSample>()
      setPage(target)
      if (delta === 1) setCursorStack((stack: (string | undefined)[]) => { const copy = [...stack]; copy[target] = cursor ?? undefined; return copy })
    } finally {
      if (abort.current === ctrl) abort.current = null // slot released only by its own controller
      if (!ctrl.signal.aborted) { navLock.current = false; setNavPending(false) }
    }
  }, [state.nextCursor, tab, enabled, search, cancel])
  const next = useCallback(() => navigate(1), [navigate])
  const prev = useCallback(() => navigate(-1), [navigate])
  const pageRange = useMemo(() => {
    if (state.source !== 'api') return undefined
    const from = page * MANAGER_FILES_LIMIT + 1
    return { from, to: from + state.items.length - 1, total: state.total }
  }, [state, page])

  // Fallback keeps the legacy tab semantics (paused seeds, archived…).
  const legacy = useMemo(
    () => tab === 'archived' || state.source !== 'api' ? legacyFileRows(content, scope, destinations, tab) : [],
    [content, scope, destinations, tab, state.source],
  )
  // Legacy fingerprint over EXACTLY what sampling consumes (row identity,
  // bytes, state). Rebuilt props (`destinations ?? []`, fixture objects)
  // re-create the rows ARRAY every render; this STRING only changes on a
  // real data update, so it — never the array identity — gates re-sampling.
  const legacySig = useMemo(
    () => legacy.map((r: FileRow) => `${r.id}:${r.downloaded ?? -1}:${r.state}`).join('|'),
    [legacy],
  )
  const apiRows = useMemo(
    () => state.source === 'api'
      ? adaptManagerFiles(state.items, scope.items as readonly DownloadEntry[], scope.torrents, scope.drive, destinations)
      : [],
    [state, scope, destinations],
  )
  // Tracker-domain filter: only hashes the filtered scope still represents.
  const allowed = useMemo(() => (domain ? scopeHashes(scope) : undefined), [domain, scope])
  // The API path ALSO cuts by the classic tab (the endpoint returns every
  // status; archived never reaches here). Pagination metadata stays the
  // backend's: next/prev and the cursor stack keep working, a page may just
  // show fewer rows than its limit when the tab filters some out. Legacy
  // rows already arrive tab-scoped (queue flattens content.activeTab).
  const raw: FileRow[] = (state.source === 'api' ? apiRows : legacy)
    .filter((r: FileRow) => (!allowed || allowed.has(r.hash.toLowerCase()))
      && (state.source !== 'api' || tabAdmits(r, tab)))

  // Individual rate estimation: sampled ONLY on actual data updates (a new
  // API response or a changed legacy queue — never on unrelated re-renders;
  // filters, focus and scope changes keep the rates). Suppressed on resets,
  // missing samples and non-downloading states.
  const samples = useRef(new Map<string, RateSample>())
  const [rates, setRates] = useState<Map<string, number>>(new Map<string, number>())
  // Owner key gate ON RENDER: switching identity swaps the state BEFORE the
  // stale rows can paint (the effect alone would run after the stale render).
  const owner = userKey ?? (authOff ? 'anon' : 'unknown')
  const ownerRef = useRef(owner)
  if (ownerRef.current !== owner) {
    ownerRef.current = owner
    setCursorStack(firstPage)
    setPage(0)
    setState({ ...EMPTY, source: 'legacy' })
    setRates(new Map<string, number>())
    samples.current = new Map<string, RateSample>()
  }

  // Sample ONLY when a new response arrives or the legacy queue actually
  // updates (memo identity — never on unrelated re-renders). Auth disabled
  // and the unavailable endpoint sample the LEGACY rows the same way:
  // positive per-file byte deltas only, never the torrent's aggregate rate.
  // A source flip (api ↔ legacy) clears and re-baselines; paused/verify/
  // moving rows and counter resets drop out via advanceSamples.
  const sourceRef = useRef<FetchState['source'] | null>(null)
  const sampledApi = useRef<readonly ManagerFile[] | null>(null) // last API page actually sampled
  const legacyRef = useRef<readonly FileRow[]>([])
  legacyRef.current = legacy // fresh rows for the effect without identity deps
  const [stallTick, setStallTick] = useState(0) // timer-forced resample (bounded expiry)
  const forcedRef = useRef(-1) // last stallTick consumed by the effect
  const stallTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useEffect(() => {
    if (state.source === 'loading') return // no data yet
    const forced = forcedRef.current !== stallTick // the timer's run is NOT a render sample
    if (forced) forcedRef.current = stallTick
    if (sourceRef.current !== state.source) { // api ↔ legacy flip: reset + fresh baseline
      sourceRef.current = state.source
      sampledApi.current = null
      samples.current = new Map<string, RateSample>()
      setRates(new Map<string, number>())
    }
    // Data gates, NOT rebuilt identities: API samples only on a NEW polling
    // page (state.items array identity); legacy only when the fingerprint
    // changed (a row's bytes or state actually moved) — a re-render reusing
    // the same data never re-samples. Timer-forced runs bypass the gates:
    // they re-evaluate the SAME data so a stalled file loses its estimate.
    if (!forced && state.source === 'api') {
      if (sampledApi.current === state.items) return
      sampledApi.current = state.items
    }
    const inputs = sampleInputs(state.source, state.items, legacyRef.current)
    const { samples: next, rates: out } = advanceSamples(samples.current, inputs, Date.now())
    samples.current = next
    setRates((prev: Map<string, number>) => (prev.size === out.size && [...out].every(([k, v]) => prev.get(k) === v)) ? prev : out)
    // Bounded stall expiry: keep exactly ONE pending timer while any rate is
    // live; it fires only if no new data re-sampled in the window.
    if (stallTimer.current) clearTimeout(stallTimer.current)
    stallTimer.current = out.size > 0 ? setTimeout(() => setStallTick((t: number) => t + 1), STALL_AFTER_MS) : null
  }, [state, legacySig, stallTick])
  const rows = useMemo(() => decorateRows(raw, rates, scope), [raw, rates, scope])

  return {
    rows, source: state.source, rates, page, pageRange, navPending,
    nextCursor: state.nextCursor, next, prev,
    reload: () => setTick((t: number) => t + 1),
  }
}

/** Merges each raw row with its estimated rate, ETA and predicted finish.
 * NO aggregate fallback: an individual file row shows its own estimated rate
 * only. Drive rateBps is UPLOAD traffic, never download; per-file rows never
 * repeat the torrent's upload/ratio (details panel owns those). */
function decorateRows(raw: readonly FileRow[], rates: ReadonlyMap<string, number>, scope: Scope) {
  const now = Date.now()
  return raw.map((r: FileRow) => {
    const estimated = rates.get(r.id)
    // Drive rows estimate their OWN ETA from the intent's rateBps while
    // publishing/uploading (real bytes/size, positive rate) — never a pack
    // aggregate; verifying/done states get none. Non-drive rows keep the
    // sampled per-file rate.
    // S3358: the drive branch flattened into a single-level conditional.
    let ownRate: number | undefined
    if (r.kind === 'drive') ownRate = r.rate !== undefined && r.rate > 0 ? r.rate : undefined
    const { eta, predictedAt } = fileEta({ size: r.size, downloaded: r.downloaded, state: r.state }, ownRate ?? estimated, now) ?? {}
    const driveUpload = r.kind === 'drive' ? r.rate : undefined // Drive rateBps = UPLOAD
    return {
      ...r, rate: estimated, eta, predictedAt,
      down: r.kind === 'drive' ? undefined : estimated,
      up: driveUpload, ratio: undefined,
      risk: fileRisk(r, scope),
    }
  })
}

function fileRisk(row: FileRow, scope: Scope) {
  if (row.files.length) return row.files.some(scope.risk)
  if (row.kind === 'stream' && scope.streamRisk) return scope.streamRisk(row.hash)
  return row.risk ?? scope.atRisk(row.hash)
}
