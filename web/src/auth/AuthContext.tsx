import { createContext, useContext, useState, useEffect, useCallback, useMemo, ReactNode } from 'react'
import type { InternalAxiosRequestConfig } from 'axios'
import api, { passkeyAuthenticate, clearMediaToken, sessionLifecycle } from '../api/client'
import { load, save, remove } from '../lib/storage'
import { invalidateSWR } from '../lib/swrCache'
import { isIncognito, resetIncognitoFlag, clearIncognitoData } from '../lib/incognito'
import { setRevealHidden } from '../lib/reveal'
import { clearPlaylistSnapshot } from '../components/player/playlistSnapshot'
import { REFRESH_MAX_ATTEMPTS, httpStatusOf, isAuthRejection, refreshBackoffMs, shouldAttemptRefresh, shouldBootstrapRefresh } from './refreshPolicy'

export type Role = 'admin' | 'user' | 'guest'

export type AuthUser = {
  readonly id: number
  readonly username: string
  readonly email?: string
  readonly role: Role
  readonly status?: 'active' | 'pending' | 'disabled'
  readonly emailVerified?: boolean
  readonly mfaEnabled?: boolean
  readonly createdAt: string
}

type TokenBundle = {
  readonly access: string
  readonly refresh: string
  readonly expiresAt: string
  readonly user: AuthUser
}

type AuthContextValue = {
  readonly user: AuthUser | null
  readonly loading: boolean
  readonly enabled: boolean // server has auth turned on
  readonly isAdmin: boolean
  readonly isGuest: boolean
  readonly isAuthenticated: boolean
  readonly login: (username: string, password: string, remember: boolean, totp?: string) => Promise<void>
  readonly loginWithPasskey: (username: string, remember: boolean) => Promise<void>
  readonly completeOAuthLogin: (bundle: { access: string; refresh: string; user: AuthUser }) => void
  readonly logout: () => Promise<void>
  readonly refresh: () => Promise<void>
}

const Ctx = createContext<AuthContextValue | null>(null)
const ACCESS_KEY = 'auth.access'
const REFRESH_KEY = 'auth.refresh'

