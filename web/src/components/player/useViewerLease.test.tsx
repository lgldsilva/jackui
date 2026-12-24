// Correctness regression for the viewer lease (BUG B/BUG C follow-up):
// exactly ONE lease per acquisition, keyed by a per-acquisition ?playback= id.
// Release waits for the open to settle (a close that overtook the open would
// be a server-side no-op while the late open pins the torrent until the TTL),
// and pagehide releases immediately via a keepalive fetch — the document is
// going away, so a promise chain may never continue. bfcache-persisted pages
// (ev.persisted) keep their lease: they keep playing when restored.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook } from '@testing-library/react'
import { releaseAbandoned, useViewerLease } from './useViewerLease'

const mocks = vi.hoisted(() => ({
  streamViewerOpen: vi.fn(),
  streamViewerClose: vi.fn(),
  getAccessToken: vi.fn(() => 'token-1'),
  refresh: vi.fn(),
  uid: vi.fn(),
  fetch: vi.fn(),
}))

vi.mock('../../api/client', () => ({
  streamViewerOpen: mocks.streamViewerOpen,
  streamViewerClose: mocks.streamViewerClose,
  isLocalHash: (h: string) => h.startsWith('local-'),
}))
vi.mock('../../auth/AuthContext', () => ({
  getAccessToken: mocks.getAccessToken,
  useAuthOptional: () => ({ refresh: mocks.refresh }),
}))
vi.mock('../../lib/uid', () => ({ uid: mocks.uid }))

const HASH_A = 'a'.repeat(40)
const HASH_B = 'b'.repeat(40)

beforeEach(() => {
  vi.useFakeTimers()
  let n = 0
  mocks.uid.mockReset().mockImplementation(() => `id-${++n}`)
  mocks.getAccessToken.mockReturnValue('token-1')
  mocks.refresh.mockReset().mockResolvedValue(undefined)
  mocks.streamViewerOpen.mockReset().mockResolvedValue(undefined)
  mocks.streamViewerClose.mockReset().mockResolvedValue(undefined)
  mocks.fetch.mockReset().mockResolvedValue(new Response(null, { status: 200 }))
  vi.stubGlobal('fetch', mocks.fetch)
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

async function flushMicrotasks() {
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
}

describe('useViewerLease', () => {
  it('V1: acquires on mount with a fresh id and releases on unmount with the SAME id; fetch untouched', async () => {
    const { unmount } = renderHook(() => useViewerLease(HASH_A))
    expect(mocks.uid).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerOpen).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_A, 'id-1')
    await flushMicrotasks()
    unmount()
    await flushMicrotasks()
    expect(mocks.streamViewerClose).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerClose).toHaveBeenCalledWith(HASH_A, 'id-1')
    expect(mocks.fetch).not.toHaveBeenCalled()
  })

  it('V2: cleanup before the open settles — close only fires once the open resolves', async () => {
    let resolveOpen: () => void = () => {}
    mocks.streamViewerOpen.mockImplementationOnce(() => new Promise<void>(res => { resolveOpen = res }))
    const { unmount } = renderHook(() => useViewerLease(HASH_A))
    unmount()
    await flushMicrotasks()
    expect(mocks.streamViewerClose).not.toHaveBeenCalled()
    await act(async () => { resolveOpen() })
    await flushMicrotasks()
    expect(mocks.streamViewerClose).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerClose).toHaveBeenCalledWith(HASH_A, 'id-1')
  })

  it('V3: a rejected open still releases (the POST may have reached the server)', async () => {
    mocks.streamViewerOpen.mockRejectedValueOnce(new Error('network down'))
    const { unmount } = renderHook(() => useViewerLease(HASH_A))
    await flushMicrotasks()
    unmount()
    await flushMicrotasks()
    expect(mocks.streamViewerClose).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerClose).toHaveBeenCalledWith(HASH_A, 'id-1')
  })

  it('V4: hash change A → B releases A and acquires B with a different id', async () => {
    const { rerender } = renderHook(({ hash }: { hash: string }) => useViewerLease(hash), { initialProps: { hash: HASH_A } })
    await flushMicrotasks()
    rerender({ hash: HASH_B })
    await flushMicrotasks()
    expect(mocks.uid).toHaveBeenCalledTimes(2)
    expect(mocks.streamViewerOpen).toHaveBeenNthCalledWith(1, HASH_A, 'id-1')
    expect(mocks.streamViewerOpen).toHaveBeenNthCalledWith(2, HASH_B, 'id-2')
    expect(mocks.streamViewerClose).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerClose).toHaveBeenCalledWith(HASH_A, 'id-1')
  })

  it('V5: pagehide releases immediately via keepalive DELETE fetch; a later unmount adds nothing', async () => {
    const { unmount } = renderHook(() => useViewerLease(HASH_A))
    await flushMicrotasks()
    act(() => { window.dispatchEvent(new Event('pagehide')) })
    expect(mocks.fetch).toHaveBeenCalledTimes(1)
    const [url, init] = mocks.fetch.mock.calls[0]
    expect(url).toBe(`/api/stream/${HASH_A}/viewer?playback=id-1`)
    expect(init.method).toBe('DELETE')
    expect(init.keepalive).toBe(true)
    expect(init.headers).toEqual({ Authorization: 'Bearer token-1' })
    expect(mocks.streamViewerClose).not.toHaveBeenCalled()
    unmount()
    await flushMicrotasks()
    expect(mocks.fetch).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerClose).not.toHaveBeenCalled()
  })

  it('V6: a bfcache-persisted pagehide sends nothing; a later unmount releases normally', async () => {
    const { unmount } = renderHook(() => useViewerLease(HASH_A))
    await flushMicrotasks()
    const ev = new Event('pagehide')
    Object.defineProperty(ev, 'persisted', { value: true })
    act(() => { window.dispatchEvent(ev) })
    expect(mocks.fetch).not.toHaveBeenCalled()
    expect(mocks.streamViewerClose).not.toHaveBeenCalled()
    unmount()
    await flushMicrotasks()
    expect(mocks.streamViewerClose).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerClose).toHaveBeenCalledWith(HASH_A, 'id-1')
    expect(mocks.fetch).not.toHaveBeenCalled()
  })

  it('V7: empty and local- hashes never call the API', async () => {
    const { rerender, unmount } = renderHook(({ hash }: { hash: string }) => useViewerLease(hash), { initialProps: { hash: '' } })
    await flushMicrotasks()
    rerender({ hash: 'local-abc123' })
    await flushMicrotasks()
    unmount()
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).not.toHaveBeenCalled()
    expect(mocks.streamViewerClose).not.toHaveBeenCalled()
    expect(mocks.fetch).not.toHaveBeenCalled()
  })

  it('V8: empty token → no Authorization header at all', async () => {
    mocks.getAccessToken.mockReturnValue('')
    renderHook(() => useViewerLease(HASH_A))
    await flushMicrotasks()
    act(() => { window.dispatchEvent(new Event('pagehide')) })
    expect(mocks.fetch).toHaveBeenCalledTimes(1)
    const [, init] = mocks.fetch.mock.calls[0]
    expect(init.headers).toEqual({})
  })

  it('V9: releaseAbandoned ignores empty and local- hashes', async () => {
    releaseAbandoned('')
    releaseAbandoned('local-x')
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).not.toHaveBeenCalled()
    expect(mocks.streamViewerClose).not.toHaveBeenCalled()
    expect(mocks.fetch).not.toHaveBeenCalled()
  })

  it('V10: an auth object identity change for the SAME hash neither releases nor re-acquires', async () => {
    // The effect deps must be [leaseHash] only: `auth` is the provider's
    // memo and its identity changes with user/loading. A re-run mid-playback
    // would release and re-acquire the lease — viewers go 1→0→1, the server
    // sees lastViewer, closes the HLS session and cancels the subtitle
    // fetch. The file's mock returns a NEW auth object per render, so a
    // re-render is exactly that change.
    const { rerender } = renderHook(() => useViewerLease(HASH_A))
    await flushMicrotasks()
    rerender()
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerClose).not.toHaveBeenCalled()
  })
})

