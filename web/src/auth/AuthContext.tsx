import { createContext, Fragment, useContext, useState, useEffect, useCallback, useMemo, ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import type { InternalAxiosRequestConfig } from 'axios'
import api, { passkeyAuthenticate, oauthExchange, clearMediaToken } from '../api/client'
import { authTransition } from '../api/http'
import { load, save, remove, storageKey } from '../lib/storage'
import { getSWRSessionGeneration, invalidateSWR } from '../lib/swrCache'
import { isIncognito, resetIncognitoFlag, clearIncognitoData } from '../lib/incognito'
import { setRevealHidden } from '../lib/reveal'
import { releasePushOnSignOut, syncPush } from '../lib/push'
import { setIncomingSession } from '../lib/incomingQueue'
import { forgetReturnPath } from '../lib/returnPath'
import { clearPlaylistSnapshot } from '../components/player/playlistSnapshot'
import { REFRESH_MAX_ATTEMPTS, httpStatusOf, isAuthRejection, refreshBackoffMs, shouldAttemptRefresh, shouldBootstrapRefresh } from './refreshPolicy'
import {
  advanceSessionEpoch,
  getActiveTabEpoch,
  isSessionEpochCurrent,
  subscribeCrossTabSessionChange,
  withAuthCookieLock,
} from './sessionLock'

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
  readonly chatEnabled: boolean // server exposes /api/chat/interpret on this node
  readonly isAdmin: boolean
  readonly isGuest: boolean
  readonly isAuthenticated: boolean
  readonly login: (username: string, password: string, remember: boolean, totp?: string) => Promise<void>
  readonly loginWithPasskey: (username: string, remember: boolean) => Promise<void>
  readonly loginWithOAuth: (code: string, totp?: string) => Promise<void>
  readonly completeOAuthLogin: (bundle: { access: string; refresh: string; user: AuthUser }) => void
  readonly logout: () => Promise<void>
  readonly refresh: () => Promise<void>
  readonly refreshAuthConfig: () => Promise<void>
}

type ScopedRequestConfig = InternalAxiosRequestConfig & {
  _retry?: boolean
  skipAuthRefresh?: boolean
  sessionGeneration?: number
  sessionEpoch?: string
}

function isStaleSessionRequest(config: ScopedRequestConfig | undefined): boolean {
  if (!config) return false
  if (config.sessionGeneration !== undefined && config.sessionGeneration !== getSWRSessionGeneration()) return true
  return !isSessionEpochCurrent(config.sessionEpoch)
}

const Ctx = createContext<AuthContextValue | null>(null)
const ACCESS_KEY = 'auth.access'
const REFRESH_KEY = 'auth.refresh'

// readAuthConfig resolves the server's explicit auth flag (null when
// unavailable or malformed so callers fail closed) and optional chat flag.
async function readAuthConfig(
  cfg: Promise<{ data: { enabled?: unknown; chatEnabled?: unknown } | null }>,
): Promise<{ enabled: boolean | null; chatEnabled: boolean }> {
  try {
    const { data } = await cfg
    const enabled = typeof data?.enabled === 'boolean' ? data.enabled : null
    return { enabled, chatEnabled: enabled === true && data?.chatEnabled === true }
  } catch {
    return { enabled: null, chatEnabled: false }
  }
}

type MeResult = { ok: true; data: AuthUser } | { ok: false; err: unknown }

type RestoredUser = AuthUser | 'unavailable' | null

async function restoreUser(result: MeResult, epoch: string): Promise<RestoredUser> {
  if (result.ok) return result.data
  // The GET already retried. Rotating the cookie cannot repair an unavailable account lookup.
  if (httpStatusOf(result.err) === 503) return 'unavailable'
  return bootstrapMeAfterFailure(result.err, epoch)
}

