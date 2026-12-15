import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useAuth } from './AuthContext'
import { myPermissions, type PermissionView } from '../api/permissions'
import { api } from '../api/http'

interface PermissionsState {
  readonly loading: boolean
  // The account's permissions could not be loaded: everything is closed until
  // a retry succeeds.
  readonly failed: boolean
  readonly retry: () => void
  readonly view: PermissionView | null
  readonly can: (key: string) => boolean
  readonly refresh: () => void
}

// Outside a provider (isolated component tests) nothing is hidden: the UI only
// mirrors the server, which enforces the policy on every request anyway.
const Ctx = createContext<PermissionsState>({
  loading: false, failed: false, view: null, can: () => true, refresh: () => {}, retry: () => {},
})

// PermissionsProvider loads ONE snapshot of the caller's effective permissions
// for the whole tree. A failed load fails closed (nothing allowed) until a
// refresh succeeds; with authentication disabled everything is allowed.
export function PermissionsProvider({ children }: { readonly children: ReactNode }) {
  const { user, enabled } = useAuth()
  const [view, setView] = useState<PermissionView | null>(null)
  const [loading, setLoading] = useState(true)
  const [failed, setFailed] = useState(false)
  const [epoch, setEpoch] = useState(0)
  const loadedFor = useRef<number | undefined>(undefined)
  const lastRefresh = useRef(0)
  const uid = user?.id

  useEffect(() => {
    if (!enabled || uid === undefined) {
      loadedFor.current = undefined
      setView(null)
      setFailed(false)
      setLoading(false)
      return
    }
    let current = true
    // Only the first load for an account blocks the screens; later loads
    // revalidate in the background so the open page is never unmounted.
    const first = loadedFor.current !== uid
    if (first) { setLoading(true); setView(null); setFailed(false) }
    const show = (v: PermissionView | null) => {
      if (!current) return
      setView(v)
      setFailed(v === null)
    }
    myPermissions()
      .then(v => show(v && typeof v.permissions === 'object' ? v : null))
      .catch(() => { if (first) show(null) })
      .finally(() => {
        if (!current) return
        loadedFor.current = uid
        setLoading(false)
      })
    return () => { current = false }
  }, [enabled, uid, epoch])

  const refresh = useCallback(() => setEpoch(n => n + 1), [])
  // Asked for by the user: load like the first time, with the spinner.
  const retry = useCallback(() => {
    loadedFor.current = undefined
    refresh()
  }, [refresh])
  // A 403 naming a real operation means the snapshot may be stale (an admin
  // changed it, or the policy was activated elsewhere). Self/deny answers and
  // the snapshot endpoint itself never trigger it, and at most one refresh per
  // REFRESH_GAP_MS runs, so a screen that keeps asking can't loop.
  useEffect(() => {
    const id = api.interceptors?.response.use(undefined, (err: unknown) => {
      if (staleSnapshotSignal(err) && Date.now() - lastRefresh.current > REFRESH_GAP_MS) {
        lastRefresh.current = Date.now()
        refresh()
      }
      return Promise.reject(err)
    })
    return () => { if (id !== undefined) api.interceptors?.response.eject(id) }
  }, [refresh])
  const can = useCallback((key: string) => {
    if (!enabled) return true
    return view?.permissions?.[key as keyof PermissionView['permissions']] === true
  }, [enabled, view])
  const value = useMemo(() => ({ loading, failed, view, can, refresh, retry }), [loading, failed, view, can, refresh, retry])
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

const REFRESH_GAP_MS = 10_000

export function staleSnapshotSignal(err: unknown): boolean {
  const e = err as { config?: { url?: string }; response?: { status?: number; data?: { permission?: string } } }
  const key = e?.response?.data?.permission
  if (e?.response?.status !== 403 || !key || key === 'self' || key === 'deny') return false
  return !e.config?.url?.includes('/auth/me/permissions')
}

export function usePermissions(): PermissionsState {
  return useContext(Ctx)
}
