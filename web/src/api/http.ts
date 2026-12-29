import axios, { AxiosError, type AxiosRequestConfig, type InternalAxiosRequestConfig } from 'axios'
import { isIncognito } from '../lib/incognito'
import { isRevealHidden } from '../lib/reveal'
import { AUTH_REQUEST_TIMEOUT_MS } from '../auth/sessionLock'
import { isRetryableGet, retryDelayMs, RETRY_MAX } from './retry'
import { jwtExpiry } from './jwtExp'

export const MAGNET_PREFIX = 'magnet:?xt=urn:btih:'

// sessionLifecycle marks best-effort session-lifecycle calls (logout,
// incognito cleanup/heartbeat) with skipAuthRefresh. The AuthContext's
// 401→refresh interceptor ignores 401s from those calls: without the marker,
// logout() re-enters the interceptor via its own DELETE /user/incognito
// (which 401s on an already-dead session) → refresh → 401 → logout() → … infinite
// mutual recursion (request storm in the proxy logs; the UI never reaches the
// login screen). These calls must fail straight into the caller's try/catch
// (they are fire-and-forget by design).
export function sessionLifecycle(config: AxiosRequestConfig = {}): AxiosRequestConfig {
  return { ...config, skipAuthRefresh: true } as AxiosRequestConfig
}

// authTransition marks auth cookie-mutating calls (login, passkey, OAuth
// exchange, logout, refresh) with skipAuthRefresh + a bounded HTTP timeout so
// a 401 inside the cross-tab auth cookie lock never re-enters refresh and
// deadlocks on the same exclusive lock.
export function authTransition(config: AxiosRequestConfig = {}): AxiosRequestConfig {
  return { timeout: AUTH_REQUEST_TIMEOUT_MS, ...config, skipAuthRefresh: true } as AxiosRequestConfig
}

// Exported so diagnostic shippers (lib/diag.ts) can post without re-wiring
// auth interceptors. Don't reach into this directly from feature code — keep
// using the helper functions below; this is for cross-cutting infra only.
export const api = axios.create({
  baseURL: '/api',
  headers: {
    'Content-Type': 'application/json',
  },
})

// Tag every request with X-JackUI-Incognito when the user has the toggle on.
// Backend middleware reads this and instructs history/library handlers to skip
// the write while still returning 200 — UX stays fluid, just nothing persists.
api.interceptors.request.use((config) => {
  if (isIncognito()) {
    config.headers['X-JackUI-Incognito'] = '1'
  }
  // When the hidden curtain is open (easter egg), let the backend include
  // hidden favourites / Continue Watching / downloads / local entries.
  if (!config.headers.has('X-JackUI-Reveal-Hidden') && isRevealHidden()) {
    config.headers['X-JackUI-Reveal-Hidden'] = '1'
  }
  return config
})

/** For a request about a playback that is private although incognito may be off by now
 * (see usePrivatePlayback): the server must record it as incognito all the same. */
export const privately = (isPrivate: boolean): AxiosRequestConfig | undefined =>
  isPrivate ? { headers: { 'X-JackUI-Incognito': '1' } } : undefined

// Retry idempotent GETs on transient failures (network blip, 429, 5xx) with
// backoff so a momentary hiccup doesn't surface as a hard error on cards,
// search, health probes, metadata, etc. POSTs are never retried (may mutate).
// 401s are left to the auth refresh interceptor (AuthContext) — not retried here.
api.interceptors.response.use(undefined, async (error: AxiosError) => {
  const config = error.config as (InternalAxiosRequestConfig & { _retryCount?: number }) | undefined
  if (!config || !isRetryableGet(config.method, error.response?.status)) {
    throw error
  }
  const attempt = config._retryCount ?? 0
  if (attempt >= RETRY_MAX) throw error
  config._retryCount = attempt + 1
  const ra = Number(error.response?.headers?.['retry-after'])
  await new Promise((res) => setTimeout(res, retryDelayMs(attempt, Number.isFinite(ra) ? ra : undefined)))
  return api(config)
})

// Remove stateful credentials that are rebuilt from the current browser
// session. This keeps media URLs idempotent when auth or the hidden curtain
// changes while a cached local-play URL is being reused.
function stripMediaCredentials(url: string): string {
  const qIdx = url.indexOf('?')
  if (qIdx === -1) return url
  const base = url.slice(0, qIdx)
  const params = url.slice(qIdx + 1).split('&').filter((p) => {
    if (!p) return false
    const key = p.split('=', 1)[0]
    return key !== 'token' && key !== 'revealHidden'
  })
  return params.length ? `${base}?${params.join('&')}` : base
}