// ─── Lease-held token freshness (keepalive release must not 401) ────────────
// The access JWT lives ~15 min and is renewed reactively (a 401 on some other
// Axios request). While a lease is held nothing guarantees such a request, so
// the hook renews proactively; the keepalive release then carries a live
// token. Test JWTs are built here with a tiny base64url encoder (no
// dependency); the hook only reads the `exp` claim via accessTokenExpiresAt.

function b64url(s: string): string {
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

function jwt(payload: object): string {
  return `${b64url('{"alg":"HS256","typ":"JWT"}')}.${b64url(JSON.stringify(payload))}.${b64url('signature')}`
}

describe('useViewerLease token freshness', () => {
  it('T1: refreshes a token expiring inside the margin; pagehide then sends the NEW token', async () => {
    // Inside the margin AT ACQUISITION (90 s left ≤ the 120 s margin): the
    // renewal now fires on the immediate acquisition check — before any tick.
    let token = jwt({ sub: 'u1', exp: (Date.now() + 90_000) / 1000 })
    const fresh = jwt({ sub: 'u1', exp: (Date.now() + 900_000) / 1000 })
    mocks.getAccessToken.mockImplementation(() => token)
    mocks.refresh.mockImplementation(async () => { token = fresh })
    const { unmount } = renderHook(() => useViewerLease(HASH_A))
    await flushMicrotasks()
    expect(mocks.refresh).toHaveBeenCalledTimes(1)
    expect(token).toBe(fresh)

    // The renewed token is far from expiry: no further refresh on the ticks.
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000) })
    expect(mocks.refresh).toHaveBeenCalledTimes(1)

    // The pagehide release must carry the NEW token, not the stale one from
    // the acquisition.
    act(() => { window.dispatchEvent(new Event('pagehide')) })
    expect(mocks.fetch).toHaveBeenCalledTimes(1)
    const [, init] = mocks.fetch.mock.calls[0]
    expect(init.headers).toEqual({ Authorization: `Bearer ${fresh}` })
    unmount()
    await flushMicrotasks()
  })

  it('T2: a token far from expiry is never refreshed', async () => {
    mocks.getAccessToken.mockReturnValue(jwt({ sub: 'u1', exp: (Date.now() + 600_000) / 1000 }))
    const { unmount } = renderHook(() => useViewerLease(HASH_A))
    await flushMicrotasks()
    await act(async () => { await vi.advanceTimersByTimeAsync(180_000) })
    expect(mocks.refresh).not.toHaveBeenCalled()
    unmount()
    await flushMicrotasks()
  })

  it('T3: no token (auth off) → no refresh, pagehide still sends the DELETE without Authorization', async () => {
    mocks.getAccessToken.mockReturnValue('')
    const { unmount } = renderHook(() => useViewerLease(HASH_A))
    await flushMicrotasks()
    await act(async () => { await vi.advanceTimersByTimeAsync(120_000) })
    expect(mocks.refresh).not.toHaveBeenCalled()
    act(() => { window.dispatchEvent(new Event('pagehide')) })
    expect(mocks.fetch).toHaveBeenCalledTimes(1)
    const [url, init] = mocks.fetch.mock.calls[0]
    expect(url).toBe(`/api/stream/${HASH_A}/viewer?playback=id-1`)
    expect(init.method).toBe('DELETE')
    expect(init.headers).toEqual({})
    unmount()
    await flushMicrotasks()
  })

  it('T4: an already-expired token refreshes at acquisition (exp − now is negative)', async () => {
    let token = jwt({ sub: 'u1', exp: (Date.now() - 5_000) / 1000 })
    const fresh = jwt({ sub: 'u1', exp: (Date.now() + 900_000) / 1000 })
    mocks.getAccessToken.mockImplementation(() => token)
    mocks.refresh.mockImplementation(async () => { token = fresh })
    const { unmount } = renderHook(() => useViewerLease(HASH_A))
    await flushMicrotasks()
    expect(mocks.refresh).toHaveBeenCalledTimes(1)
    // The renewed token is fresh: no further refresh on the first tick.
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000) })
    expect(mocks.refresh).toHaveBeenCalledTimes(1)
    unmount()
    await flushMicrotasks()
  })

  it('T5: after the lease is released the refresh tick is gone', async () => {
    // The token stays inside the margin for the WHOLE test: the JWT's exp is
    // fixed at build time and never renewed, so every check — the acquisition
    // one AND any tick a leaked clearInterval left behind — sees a due token
    // and calls refresh. Only the tick's absence can keep the count at 1.
    mocks.getAccessToken.mockReturnValue(jwt({ sub: 'u1', exp: (Date.now() + 90_000) / 1000 }))
    const { unmount } = renderHook(() => useViewerLease(HASH_A))
    await flushMicrotasks()
    expect(mocks.refresh).toHaveBeenCalledTimes(1) // the acquisition check
    expect(vi.getTimerCount()).toBe(1) // exactly the lease tick is scheduled
    unmount()
    await flushMicrotasks()
    expect(vi.getTimerCount()).toBe(0) // clearInterval ran: no timer left
    await act(async () => { await vi.advanceTimersByTimeAsync(600_000) })
    expect(mocks.refresh).toHaveBeenCalledTimes(1) // unchanged: no tick left to re-fire on the due token
  })

  it('T6: a token already near expiry at ACQUISITION refreshes before the first tick; the release ~30 s later carries the renewed token', async () => {
    // The player opened with ~20 s of access token left (a previous request
    // had just 401-refreshed it). The expiry check must run once at
    // acquisition, not only on the 60 s ticks: a tab closed at ~30 s would
    // otherwise send the keepalive release with the already-expired token,
    // get a 401 and strand the lease until its TTL (2 h).
    let token = jwt({ sub: 'u1', exp: (Date.now() + 20_000) / 1000 })
    const fresh = jwt({ sub: 'u1', exp: (Date.now() + 900_000) / 1000 })
    mocks.getAccessToken.mockImplementation(() => token)
    mocks.refresh.mockImplementation(async () => { token = fresh })
    const { unmount } = renderHook(() => useViewerLease(HASH_A))
    await flushMicrotasks()

    expect(mocks.refresh).toHaveBeenCalledTimes(1) // at acquisition, before any tick

    await act(async () => { await vi.advanceTimersByTimeAsync(30_000) })
    act(() => { window.dispatchEvent(new Event('pagehide')) })
    expect(mocks.fetch).toHaveBeenCalledTimes(1)
    const [, init] = mocks.fetch.mock.calls[0]
    expect(init.headers).toEqual({ Authorization: `Bearer ${fresh}` })
    unmount()
    await flushMicrotasks()
  })
})