export function AuthProvider({ children }: { readonly children: ReactNode }) {
  const [user, setUser] = useState<AuthUser | null>(null)
  const [loading, setLoading] = useState(true)
  const [enabled, setEnabled] = useState(true) // assume enabled until config arrives
  const [chatEnabled, setChatEnabled] = useState(false)
  const { t } = useTranslation()
  const [failure, setFailure] = useState<'config' | 'account' | null>(null)
  const [retryConfig, setRetryConfig] = useState(0)
  const [sessionVersion, setSessionVersion] = useState(0)

  // Inject Authorization header and tag the active session epoch on every API request
  useEffect(() => {
    const reqInt = api.interceptors.request.use((config) => {
      const scoped = config as ScopedRequestConfig
      if (!scoped.skipAuthRefresh) {
        scoped.sessionEpoch ??= getActiveTabEpoch()
        if (isStaleSessionRequest(scoped)) {
          throw new Error('Session changed')
        }
      }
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
        const original = error.config as ScopedRequestConfig | undefined
        if (!original || isStaleSessionRequest(original)) throw error
        // Re-entering refresh under the auth cookie lock would deadlock.
        if (!shouldAttemptRefresh({
          status: error.response?.status,
          retried: !!original._retry,
          isRefreshCall: !!original.url?.includes('/auth/refresh'),
          skipAuthRefresh: !!original.skipAuthRefresh,
        })) throw error

        original._retry = true
        try {
          await refreshTokens()
        } catch (refreshErr) {
          if (accountUnavailable(refreshErr)) throw refreshErr
          if (refreshAuthFailed(refreshErr) && !isStaleSessionRequest(original)) await logoutIfEpoch(original.sessionEpoch)
          throw error
        }
        if (isStaleSessionRequest(original)) throw error
        original.headers.Authorization = `Bearer ${load<string>(ACCESS_KEY, '')}`
        try {
          return await api(original)
        } catch (retryErr) {
          // A 403 only refuses this request; the session was just renewed.
          if (httpStatusOf(retryErr) === 401 && !isStaleSessionRequest(original)) await logoutIfEpoch(original.sessionEpoch)
          throw retryErr
        }
      },
    )
    return () => api.interceptors.response.eject(respInt)
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Sync cross-tab session transitions (another tab logged out or logged in as
  // another user): drop stale SWR/media/player caches, remount user-scoped UI
  // via sessionVersion, and reload or clear user state.
  useEffect(() => {
    let active = true
    const unsub = subscribeCrossTabSessionChange(() => {
      clearMediaToken()
      clearPlaylistSnapshot()
      resetIncognitoFlag()
      setRevealHidden(false)
      invalidateSWR()
      setUser(null)
      setFailure(previous => previous === 'account' ? null : previous)
      setSessionVersion((v) => v + 1)
      const access = load<string>(ACCESS_KEY, '')
      setIncomingSession(access ? getActiveTabEpoch() : null)
      if (!access) {
        forgetReturnPath() // each tab keeps its own
        setLoading(false)
        return
      }
      setLoading(true)
      const syncEpoch = getActiveTabEpoch()
      api.get<AuthUser>('/auth/me')
        .then(({ data }) => {
          if (active && isSessionEpochCurrent(syncEpoch)) {
            claimDownloadPrefs(data)
            setUser(data)
            setSessionVersion((v) => v + 1)
          }
        })
        .catch((err: unknown) => {
          if (active && isSessionEpochCurrent(syncEpoch) && accountUnavailable(err)) setFailure('account')
        })
        .finally(() => {
          if (active && isSessionEpochCurrent(syncEpoch)) setLoading(false)
        })
    })
    return () => {
      active = false
      unsub()
    }
  }, [])

  // On mount: check if auth is enabled and restore session in parallel when a
  // stored access token exists (cuts 1 RTT off the initial render waterfall).
  useEffect(() => {
    let current = true
    const restore = async () => {
      const restoreEpoch = getActiveTabEpoch()
      const access = load<string>(ACCESS_KEY, '')
      // Bind incoming desktop links before waiting for /me: another tab
      // can switch accounts while the restore is in flight.
      setIncomingSession(access ? restoreEpoch : null)
      const cfgPromise = api.get<{ enabled: boolean; chatEnabled?: boolean }>('/auth/config')
      const mePromise = access ? api.get<AuthUser>('/auth/me').then(
        res => ({ ok: true as const, data: res.data }),
        err => ({ ok: false as const, err }),
      ) : null

      const cfg = await readAuthConfig(cfgPromise)
      if (!current) return
      if (cfg.enabled === null) {
        // Only an explicit boolean from the server may switch auth off; an
        // unreachable or malformed answer keeps everything closed behind a retry.
        setEnabled(true)
        setChatEnabled(false)
        setFailure('config')
        setLoading(false)
        return
      }
      setEnabled(cfg.enabled)
      setChatEnabled(cfg.chatEnabled)
      if (cfg.enabled && mePromise) {
        const restored = await restoreUser(await mePromise, restoreEpoch)
        if (!current) return
        if (restored && isSessionEpochCurrent(restoreEpoch)) {
          if (restored === 'unavailable') setFailure('account')
          else {
            claimDownloadPrefs(restored)
            setUser(restored)
          }
        }
      }
      setLoading(false)
    }
    void restore()
    return () => { current = false }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [retryConfig])

  // Keep this browser's push subscription tied to whoever is signed in. A stored
  // access token without a user is a session still being restored, not a sign-out.
  const userId = user?.id ?? null
  useEffect(() => {
    if (loading || !enabled || failure) return
    if (userId !== null) {
      void syncPush(userId)
      return
    }
    const releaseLeftover = () => { if (!load<string>(ACCESS_KEY, '')) void syncPush(null) }
    releaseLeftover()
    // A sign-out without network may have failed on both ends.
    globalThis.addEventListener('online', releaseLeftover)
    return () => globalThis.removeEventListener('online', releaseLeftover)
  }, [userId, loading, enabled, failure])

  const commitSession = useCallback((access: string, nextUser: AuthUser) => {
    save(ACCESS_KEY, access)
    // The refresh rides the httpOnly cookie now (issue #201); wipe any
    // legacy localStorage copy so it can't outlive its rotation.
    remove(REFRESH_KEY)
    clearMediaToken()
    invalidateSWR()
    setIncomingSession(advanceSessionEpoch())
    claimDownloadPrefs(nextUser)
    setUser(nextUser)
    setLoading(false)
  }, [])

  const login = useCallback(async (username: string, password: string, remember: boolean, totp?: string) => {
    await withAuthCookieLock(async () => {
      const { data } = await api.post<TokenBundle>(
        '/auth/login',
        { username, password, remember, totp: totp || '' },
        authTransition(),
      )
      commitSession(data.access, data.user)
    })
  }, [commitSession])

  const loginWithPasskey = useCallback(async (username: string, remember: boolean) => {
    let committed = false
    const data = await passkeyAuthenticate(username, remember, (bundle) => {
      committed = true
      commitSession(bundle.access, bundle.user)
    })
    if (!committed) commitSession(data.access, data.user)
  }, [commitSession])

  const loginWithOAuth = useCallback(async (code: string, totp?: string) => {
    await withAuthCookieLock(async () => {
      const bundle = await oauthExchange(code, totp)
      commitSession(bundle.access, bundle.user)
    })
  }, [commitSession])

  // Session ready from an already-exchanged OAuth bundle (kept for callers/tests).
  const completeOAuthLogin = useCallback((bundle: { access: string; refresh: string; user: AuthUser }) => {
    commitSession(bundle.access, bundle.user)
  }, [commitSession])

  const logoutIfEpoch = useCallback(async (expectedEpoch?: string) => {
    // Purge server-side incognito rows in parallel so it never delays entering
    // the cross-tab auth cookie lock queue.
    const incognitoCleanup = isIncognito() && (expectedEpoch === undefined || isSessionEpochCurrent(expectedEpoch))
      ? clearIncognitoData().catch(() => { /* ignore */ })
      : null
    await withAuthCookieLock(async () => {
      if (expectedEpoch !== undefined && !isSessionEpochCurrent(expectedEpoch)) return
      // Legacy body refresh when a pre-cookie session has one; the cookie
      // carries it otherwise (backend reads both, issue #201).
      const refresh = load<string>(REFRESH_KEY, '')
      const pushReleased = releasePushOnSignOut()
      // Marked via authTransition() (skipAuthRefresh + timeout) so a 401 from
      // /auth/logout never re-enters refresh and deadlocks on the cookie lock.
      try { await api.post('/auth/logout', { refresh }, authTransition()) } catch { /* ignore */ }
      await pushReleased
      clearTokens()
      setUser(null)
      setLoading(false)
    })
    if (incognitoCleanup) await incognitoCleanup
  }, [])

  const logout = useCallback(async () => {
    await logoutIfEpoch()
  }, [logoutIfEpoch])

  const refresh = useCallback(async () => { await refreshTokens() }, [])

  const refreshAuthConfig = useCallback(async () => {
    const epoch = getActiveTabEpoch()
    const cfg = await readAuthConfig(api.get<{ enabled: boolean; chatEnabled?: boolean }>('/auth/config'))
    if (cfg.enabled !== null && isSessionEpochCurrent(epoch)) {
      setChatEnabled(cfg.chatEnabled)
    }
  }, [])

  const ctx = useMemo(() => ({
    user,
    loading,
    enabled,
    chatEnabled,
    isAdmin: !enabled || user?.role === 'admin', // when auth disabled, treat as admin
    isGuest: enabled && user?.role === 'guest',
    isAuthenticated: !enabled || user !== null,
    login,
    loginWithPasskey,
    loginWithOAuth,
    completeOAuthLogin,
    logout,
    refresh,
    refreshAuthConfig,
  }), [user, loading, enabled, chatEnabled, login, loginWithPasskey, loginWithOAuth, completeOAuthLogin, logout, refresh, refreshAuthConfig])

  if (failure) {
    return (
      <main id="main-content" className="min-h-screen grid place-content-center p-6">
        <section role="alert" className="card max-w-sm space-y-4">
          <h1 className="font-semibold text-lg">{t('auth.unavailable_title')}</h1>
          <p className="text-text-secondary">{t('auth.unavailable')}</p>
          <button type="button" className="btn-primary" onClick={() => {
            setLoading(true)
            setFailure(null)
            setRetryConfig(n => n + 1)
          }}>{t('common.retry')}</button>
        </section>
      </main>
    )
  }

  return (
    <Ctx.Provider value={ctx}>
      <Fragment key={sessionVersion}>{children}</Fragment>
    </Ctx.Provider>
  )
}

export function useAuth() {
  const ctx = useContext(Ctx)
  if (!ctx) throw new Error('useAuth must be used inside <AuthProvider>')
  return ctx
}

// useAuthOptional is useAuth without the missing-provider throw: returns null
// when the component renders outside <AuthProvider> (isolated render contexts
// such as bare tests). Hook order stays stable — the only conditional part is
// the return value, so eslint's rules-of-hooks stays satisfied.
export function useAuthOptional() {
  return useContext(Ctx)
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
let refreshInFlight: { generation: number; epoch: string; promise: Promise<void> } | null = null

// RefreshError distinguishes WHY a refresh failed. authFailed=true means the
// session is genuinely invalid (no refresh token, or the server returned
// 401/403) → log out. authFailed=false means a TRANSIENT failure (backend down
// during a deploy, network blip, 5xx) survived all retries → keep the session;
// the next request recovers once the backend is back.
class RefreshError extends Error {
  readonly response?: { readonly status: number }
  constructor(readonly authFailed: boolean, status?: number) {
    super(authFailed ? 'refresh rejected' : 'refresh failed transiently')
    if (status !== undefined) this.response = { status }
  }
}

// A failed refresh has already exhausted its retry budget. Never start a
// second rotation or interpret the original /me 401 as a signed-out session.
function accountUnavailable(error: unknown): boolean {
  const status = httpStatusOf(error)
  return !refreshAuthFailed(error) && (status === undefined || status >= 500)
}

function refreshAuthFailed(e: unknown): boolean {
  return e instanceof RefreshError && e.authFailed
}

async function refreshTokens(): Promise<void> {
  const generation = getSWRSessionGeneration()
  const epoch = getActiveTabEpoch()
  if (refreshInFlight?.generation === generation && refreshInFlight.epoch === epoch) {
    return refreshInFlight.promise
  }
  const entry = { generation, epoch, promise: doRefresh(generation, epoch) }
  refreshInFlight = entry
  try { await entry.promise } finally { if (refreshInFlight === entry) refreshInFlight = null }
}

// bootstrapMeAfterFailure is restore()'s own refresh fallback after /auth/me
// failed. The 401 interceptor already owns genuine rejections (refresh →
// retry → logout, marked config._retry): re-running the refresh for them
// would re-POST an already-torn-down session. Only failures the interceptor
// skipped (5xx/transport — the deploy window) are bootstrapped here with the
// retry/backoff ladder; on a real rejection the session is dropped.
// Returns the restored user, or null when the session could not be recovered.
async function clearTokensIfEpoch(expectedEpoch: string): Promise<void> {
  await withAuthCookieLock(async () => {
    if (isSessionEpochCurrent(expectedEpoch)) clearTokens()
  })
}

async function bootstrapMeAfterFailure(meErr: unknown, restoreEpoch: string): Promise<RestoredUser> {
  if (meErr instanceof RefreshError || !shouldBootstrapRefresh(meErr)) {
    if (refreshAuthFailed(meErr)) await clearTokensIfEpoch(restoreEpoch)
    return accountUnavailable(meErr) ? 'unavailable' : null
  }
  try {
    await refreshTokens()
    if (!isSessionEpochCurrent(restoreEpoch)) return null
    const { data } = await api.get<AuthUser>('/auth/me')
    return isSessionEpochCurrent(restoreEpoch) ? data : null
  } catch (e) {
    // Only drop the session on a genuine auth rejection. On a transient
    // failure (backend mid-deploy) keep the tokens so a retry/reload
    // recovers instead of forcing a re-login.
    if (accountUnavailable(e)) return 'unavailable'
    if (refreshAuthFailed(e)) await clearTokensIfEpoch(restoreEpoch)
    return null
  }
}

function assertRefreshSession(generation: number, epoch: string): void {
  if (generation !== getSWRSessionGeneration() || !isSessionEpochCurrent(epoch)) {
    throw new RefreshError(false)
  }
}

function doRefresh(generation: number, epoch: string): Promise<void> {
  const initialAccess = load<string>(ACCESS_KEY, '')
  return withAuthCookieLock(async () => {
    assertRefreshSession(generation, epoch)
    // Another tab may have already rotated the access token for this same
    // session epoch while we waited for the exclusive cookie lock.
    const currentAccess = load<string>(ACCESS_KEY, '')
    if (initialAccess && currentAccess && currentAccess !== initialAccess) {
      return
    }
    // The refresh token lives in an httpOnly cookie now (issue #201) — the
    // body carries only a LEGACY localStorage copy for sessions logged in
    // before the migration; empty is normal, the backend falls back to the
    // cookie. On success the legacy copy is dropped: the cookie now owns it.
    const legacyRefresh = load<string>(REFRESH_KEY, '')
    // Hold the exclusive cookie lock across all retry attempts + backoffs so
    // an older attempt can never consume a newly created session's cookie.
    for (let attempt = 0; attempt < REFRESH_MAX_ATTEMPTS; attempt++) {
      assertRefreshSession(generation, epoch)
      try {
        const { data } = await api.post<TokenBundle>('/auth/refresh', { refresh: legacyRefresh }, authTransition())
        assertRefreshSession(generation, epoch)
        save(ACCESS_KEY, data.access)
        if (legacyRefresh) remove(REFRESH_KEY)
        return
      } catch (e) {
        assertRefreshSession(generation, epoch)
        if (isAuthRejection(httpStatusOf(e))) throw new RefreshError(true)
        if (attempt === REFRESH_MAX_ATTEMPTS - 1) throw new RefreshError(false, httpStatusOf(e))
        await new Promise((r) => setTimeout(r, refreshBackoffMs(attempt)))
      }
    }
    throw new RefreshError(false)
  })
}

// Folders and client of the last download (DownloadModal, AddTorrentModal).
function forgetDownloadPrefs() {
  for (const key of ['lastSavePath', 'recentSavePaths', 'lastClientId']) remove(key)
}

// A sign-out is not the only way an account ends (older versions kept these
// keys, a failed restore shows the login page), so they carry their owner.
function claimDownloadPrefs(user: AuthUser) {
  if (load<number | null>('downloadPrefs.owner', null) === user.id) return
  forgetDownloadPrefs()
  scrubSubtitleMetadata()
  save('downloadPrefs.owner', user.id)
}

function stripSubtitlePicked(key: string) {
  try {
    const raw = localStorage.getItem(key)
    if (!raw) return
    const parsed: unknown = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed) || !('picked' in parsed)) return
    const rest = { ...(parsed as Record<string, unknown>) }
    delete rest.picked
    localStorage.setItem(key, JSON.stringify(rest))
  } catch { /* skip malformed entry */ }
}

function scrubSubtitleMetadata() {
  try {
    const prefix = storageKey('sub.')
    const keys: string[] = []
    for (let i = 0; i < localStorage.length; i++) {
      const k = localStorage.key(i)
      if (k?.startsWith(prefix)) keys.push(k)
    }
    for (const k of keys) stripSubtitlePicked(k)
  } catch { /* storage unavailable */ }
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
  setIncomingSession(null)
  resetIncognitoFlag()
  setRevealHidden(false)
  // User-scoped UI state must not leak into the next session either.
  forgetReturnPath()
  purgeUserScopedUiKeys()
  invalidateSWR()
  advanceSessionEpoch()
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
//   - 'lastSavePath' / 'recentSavePaths' / 'lastClientId' — folders and client of
//     the last download (DownloadModal, AddTorrentModal): they name private paths.
//   - 'sub.*.picked' — readable subtitle names/releases are stripped while the
//     identifiers and timing offset remain.
export function purgeUserScopedUiKeys() {
  forgetDownloadPrefs()
  remove('pinnedSearches')
  remove('lastRoute')
  remove('library.filter')
  remove('downloads.completedFilter')
  remove('chat.noticeAccepted')
  scrubSubtitleMetadata()
}