// withToken appends an access token as ?token= query param. Used on URLs that
// go to <video src>/<track src> where Authorization headers cannot be
// set — the middleware accepts ?token= as a fallback. IDEMPOTENT for token and
// for the curtain state (stripMediaCredentials).
//
// override: when present, uses that token instead of the regular access token.
// Use case: PlayerModal fetches a media token (scope="media", long TTL)
// once on open and passes it here — if we used the regular access token, a
// background refresh would swap the query string and the <video> would reset
// playback to 0 (same path, "new" src from the browser's point of view).
export function withToken(url: string, override?: string): string {
  const raw = override ?? localStorage.getItem('jackui:auth.access')
  let result = stripMediaCredentials(url)
  const append = (key: string, value: string) => {
    result += `${result.includes('?') ? '&' : '?'}${key}=${encodeURIComponent(value)}`
  }
  // Native media elements, EventSource and iframe resources cannot carry the
  // axios header, so mirror the curtain state in the query string.
  if (isRevealHidden()) append('revealHidden', '1')
  if (raw) {
    const cleaned = String(raw).replaceAll(/^"|"$/g, '') // localStorage values are JSON-stringified
    append('token', cleaned)
  }
  return result
}

// fetchMediaToken asks the backend for a scope="media" JWT with a long TTL (6h by
// default). PlayerModal calls it on mount and passes the returned token to the
// URL builders via withToken's override param — so the <video src> URL
// stays stable for the whole playback session, surviving
// refreshes of the regular access token (which would swap the query string and
// knock playback back to 0).
//
// Cached until less than 30 min remain, then refetched when the player effect runs
// (mount or hash change; same-torrent track switches while mounted do not renew).
// Never renewed mid-playback of the current result, except warm-hold switches may
// restart the outgoing track once. Single-flight prevents concurrent renewals.
const MEDIA_TOKEN_MIN_REMAINING_MS = 30 * 60 * 1000
let mediaTokenCache: { token: string; exp: number | null } | null = null
let mediaTokenInFlight: Promise<string> | null = null
// Bumped by clearMediaToken: a POST started under an older generation must
// neither repopulate the cache nor hand its token to a caller of the new
// session when it lands after the clear.
let mediaTokenGeneration = 0

// mediaTokenRenewalPending reports whether the next fetchMediaToken call
// would renew (no cache, undecodable expiry, or <30 min left). The player
// checks it synchronously before awaiting the fetch: while a renewal is
// pending it drops the old token first, so a freshly mounted <video src> is
// never built with the nearly-expired token and swapped a moment later.
export function mediaTokenRenewalPending(): boolean {
  if (!mediaTokenCache) return true
  return !(mediaTokenCache.exp !== null && mediaTokenCache.exp - Date.now() >= MEDIA_TOKEN_MIN_REMAINING_MS)
}

export async function fetchMediaToken(): Promise<string> {
  if (!mediaTokenRenewalPending()) return mediaTokenCache?.token ?? ''
  if (mediaTokenInFlight) return mediaTokenInFlight
  const generation = mediaTokenGeneration
  let promise: Promise<string>
  promise = api.post('/auth/media-token')
    .then(r => {
      if (generation !== mediaTokenGeneration) return ''
      const token = r.data?.token || ''
      mediaTokenCache = { token, exp: jwtExpiry(token) }
      return token
    })
    // With auth disabled the server doesn't register this route at all: a 404
    // means "no token needed" (media URLs go without ?token=), not a failure.
    // Not cached, so turning auth on later is picked up on the next open.
    .catch((err: unknown) => {
      if (generation !== mediaTokenGeneration) return ''
      if ((err as { response?: { status?: number } })?.response?.status === 404) return ''
      throw err
    })
    .finally(() => { if (mediaTokenInFlight === promise) mediaTokenInFlight = null })
  mediaTokenInFlight = promise
  return promise
}

// clearMediaToken invalidates the cache above — called on logout/auth cleanup
// (clearTokens) so the next session gets a fresh token. The generation bump
// also fences any POST still in flight: its late completion resolves to ''
// and leaves both the cache and a newer single-flight untouched.
export function clearMediaToken() {
  mediaTokenGeneration++
  mediaTokenCache = null
  mediaTokenInFlight = null
}

export default api
