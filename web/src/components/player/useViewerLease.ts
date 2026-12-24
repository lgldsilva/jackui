// Viewer lease: exactly one acquisition per hash, released exactly once.
// The lease is keyed by a per-acquisition ?playback= id (user + id on the
// server), so a duplicate or foreign DELETE is a no-op and a close can never
// release an open that didn't happen.
import { useEffect, useRef } from 'react'
import { streamViewerClose, streamViewerOpen, isLocalHash } from '../../api/client'
import { getAccessToken, useAuthOptional } from '../../auth/AuthContext'
import { accessTokenExpiresAt } from '../../auth/tokenExpiry'
import { uid } from '../../lib/uid'

// While a lease is held the ACCESS token must stay fresh: it lives ~15 min and
// is renewed reactively — only when some Axios request answers 401. A playing
// torrent guarantees no such request (media bytes use the separate media
// token; the info poll only runs with the tab visible and the torrent
// incomplete), so a long session could end its tab with an expired token and
// the keepalive release below would 401, stranding the lease until its TTL
// (2 h). While the lease is held, a 1-min tick asks the auth context for its
// single-flight renewal shortly before expiry, and the SAME check also runs
// once at acquisition: the token can already be inside the margin when the
// player opens, and waiting a full tick would let the tab close with the
// stale token. Errors are swallowed; the next tick retries.
const LEASE_TOKEN_TICK_MS = 60_000
// Renew this long before exp — one full tick of slack; exp - now ≤ margin
// also fires for a token that already expired (negative difference).
const TOKEN_REFRESH_MARGIN_MS = 120_000

// On pagehide the document is going away and a promise chain (open.then(close))
// may never continue, so the release is a plain keepalive fetch — axios does
// not survive the unload. Same Authorization header the axios interceptor
// builds (AuthContext.tsx). The token is expected to be FRESH: the lease tick
// renews it while the player is open. Remaining known limit: a frozen or
// discarded tab runs no ticks, so after a long suspension (bfcache) the token
// can still be expired — that release 401s and the lease lives until its TTL.
// Best effort: errors are swallowed.
function releaseKeepalive(hash: string, playback: string): void {
  const headers: Record<string, string> = {}
  const token = getAccessToken()
  if (token) headers.Authorization = `Bearer ${token}`
  fetch(`/api/stream/${hash}/viewer?playback=${playback}`, { method: 'DELETE', keepalive: true, headers }).catch(() => {})
}

// Known limit: a tab closed before its open request reached the server can
// leak its lease, bounded by the backend's lease TTL. The two release paths
// differ there: the effect cleanup chains the close AFTER the open (the open
// settles within the request timeout, then the close follows it); the
// pagehide release sends an immediate best-effort DELETE that may reach the
// server BEFORE the open does — that lease then stays until the TTL expires.
export function useViewerLease(leaseHash: string): void {
  const auth = useAuthOptional()
  // The lease effect below must NOT list `auth` in its deps: it is the
  // provider's memo and its identity changes with user/loading — a re-run
  // mid-playback would release and re-acquire the lease (viewers 1→0→1, and
  // the server sees lastViewer: it closes the HLS session and cancels the
  // subtitle fetch). The ref is kept current by its own one-line effect and
  // only ever read inside the lease effect / its callbacks.
  const authRef = useRef(auth)
  useEffect(() => { authRef.current = auth }, [auth])
  useEffect(() => {
    if (!leaseHash || isLocalHash(leaseHash)) return
    const hash = leaseHash
    const playback = uid()
    const open = streamViewerOpen(hash, playback).catch(() => {})
    let released = false

    // Fresh-token check (see LEASE_TOKEN_TICK_MS above). With no auth
    // provider (`authRef.current` null), or no token at all (auth off → '' →
    // null expiry), it does nothing.
    const refreshIfNearExpiry = () => {
      const exp = accessTokenExpiresAt(getAccessToken())
      if (exp !== null && exp - Date.now() <= TOKEN_REFRESH_MARGIN_MS) {
        authRef.current?.refresh().catch(() => {})
      }
    }
    // Once at acquisition, then every tick — the same check: the token may
    // already be inside the margin when the player opens, and the first tick
    // is a full LEASE_TOKEN_TICK_MS away.
    refreshIfNearExpiry()
    const refreshTick = setInterval(refreshIfNearExpiry, LEASE_TOKEN_TICK_MS)

    const onPageHide = (ev: PageTransitionEvent) => {
      // persisted = frozen into the back/forward cache: the page keeps playing
      // when restored, so it must keep its lease (and its refresh tick).
      if (ev.persisted || released) return
      released = true
      window.removeEventListener('pagehide', onPageHide)
      clearInterval(refreshTick)
      releaseKeepalive(hash, playback)
    }

    const release = () => {
      if (released) return
      released = true
      window.removeEventListener('pagehide', onPageHide)
      clearInterval(refreshTick)
      // Wait for the open: React may run this cleanup before it settles
      // (StrictMode replay, a quick track switch). A close that overtook the
      // open would be a no-op on the server while the late open pins the
      // torrent until the lease TTL.
      open.then(() => { streamViewerClose(hash, playback).catch(() => {}) })
    }

    window.addEventListener('pagehide', onPageHide)
    return release
  }, [leaseHash])
}

// releaseAbandoned takes and releases one lease on a torrent that became
// active on the server after its player was already gone: no lease was ever
// taken for it, so no grace timer would run — only the idle reaper. One
// acquire followed by one release makes the server schedule the normal stop.
//
// Known window: when the SAME hash is acquired again right away (React
// StrictMode's dev replay, or A→B→A inside the add window), this close can
// reach the server before the new acquisition registers. For that instant
// viewers hits 0, so ReleaseViewerFor reports lastViewer: the handler stops
// the torrent's HLS sessions and the 8s grace drop is armed. A re-acquire
// cancels that pending drop (drop-timer stop + generation bump, which also
// obsoletes a callback that already fired), and a fire that slips through
// still refuses while a viewer holds a lease or a read is recent — the next
// player read restarts the HLS session on demand. Net effect: at most a
// brief re-buffer, no drop and no lease leak; dev replay or a very fast
// switch only.
export function releaseAbandoned(hash: string): void {
  if (!hash || isLocalHash(hash)) return
  const playback = uid()
  streamViewerOpen(hash, playback).catch(() => {})
    .then(() => { streamViewerClose(hash, playback).catch(() => {}) })
}
