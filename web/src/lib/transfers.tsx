import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, ReactNode } from 'react'
import { transfersList, transferCancel, type TransferSnapshot } from '../api/transfers'
import { usePermissions } from '../auth/permissions'
import { useAuth } from '../auth/AuthContext'
import { isServerEventsConnected, subscribeServerEvent } from './eventStream'

// TransfersProvider polls GET /api/transfers and exposes the live move/copy jobs
// to the global Transfers dock. Polling is self-driving: fast (~1s) while any job
// is present, slow (~5s, or ~30s safety-net while /api/events SSE is connected)
// when idle.

const POLL_ACTIVE_MS = 1000
const POLL_IDLE_MS = 5000
const POLL_IDLE_SSE_MS = 30000

function transfersEqual(a: readonly TransferSnapshot[], b: readonly TransferSnapshot[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    const x = a[i]
    const y = b[i]
    if (
      x.id !== y.id ||
      x.status !== y.status ||
      x.bytesDone !== y.bytesDone ||
      x.bytesTotal !== y.bytesTotal ||
      x.filesDone !== y.filesDone ||
      x.ratePerSec !== y.ratePerSec ||
      x.error !== y.error
    ) {
      return false
    }
  }
  return true
}

type TransfersAPI = {
  readonly transfers: readonly TransferSnapshot[]
  /** Force an immediate refresh — call right after kicking off a move/promote. */
  readonly bump: () => void
  /** Cancel an in-flight move/copy (the dock's stop button). */
  readonly cancel: (id: string) => void
}

const Ctx = createContext<TransfersAPI | null>(null)

type TransfersProviderProps = {
  readonly children: ReactNode
}

export function TransfersProvider({ children }: TransfersProviderProps) {
  const { user } = useAuth()
  const { can } = usePermissions()
  const owner = user && can('files') ? user.id : undefined
  const activeOwner = useRef(owner)
  const [snapshotOwner, setSnapshotOwner] = useState(owner)
  const [transfers, setTransfers] = useState<TransferSnapshot[]>([])
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const stopped = useRef(false)
  // gen identifies the ONE live poll loop. Every (re)start bumps it, and a
  // loop whose generation is stale neither applies its response nor
  // reschedules — otherwise bump() during an in-flight request (when
  // timer.current holds an already-fired timeout) started a second loop that
  // never died, one extra poller per move/promote/cancel.
  const gen = useRef(0)

  const poll = useCallback(async (my: number) => {
    if (stopped.current || my !== gen.current) return
    let next = POLL_IDLE_MS
    try {
      const list = await transfersList()
      if (stopped.current || my !== gen.current) return
      setSnapshotOwner(owner)
      setTransfers((prev) => (transfersEqual(prev, list) ? prev : list))
      // Keep polling fast while anything is still running OR queued.
      const hasActive = list.some((t) => t.status === 'running' || t.status === 'queued')
      next = hasActive ? POLL_ACTIVE_MS : (isServerEventsConnected() ? POLL_IDLE_SSE_MS : POLL_IDLE_MS)
    } catch {
      // transient (e.g. token refresh) — back off to idle and try again
    }
    if (my !== gen.current) return
    // Pause while the tab is hidden: the transfers dock in the background
    // doesn't need to run when nobody is looking. visibilitychange resumes on
    // focus; bump() also forces an immediate poll after any user move/promote.
    // timer=null signals "paused" so the resume doesn't duplicate.
    if (!stopped.current && !document.hidden) {
      timer.current = setTimeout(() => { poll(my).catch(() => {}) }, next)
    } else {
      timer.current = null
    }
  }, [owner])

  // firePoll (re)starts THE poll loop: retires any previous loop (pending
  // timer or in-flight request) and polls now.
  const firePoll = useCallback(() => {
    if (stopped.current || owner === undefined || activeOwner.current !== owner) return
    gen.current += 1
    if (timer.current) { clearTimeout(timer.current); timer.current = null }
    poll(gen.current).catch(() => { /* next interval retries */ })
  }, [poll, owner])

  const bump = firePoll

  // Optimistically drop the job from the dock, tell the backend to abort, then
  // refresh (the job will come back as "canceled" briefly, then prune).
  const cancel = useCallback((id: string) => {
    if (stopped.current || owner === undefined || activeOwner.current !== owner) return
    setTransfers((prev) => prev.filter((t) => t.id !== id))
    transferCancel(id).catch(() => {}).finally(() => bump())
  }, [bump, owner])

  useEffect(() => {
    activeOwner.current = owner
    stopped.current = owner === undefined
    // Never reuse a snapshot across accounts or after an access change.
    setTransfers((prev) => (prev.length === 0 ? prev : []))
    if (owner === undefined) {
      return () => { stopped.current = true }
    }
    firePoll()
    const unsubSSE = subscribeServerEvent('transfers', () => {
      if (!stopped.current && !document.hidden) firePoll()
    })
    // Resumes the poll when the tab comes back (while paused: timer.current null).
    const onVisible = () => {
      if (!document.hidden && !timer.current && !stopped.current) firePoll()
    }
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      stopped.current = true
      gen.current += 1
      unsubSSE()
      if (timer.current) { clearTimeout(timer.current); timer.current = null }
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [owner, firePoll])

  const value = useMemo<TransfersAPI>(
    () => ({ transfers: owner !== undefined && owner === snapshotOwner ? transfers : [], bump, cancel }),
    [owner, snapshotOwner, transfers, bump, cancel],
  )

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

export function useTransfers(): TransfersAPI {
  const ctx = useContext(Ctx)
  if (!ctx) return { transfers: [], bump: () => {}, cancel: () => {} }
  return ctx
}

// useTrackedJobs lets a modal show live progress for the move/copy jobs IT just
// started, without the backend having to return job IDs: call start() right
// before kicking off the operation (it snapshots the existing job IDs + forces an
// immediate poll), then render `jobs` — the transfers of `kind` that appeared
// AFTER the snapshot. reset() clears the baseline (e.g. when the modal closes).
export function useTrackedJobs(kind: string) {
  const { transfers, bump } = useTransfers()
  const baseline = useRef<Set<string> | null>(null)
  const start = useCallback(() => {
    baseline.current = new Set(transfers.map((t) => t.id))
    bump()
  }, [transfers, bump])
  const reset = useCallback(() => { baseline.current = null }, [])
  const base = baseline.current
  const jobs = base ? transfers.filter((t) => t.kind === kind && !base.has(t.id)) : []
  return { start, reset, jobs, bump }
}