export function AuthProvider({ children }: { readonly children: ReactNode }) {
  const [user, setUser] = useState<AuthUser | null>(null)
  const [loading, setLoading] = useState(true)
  const [enabled, setEnabled] = useState(true) // assume enabled until config arrives

  // Inject Authorization header on every API request
  useEffect(() => {
    const reqInt = api.interceptors.request.use((config) => {
      const access = load<string>(ACCESS_KEY, '')
      if (access) config.headers.Authorization = `Bearer ${access}`
      return config
    })
    return () => api.interceptors.request.eject(reqInt)
  }, [])

  // Auto-refresh on 401, but only once per request to avoid loops
  useEffect(() => {
    const respInt = api.interceptors.response.use(
      (res) => res,
      async (error) => {
        const original = error.config as
          | (InternalAxiosRequestConfig & { _retry?: boolean; skipAuthRefresh?: boolean })
          | undefined
        // Don't try to refresh when the refresh call ITSELF 401s — that would
        // recurse into another refresh (request storm). Let it fall through to
        // logout instead.
        const isRefreshCall = typeof original?.url === 'string' && original.url.includes('/auth/refresh')
        // Best-effort session-lifecycle calls (logout / incognito cleanup &
        // heartbeat, marked skipAuthRefresh via sessionLifecycle()) must NOT
        // re-enter the refresh path: logout() calls DELETE /user/incognito,
        // which on a dead session 401s → refresh → 401 → logout() → …
        // infinite mutual recursion (the app never reaches login). Marked
        // calls fail straight through to their caller's try/catch.
        if (shouldAttemptRefresh({
          status: error.response?.status,
          retried: !!original?._retry,
          isRefreshCall,
          skipAuthRefresh: !!original?.skipAuthRefresh,
        })) {
          if (!original) throw error
          original._retry = true
          try {
            await refreshTokens()
            const access = load<string>(ACCESS_KEY, '')
            original.headers.Authorization = `Bearer ${access}`
            return api(original)
          } catch (refreshErr) {
            // Only log out on a GENUINE auth rejection. A transient refresh
            // failure (backend down during a deploy, network blip) must NOT drop
            // the session — that was forcing a re-login on every deploy.
            if (refreshAuthFailed(refreshErr)) await logout()
          }
        }
        throw error
      },
    )
    return () => api.interceptors.response.eject(respInt)
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // On mount: check if auth is enabled and restore session in parallel when a
  // stored access token exists (cuts 1 RTT off the initial render waterfall).
  useEffect(() => {
    const restore = async () => {
      const access = load<string>(ACCESS_KEY, '')
      const cfgPromise = api.get<{ enabled: boolean }>('/auth/config')
      const mePromise = access ? api.get<AuthUser>('/auth/me') : null

      let authEnabled = false
      try {
        const { data: cfg } = await cfgPromise
        authEnabled = cfg.enabled
        setEnabled(cfg.enabled)
      } catch {
        setEnabled(false)
        setLoading(false)
        // Consume any rejection on the speculative /auth/me request.
        mePromise?.catch(() => {})
        return
      }

      if (!authEnabled) {
        mePromise?.catch(() => {})
        setLoading(false)
        return
      }

      if (mePromise) {
        try {
          const { data } = await mePromise
          setUser(data)
        } catch (meErr) {
          const restored = await bootstrapMeAfterFailure(meErr)
          if (restored) setUser(restored)
        }
      }
      setLoading(false)
    }
    restore()
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const login = useCallback(async (username: string, password: string, remember: boolean, totp?: string) => {
    const { data } = await api.post<TokenBundle>('/auth/login', { username, password, remember, totp: totp || '' })
    save(ACCESS_KEY, data.access)
    // The refresh rides the httpOnly cookie now (issue #201); wipe any
    // legacy localStorage copy so it can't outlive its rotation.
    remove(REFRESH_KEY)
    setUser(data.user)
  }, [])

  const loginWithPasskey = useCallback(async (username: string, remember: boolean) => {
    const data = await passkeyAuthenticate(username, remember)
    save(ACCESS_KEY, data.access)
    remove(REFRESH_KEY)
    setUser(data.user)
  }, [])

  // Session ready from the Google OAuth flow (the bundle was already exchanged for the
  // single-use code at /auth/oauth/exchange).
  const completeOAuthLogin = useCallback((bundle: { access: string; refresh: string; user: AuthUser }) => {
    save(ACCESS_KEY, bundle.access)
    remove(REFRESH_KEY)
    setUser(bundle.user)
  }, [])

  const logout = useCallback(async () => {
    // Purge server-side incognito rows while the access token is still valid
    // (belt-and-suspenders with Logout's Optional claims path).
    if (isIncognito()) {
      try { await clearIncognitoData() } catch { /* ignore */ }
    }
    // Legacy body refresh when a pre-cookie session has one; the cookie
    // carries it otherwise (backend reads both, issue #201).
    const refresh = load<string>(REFRESH_KEY, '')
    // Marks the call as lifecycle: the 401 interceptor must not react to a
    // 401 from /auth/logout (the token is already dead in an expired session) — otherwise
    // logout re-enters refresh and the loop returns. Best-effort by design.
    try { await api.post('/auth/logout', { refresh }, sessionLifecycle()) } catch { /* ignore */ }
    clearTokens()
    setUser(null)
  }, [])

  const refresh = useCallback(async () => { await refreshTokens() }, [])

  const ctx = useMemo(() => ({
    user,
    loading,
    enabled,
    isAdmin: !enabled || user?.role === 'admin', // when auth disabled, treat as admin
    isGuest: enabled && user?.role === 'guest',
    isAuthenticated: !enabled || user !== null,
    login,
    loginWithPasskey,
    completeOAuthLogin,
    logout,
    refresh,
  }), [user, loading, enabled, login, loginWithPasskey, completeOAuthLogin, logout, refresh])

  return (
    <Ctx.Provider value={ctx}>
      {children}
    </Ctx.Provider>
  )
}

export function useAuth() {
  const ctx = useContext(Ctx)
  if (!ctx) throw new Error('useAuth must be used inside <AuthProvider>')
  return ctx
}

// ─── helpers (also usable outside React) ───────────────────────────────────

export function getAccessToken(): string {
  return load<string>(ACCESS_KEY, '')
}

export function getRefreshToken(): string {
  return load<string>(REFRESH_KEY, '')
}

// Single-flight refresh: concurrent 401s must share ONE refresh call. The
// backend ROTATES the refresh token on every /auth/refresh (consumes the old,
// issues a new one), so if N parallel requests each refresh, the 2nd+ send an
// already-consumed token → 401 → spurious logout. Sharing one in-flight promise
// makes all callers await the same rotation.
let refreshInFlight: Promise<void> | null = null

// RefreshError distinguishes WHY a refresh failed. authFailed=true means the
// session is genuinely invalid (no refresh token, or the server returned
// 401/403) → log out. authFailed=false means a TRANSIENT failure (backend down
// during a deploy, network blip, 5xx) survived all retries → keep the session;
// the next request recovers once the backend is back.
class RefreshError extends Error {
  constructor(readonly authFailed: boolean) {
    super(authFailed ? 'refresh rejected' : 'refresh failed transiently')
  }
}

function refreshAuthFailed(e: unknown): boolean {
  return e instanceof RefreshError && e.authFailed
}

async function refreshTokens(): Promise<void> {
  if (refreshInFlight) return refreshInFlight
  refreshInFlight = doRefresh().finally(() => { refreshInFlight = null })
  return refreshInFlight
}

// bootstrapMeAfterFailure is restore()'s own refresh fallback after /auth/me
// failed. The 401 interceptor already owns genuine rejections (refresh →
// retry → logout, marked config._retry): re-running the refresh for them
// would re-POST an already-torn-down session. Only failures the interceptor
// skipped (5xx/transport — the deploy window) are bootstrapped here with the
// retry/backoff ladder; on a real rejection the session is dropped.
// Returns the restored user, or null when the session could not be recovered.
async function bootstrapMeAfterFailure(meErr: unknown): Promise<AuthUser | null> {
  if (!shouldBootstrapRefresh(meErr)) {
    if (refreshAuthFailed(meErr)) clearTokens()
    return null
  }
  try {
    await refreshTokens()
    const { data } = await api.get<AuthUser>('/auth/me')
    return data
  } catch (e) {
    // Only drop the session on a genuine auth rejection. On a transient
    // failure (backend mid-deploy) keep the tokens so a retry/reload
    // recovers instead of forcing a re-login.
    if (refreshAuthFailed(e)) clearTokens()
    return null
  }
}

async function doRefresh(): Promise<void> {
  // The refresh token lives in an httpOnly cookie now (issue #201) — the
  // body carries only a LEGACY localStorage copy for sessions logged in
  // before the migration; empty is normal, the backend falls back to the
  // cookie. On success the legacy copy is dropped: the cookie now owns it.
  const legacyRefresh = load<string>(REFRESH_KEY, '')
  // Retry transient failures: the backend's rotation grace window makes a
  // re-sent (possibly already-consumed) token reissue a fresh pair instead of
  // revoking, so retrying across a deploy's restart window is safe.
  for (let attempt = 0; attempt < REFRESH_MAX_ATTEMPTS; attempt++) {
    try {
      const { data } = await api.post<TokenBundle>('/auth/refresh', { refresh: legacyRefresh })
      save(ACCESS_KEY, data.access)
      if (legacyRefresh) remove(REFRESH_KEY)
      return
    } catch (e) {
      if (isAuthRejection(httpStatusOf(e))) throw new RefreshError(true)
      if (attempt === REFRESH_MAX_ATTEMPTS - 1) throw new RefreshError(false)
      await new Promise((r) => setTimeout(r, refreshBackoffMs(attempt)))
    }
  }
  throw new RefreshError(false)
}

function clearTokens() {
  remove(ACCESS_KEY)
  remove(REFRESH_KEY)
  // Invalidates the cached media token (http module) along with logout/auth cleanup,
  // so the next session gets a fresh token instead of reusing the old session's.
  clearMediaToken()
  // Private-session hygiene: do not leave the next browser user with the
  // previous session's playlist, open curtain, or inherited incognito toggle.
  clearPlaylistSnapshot()
  resetIncognitoFlag()
  setRevealHidden(false)
  // User-scoped UI state must not leak into the next session either.
  purgeUserScopedUiKeys()
  invalidateSWR()
}

// Sweep of user-scoped UI keys on logout (keep this list explicit and
// commented — grep `lib/storage` helpers + their callers when adding entries).
// Device/shared settings (theme, locale, mediaModePref, volume, sidebar
// layout) are deliberately NOT cleared.
//   - 'pinnedSearches' — saved searches (components/SavedSearches.tsx).
//     ("Recent" searches are server-side per-user history — cleaned up by the
//     backend on logout; there is no localStorage key for them.)
//   - 'lastRoute' — cold-boot route restore (App.tsx / lib/bootRoute.ts); the
//     next user must not land on the previous user's last screen.
//   - 'library.filter' — LibraryPage view filter.
//   - 'downloads.completedFilter' — DownloadsPage completion filter.
export function purgeUserScopedUiKeys() {
  remove('pinnedSearches')
  remove('lastRoute')
  remove('library.filter')
  remove('downloads.completedFilter')
}
