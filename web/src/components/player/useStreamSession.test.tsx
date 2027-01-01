// Correctness regression: the 2s progress poll
// `streamInfo(info.infoHash).then(setInfo)` had no staleness guard — an
// in-flight tick started for the PREVIOUS track resolves after the switch and
// stomps the new track's `info` (wrong file list/progress in the player UI).
// Mirrors DownloadsPage's loadSeqRef pattern: a poll may only apply its result
// while the hash it was started for is still the current one.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook } from '@testing-library/react'
import { api, clearMediaToken, fetchMediaToken } from '../../api/http'
import { useStreamSession } from './useStreamSession'
import type { SearchResult, TorrentInfo, TranscodeCapabilities } from '../../api/client'

const mocks = vi.hoisted(() => ({
  streamAdd: vi.fn(),
  streamMetadata: vi.fn(),
  streamInfo: vi.fn(),
  streamViewerOpen: vi.fn(),
  streamViewerClose: vi.fn(),
  subtitlesEnabled: vi.fn(),
  fetchMediaToken: vi.fn(),
  postToken: vi.fn(),
  transcodeCapabilities: vi.fn(),
  pickTorrentSource: vi.fn((r: { magnetUri?: string; link?: string }) => r.magnetUri || r.link || ''),
}))

vi.mock('../../lib/incognito', () => ({ isIncognito: () => false }))
vi.mock('../../api/client', async () => ({
  ...await import('../../api/http'),
  api: { get: vi.fn(), post: vi.fn() },
  streamAdd: mocks.streamAdd,
  streamMetadata: mocks.streamMetadata,
  streamInfo: mocks.streamInfo,
  streamViewerOpen: mocks.streamViewerOpen,
  streamViewerClose: mocks.streamViewerClose,
  subtitlesEnabled: mocks.subtitlesEnabled,
  fetchMediaToken: mocks.fetchMediaToken,
  transcodeCapabilities: mocks.transcodeCapabilities,
  pickTorrentSource: mocks.pickTorrentSource,
  isLocalHash: (h: string) => h.startsWith('local-'),
}))
// useStreamSession now holds the lease via useViewerLease, which reads the
// access token for the pagehide release and renews a near-expiry token via
// useAuthOptional — keep the real AuthContext module (and its import graph)
// out of this unit test. The stub is a single shared object so the lease
// hook's effect deps stay stable across rerenders.
vi.mock('../../auth/AuthContext', () => {
  const authStub = { refresh: vi.fn().mockResolvedValue(undefined) }
  return {
    getAccessToken: vi.fn(() => ''),
    useAuthOptional: () => authStub,
  }
})

const HASH_A = 'a'.repeat(40)
const HASH_B = 'b'.repeat(40)

function makeResult(infoHash: string): SearchResult {
  return {
    title: `Track ${infoHash[0]}`,
    tracker: 'MockTracker',
    categoryId: 3000,
    category: 'Music',
    size: 10_000_000,
    seeders: 10,
    leechers: 1,
    age: '1h',
    magnetUri: `magnet:?xt=urn:btih:${infoHash}`,
    link: 'https://mock.tracker/dl.torrent',
    infoHash,
    publishDate: '2024-01-01',
  }
}

function torrent(hash: string, progress: number): TorrentInfo {
  return {
    infoHash: hash,
    name: `torrent-${hash[0]}`,
    totalSize: 100,
    files: [],
    peers: 1,
    seeders: 2,
    downRate: 0,
    upRate: 0,
    progress,
    primaryFile: 0,
  }
}

type Deps = Parameters<typeof useStreamSession>[0]

// One deps object per test: the setter mocks keep a stable identity across
// rerenders so assertions can inspect the accumulated setInfo calls.
function makeDeps(): Deps {
  return {
    result: null,
    privatePlayback: false,
    audioMode: true,
    initialFileIndex: undefined,
    t: ((k: string) => k) as Deps['t'],
    info: null,
    selectedFile: 0,
    caps: {} as TranscodeCapabilities, // non-null → caps probe branch skipped
    blessed: false,
    setLoading: vi.fn(),
    setError: vi.fn(),
    setInfo: vi.fn(),
    setSelectedFile: vi.fn(),
    setServerReady: vi.fn(),
    setMediaToken: vi.fn(),
    setSubEnabled: vi.fn(),
    setCaps: vi.fn(),
    setBlessed: vi.fn(),
    resetForNewResult: vi.fn(),
  }
}

function validToken() {
  return 'header.' + btoa(JSON.stringify({ exp: Date.now() / 1000 + 3600 })) + '.sig'
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(Date.UTC(2026, 0, 1))
  clearMediaToken()
  mocks.postToken.mockReset().mockResolvedValue({ data: { token: validToken() } })
  vi.spyOn(api, 'post').mockImplementation(mocks.postToken)
  mocks.streamMetadata.mockResolvedValue(null)
  mocks.streamViewerOpen.mockResolvedValue(undefined)
  mocks.streamViewerClose.mockResolvedValue(undefined)
  mocks.subtitlesEnabled.mockResolvedValue(false)
  mocks.fetchMediaToken.mockReset().mockImplementation(fetchMediaToken)
  mocks.transcodeCapabilities.mockResolvedValue({})
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

async function flushMicrotasks() {
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
}

async function tick() {
  await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
}

describe('useStreamSession — progress poll staleness guard', () => {
  it('does NOT apply an in-flight poll tick from the previous track after the switch', async () => {
    const deps = makeDeps()
    // Track A opens; streamAdd resolves with the authoritative info.
    mocks.streamAdd.mockResolvedValueOnce(torrent(HASH_A, 0.5))
    const initial: Deps = { ...deps, result: makeResult(HASH_A), info: null }
    const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: initial })
    await flushMicrotasks()
    expect(deps.setInfo).toHaveBeenCalledWith(expect.objectContaining({ infoHash: HASH_A, progress: 0.5 }))

    // Parent state mirrors setInfo(torrentA) → the poll effect starts for A.
    rerender({ ...deps, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()

    // First tick starts an in-flight streamInfo(A) that stays unresolved
    // across the track switch.
    let resolveA: (v: TorrentInfo) => void = () => {}
    mocks.streamInfo.mockImplementationOnce(() => new Promise<TorrentInfo>(res => { resolveA = res }))
    await tick()
    expect(mocks.streamInfo).toHaveBeenCalledWith(HASH_A, false)

    // User switches to track B: streamAdd resolves B, parent state follows.
    mocks.streamAdd.mockResolvedValueOnce(torrent(HASH_B, 0.1))
    rerender({ ...deps, result: makeResult(HASH_B), info: null })
    await flushMicrotasks()
    rerender({ ...deps, result: makeResult(HASH_B), info: torrent(HASH_B, 0.1) })
    await flushMicrotasks()

    // A tick for B runs and applies normally.
    mocks.streamInfo.mockResolvedValueOnce(torrent(HASH_B, 0.2))
    await tick()
    expect(deps.setInfo).toHaveBeenCalledWith(expect.objectContaining({ infoHash: HASH_B, progress: 0.2 }))

    // THEN the stale tick for A finally resolves — it must be dropped.
    resolveA(torrent(HASH_A, 0.99))
    await flushMicrotasks()

    expect(deps.setInfo).not.toHaveBeenCalledWith(expect.objectContaining({ infoHash: HASH_A, progress: 0.99 }))
  })

  it('still applies poll ticks for the CURRENT hash (guard is not over-eager)', async () => {
    const deps = makeDeps()
    mocks.streamAdd.mockResolvedValue(torrent(HASH_A, 0.5))
    const initial: Deps = { ...deps, result: makeResult(HASH_A), info: null }
    const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: initial })
    await flushMicrotasks()
    rerender({ ...deps, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()

    mocks.streamInfo.mockResolvedValue(torrent(HASH_A, 0.6))
    await tick()

    expect(deps.setInfo).toHaveBeenCalledWith(expect.objectContaining({ infoHash: HASH_A, progress: 0.6 }))
  })
})

// With no cached credential and no outgoing item, clear the player token
// synchronously so a new media element cannot start with a stale URL.
it('clears the media token synchronously when a renewal is pending', async () => {
  let resolveToken: (t: string) => void = () => {}
  mocks.postToken.mockImplementationOnce(() => new Promise<string>(res => { resolveToken = res }).then(token => ({ data: { token } })))
  const deps = makeDeps()
  renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
  // The POST is still in flight, yet the old token is already dropped.
  expect(deps.setMediaToken).toHaveBeenCalledWith('')
  await act(async () => { resolveToken('renewed-token') })
  expect(deps.setMediaToken).toHaveBeenCalledWith('renewed-token')
})

it('keeps the cached media token when no renewal is pending', async () => {
  const cached = await fetchMediaToken()
  mocks.postToken.mockClear()
  const deps = makeDeps()
  renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
  await flushMicrotasks()
  expect(deps.setMediaToken).toHaveBeenCalledTimes(1)
  expect(deps.setMediaToken).toHaveBeenCalledWith(cached)
  expect(mocks.postToken).not.toHaveBeenCalled()
})

it('stops progress polling when a torrent reaches completion', async () => {
  mocks.streamInfo.mockReset().mockResolvedValue(torrent(HASH_A, 1))
  const deps = makeDeps()
  const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, info: torrent(HASH_A, 0.9) } })
  await tick()
  expect(mocks.streamInfo).toHaveBeenCalledTimes(1)
  rerender({ ...deps, info: torrent(HASH_A, 1) })
  await tick()
  await tick()
  expect(mocks.streamInfo).toHaveBeenCalledTimes(1)
})

// Prod regression: a favorite whose .torrent link was dead got a 502 from
// streamAdd, but the cached-metadata preview had already set `info`, so the
// 2s poll kept hitting /stream/info (404) for the whole session.
describe('useStreamSession — failed streamAdd', () => {
  it('passes the info_hash and stops the progress poll after streamAdd fails', async () => {
    mocks.streamAdd.mockRejectedValue({ response: { data: { error: 'failed to fetch .torrent' } } })
    mocks.streamInfo.mockResolvedValue(torrent(HASH_A, 0.5))
    const deps = makeDeps()
    deps.audioMode = false
    const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: deps })

    rerender({ ...deps, result: makeResult(HASH_A) })
    await flushMicrotasks()
    expect(mocks.streamAdd).toHaveBeenCalledWith(`magnet:?xt=urn:btih:${HASH_A}`, 'video', HASH_A, false)
    expect(deps.setError).toHaveBeenCalledWith('failed to fetch .torrent')

    // The metadata-cache preview lands (the parent re-renders with `info`).
    rerender({ ...deps, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    mocks.streamInfo.mockClear()
    await tick()
    await tick()
    expect(mocks.streamInfo).not.toHaveBeenCalled()
  })
})

// Viewer lease (BUG C): the lease may only be acquired from the authoritative
// streamAdd resolution — the metadata-cache preview fills `info` BEFORE the
// torrent is active on the server, and AcquireViewerFor silently no-ops for an
// unknown hash, so an early acquire would leave no lease to release on close.
describe('useStreamSession — viewer lease', () => {
  beforeEach(() => {
    // restoreAllMocks does not clear vi.fn() call history (see beforeEach
    // above): earlier tests acquire leases through the code under test, so
    // every lease assertion here counts only its own scenario's calls.
    mocks.streamAdd.mockClear()
    mocks.streamViewerOpen.mockClear()
    mocks.streamViewerClose.mockClear()
  })

  it('S1: the metadata-cache preview does NOT acquire the lease; only the resolved streamAdd does', async () => {
    const deps = makeDeps()
    let resolveAdd: (v: TorrentInfo) => void = () => {}
    mocks.streamMetadata.mockResolvedValueOnce(torrent(HASH_A, 0.1))
    mocks.streamAdd.mockImplementationOnce(() => new Promise<TorrentInfo>(res => { resolveAdd = res }))
    renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
    await flushMicrotasks()

    // Cache preview landed (`info` filled) while streamAdd is still pending.
    expect(deps.setInfo).toHaveBeenCalledWith(expect.objectContaining({ infoHash: HASH_A }))
    expect(mocks.streamViewerOpen).not.toHaveBeenCalled()

    await act(async () => { resolveAdd(torrent(HASH_A, 0.5)) })
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_A, expect.any(String))
  })

  it('S2: warm hold with cached preview — the preview lands (releasing A) and a failed add acquires nothing for B', async () => {
    const deps = makeDeps() // audioMode: true → warm hold applies
    mocks.streamAdd.mockResolvedValueOnce(torrent(HASH_A, 0.5))
    const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_A, expect.any(String))
    // Render A with a selected file so the next switch holds it on screen.
    rerender({ ...deps, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()

    // Switch to B under warm hold: its metadata preview lands, its add rejects.
    let rejectAdd: (e: unknown) => void = () => {}
    mocks.streamMetadata.mockResolvedValueOnce(torrent(HASH_B, 0.1))
    mocks.streamAdd.mockImplementationOnce(() => new Promise<TorrentInfo>((_, rej) => { rejectAdd = rej }))
    rerender({ ...deps, result: makeResult(HASH_B), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).not.toHaveBeenCalledWith(HASH_B, expect.any(String))

    await act(async () => { rejectAdd({ message: 'boom' }) })
    await flushMicrotasks()
    // The release is justified only because the preview really moved the UI onto B:
    expect(deps.setInfo).toHaveBeenCalledWith(expect.objectContaining({ infoHash: HASH_B }))
    expect(mocks.streamViewerClose).toHaveBeenCalledWith(HASH_A, expect.any(String))
    expect(mocks.streamViewerOpen).not.toHaveBeenCalledWith(HASH_B, expect.any(String))
  })

  it('S3: full reset (audioMode false) releases the lease BEFORE the next add resolves', async () => {
    const deps = makeDeps()
    deps.audioMode = false
    mocks.streamAdd.mockResolvedValueOnce(torrent(HASH_A, 0.5))
    const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_A, expect.any(String))

    // Switch to B with its add still pending.
    let resolveAdd: (v: TorrentInfo) => void = () => {}
    mocks.streamAdd.mockImplementationOnce(() => new Promise<TorrentInfo>(res => { resolveAdd = res }))
    rerender({ ...deps, result: makeResult(HASH_B), info: null })
    await flushMicrotasks()
    expect(mocks.streamViewerClose).toHaveBeenCalledWith(HASH_A, expect.any(String))
    expect(mocks.streamViewerOpen).not.toHaveBeenCalledWith(HASH_B, expect.any(String))

    await act(async () => { resolveAdd(torrent(HASH_B, 0.5)) })
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_B, expect.any(String))
  })

  it('S4: a failed Cinema↔Music re-send keeps the lease of the torrent still being watched', async () => {
    const deps = makeDeps()
    deps.audioMode = false
    mocks.streamAdd.mockResolvedValueOnce(torrent(HASH_A, 0.5))
    const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
    await flushMicrotasks()
    rerender({ ...deps, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()

    // Toggling the mode re-sends streamAdd on the SAME hash — it fails.
    mocks.streamAdd.mockRejectedValueOnce({ message: 'kind switch failed' })
    rerender({ ...deps, audioMode: true, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()
    expect(mocks.streamAdd).toHaveBeenCalledTimes(2) // the re-send did happen and fail
    expect(mocks.streamViewerOpen).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerClose).not.toHaveBeenCalled()
  })

  it('S5: warm hold with NO cached metadata — a failed add keeps the outgoing lease playing', async () => {
    const deps = makeDeps() // audioMode: true → warm hold applies
    mocks.streamAdd.mockResolvedValueOnce(torrent(HASH_A, 0.5))
    const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_A, expect.any(String))
    // Render A with a selected file so the next switch holds it on screen.
    rerender({ ...deps, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()

    // Switch to B under warm hold: no cached metadata (preview yields null),
    // add rejects. The UI stays on A (info/serverReady held by the warm hold),
    // so A's lease must survive.
    mocks.streamMetadata.mockResolvedValueOnce(null)
    mocks.streamAdd.mockRejectedValueOnce({ message: 'boom' })
    rerender({ ...deps, result: makeResult(HASH_B), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()
    expect(mocks.streamViewerClose).not.toHaveBeenCalled()
    expect(mocks.streamViewerOpen).not.toHaveBeenCalledWith(HASH_B, expect.any(String))
  })

  it('S6: an add that resolves AFTER the player left releases the abandoned torrent', async () => {
    const deps = makeDeps()
    let resolveAdd: (v: TorrentInfo) => void = () => {}
    mocks.streamAdd.mockImplementationOnce(() => new Promise<TorrentInfo>(res => { resolveAdd = res }))
    const { unmount } = renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
    await flushMicrotasks()
    // Still in flight: nothing acquired yet.
    expect(mocks.streamViewerOpen).not.toHaveBeenCalled()
    unmount()
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).not.toHaveBeenCalled()

    await act(async () => { resolveAdd(torrent(HASH_A, 0.5)) })
    await flushMicrotasks()
    // Exactly one acquire + one release with the SAME id, nothing else.
    expect(mocks.streamViewerOpen).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_A, expect.any(String))
    expect(mocks.streamViewerClose).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerClose).toHaveBeenCalledWith(HASH_A, mocks.streamViewerOpen.mock.calls[0][1])
  })

  it('S7: failed add THEN late preview — the lease moves when the preview moves the UI', async () => {
    const deps = makeDeps() // audioMode: true → warm hold applies
    mocks.streamAdd.mockResolvedValueOnce(torrent(HASH_A, 0.5))
    const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_A, expect.any(String))
    // Render A with a selected file so the next switch holds it on screen.
    rerender({ ...deps, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()

    // Switch to B under warm hold: BOTH the metadata preview and the add are
    // in flight, in an unknown order.
    let rejectAdd: (e: unknown) => void = () => {}
    let resolvePreview: (v: TorrentInfo | null) => void = () => {}
    mocks.streamMetadata.mockImplementationOnce(() => new Promise<TorrentInfo | null>(res => { resolvePreview = res }))
    mocks.streamAdd.mockImplementationOnce(() => new Promise<TorrentInfo>((_, rej) => { rejectAdd = rej }))
    rerender({ ...deps, result: makeResult(HASH_B), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()

    // The add fails FIRST: the UI is still on A — A's lease must stay.
    await act(async () => { rejectAdd({ message: 'boom' }) })
    await flushMicrotasks()
    expect(mocks.streamViewerClose).not.toHaveBeenCalled()

    // The late preview lands and moves the UI (and the <video>) onto B —
    // A's lease goes NOW, whatever the add's outcome was.
    await act(async () => { resolvePreview(torrent(HASH_B, 0.1)) })
    await flushMicrotasks()
    // The release is justified only because the preview really moved the UI onto B:
    expect(deps.setInfo).toHaveBeenCalledWith(expect.objectContaining({ infoHash: HASH_B }))
    expect(mocks.streamViewerClose).toHaveBeenCalledWith(HASH_A, expect.any(String))
    expect(mocks.streamViewerOpen).not.toHaveBeenCalledWith(HASH_B, expect.any(String))
  })

  it("S8: preview lands first under warm hold — outgoing lease released before B's add resolves", async () => {
    const deps = makeDeps() // audioMode: true → warm hold applies
    mocks.streamAdd.mockResolvedValueOnce(torrent(HASH_A, 0.5))
    const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_A, expect.any(String))
    rerender({ ...deps, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()

    let resolvePreview: (v: TorrentInfo | null) => void = () => {}
    let resolveAddB: (v: TorrentInfo) => void = () => {}
    mocks.streamMetadata.mockImplementationOnce(() => new Promise<TorrentInfo | null>(res => { resolvePreview = res }))
    mocks.streamAdd.mockImplementationOnce(() => new Promise<TorrentInfo>(res => { resolveAddB = res }))
    rerender({ ...deps, result: makeResult(HASH_B), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()

    // The preview resolves while B's add is still pending: the UI moves to B,
    // so A's lease is released BEFORE the add settles — not only when the
    // whole switch finished.
    await act(async () => { resolvePreview(torrent(HASH_B, 0.1)) })
    await flushMicrotasks()
    // The release is justified only because the preview really moved the UI onto B:
    expect(deps.setInfo).toHaveBeenCalledWith(expect.objectContaining({ infoHash: HASH_B }))
    expect(mocks.streamViewerClose).toHaveBeenCalledWith(HASH_A, expect.any(String))
    expect(mocks.streamViewerOpen).not.toHaveBeenCalledWith(HASH_B, expect.any(String))

    await act(async () => { resolveAddB(torrent(HASH_B, 0.5)) })
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_B, expect.any(String))
  })

  it("S9: preview under warm hold drops serverReady until B's add resolves, which also takes B's lease", async () => {
    const setServerReady = vi.fn()
    const deps = { ...makeDeps(), setServerReady } // audioMode: true → warm hold applies
    mocks.streamAdd.mockResolvedValueOnce(torrent(HASH_A, 0.5))
    const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_A, expect.any(String))
    // Render A with a selected file so the next switch holds it on screen.
    rerender({ ...deps, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()

    // Switch to B under warm hold: its cached preview lands while its add is
    // still pending. Readiness belongs to the torrent in `info`, so it must
    // drop NOW — otherwise buildStreamURL exposes B's stream URL before the
    // authoritative add resolves (which is also what takes B's lease).
    mocks.streamMetadata.mockResolvedValueOnce(torrent(HASH_B, 0.1))
    let resolveAddB: (v: TorrentInfo) => void = () => {}
    mocks.streamAdd.mockImplementationOnce(() => new Promise<TorrentInfo>(res => { resolveAddB = res }))
    rerender({ ...deps, result: makeResult(HASH_B), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()
    expect(deps.setInfo).toHaveBeenCalledWith(expect.objectContaining({ infoHash: HASH_B }))
    const readyCalls = setServerReady.mock.calls
    expect(readyCalls[readyCalls.length - 1]?.[0]).toBe(false)
    expect(mocks.streamViewerClose).toHaveBeenCalledWith(HASH_A, expect.any(String))
    expect(mocks.streamViewerOpen).not.toHaveBeenCalledWith(HASH_B, expect.any(String))

    // Only the resolved add restores readiness — and acquires B's lease.
    await act(async () => { resolveAddB(torrent(HASH_B, 0.5)) })
    await flushMicrotasks()
    const readyCallsAfter = setServerReady.mock.calls
    expect(readyCallsAfter[readyCallsAfter.length - 1]?.[0]).toBe(true)
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_B, expect.any(String))
  })

  it('S10: preview drops serverReady for B and a rejected add never revives it — B never plays without a lease', async () => {
    const setServerReady = vi.fn()
    const deps = { ...makeDeps(), setServerReady } // audioMode: true → warm hold applies
    mocks.streamAdd.mockResolvedValueOnce(torrent(HASH_A, 0.5))
    const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
    await flushMicrotasks()
    expect(mocks.streamViewerOpen).toHaveBeenCalledWith(HASH_A, expect.any(String))
    // Render A with a selected file so the next switch holds it on screen.
    rerender({ ...deps, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()

    // Switch to B under warm hold: its cached preview lands, then its add
    // REJECTS. The preview dropped readiness when it moved the UI onto B; the
    // failed add must not revive it — B stays unplayable (and leaseless).
    mocks.streamMetadata.mockResolvedValueOnce(torrent(HASH_B, 0.1))
    mocks.streamAdd.mockRejectedValueOnce({ message: 'boom' })
    rerender({ ...deps, result: makeResult(HASH_B), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()
    expect(deps.setInfo).toHaveBeenCalledWith(expect.objectContaining({ infoHash: HASH_B }))
    const readyCalls = setServerReady.mock.calls
    expect(readyCalls[readyCalls.length - 1]?.[0]).toBe(false)
    expect(mocks.streamViewerClose).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerClose).toHaveBeenCalledWith(HASH_A, expect.any(String))
    expect(mocks.streamViewerOpen).not.toHaveBeenCalledWith(HASH_B, expect.any(String))
  })

  it('S11: a re-send resolving after its effect was cleaned up is dropped entirely', async () => {
    const setInfo = vi.fn()
    const setSelectedFile = vi.fn()
    const deps = { ...makeDeps(), setInfo, setSelectedFile }
    mocks.streamAdd.mockResolvedValueOnce(torrent(HASH_A, 0.5))
    const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: { ...deps, result: makeResult(HASH_A) } })
    await flushMicrotasks()
    rerender({ ...deps, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()

    // Toggle to video mode: the re-send streamAdd stays in flight…
    let resolveResend: (v: TorrentInfo) => void = () => {}
    mocks.streamAdd.mockImplementationOnce(() => new Promise<TorrentInfo>(res => { resolveResend = res }))
    rerender({ ...deps, audioMode: false, result: makeResult(HASH_A), info: torrent(HASH_A, 0.5) })
    await flushMicrotasks()
    expect(mocks.streamAdd).toHaveBeenCalledTimes(2)

    // …while a switch to B cleans that effect up (full reset; B's add pending).
    mocks.streamAdd.mockImplementationOnce(() => new Promise<TorrentInfo>(() => {}))
    rerender({ ...deps, audioMode: false, result: makeResult(HASH_B), info: null })
    await flushMicrotasks()
    expect(mocks.streamViewerClose).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerOpen).toHaveBeenCalledTimes(1)

    // The stale re-send resolves: no info/file/lease may come out of it.
    await act(async () => { resolveResend(torrent(HASH_A, 0.9)) })
    await flushMicrotasks()
    expect(setInfo).toHaveBeenCalledTimes(1)
    expect(setSelectedFile).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerOpen).toHaveBeenCalledTimes(1)
    expect(mocks.streamViewerClose).toHaveBeenCalledTimes(1)
  })
})

function album(hash: string, trackCount = 6, primaryFile = 0): TorrentInfo {
  const files = Array.from({ length: trackCount }, (_, index) => ({
    index,
    path: `Track ${index + 1}.mp3`,
    size: 1000,
    downloaded: 1000,
    progress: 1,
    isVideo: false,
    isAudio: true,
    priority: 'normal' as const,
  }))
  return { ...torrent(hash, 1), files, primaryFile }
}

describe('useStreamSession — retry after failed streamAdd', () => {
  beforeEach(() => {
    mocks.streamAdd.mockClear()
    mocks.fetchMediaToken.mockClear()
    mocks.streamMetadata.mockReset().mockResolvedValue(null)
  })

  it.each([
    { label: 'primary file when initialFileIndex is omitted', initialFileIndex: undefined, expected: 0 },
    { label: 'initialFileIndex when specified', initialFileIndex: 2, expected: 2 },
  ])('retries B with $label instead of A track 4 and preserves the valid token', async ({ initialFileIndex, expected }) => {
    const albumA = album(HASH_A, 6, 0)
    const albumB = album(HASH_B, 6, 0)
    const deps = makeDeps()
    mocks.streamAdd.mockResolvedValueOnce(albumA)
    const { rerender, result } = renderHook((d: Deps) => useStreamSession(d), {
      initialProps: { ...deps, result: makeResult(HASH_A), info: null, selectedFile: -1 } as Deps,
    })
    await flushMicrotasks()
    rerender({ ...deps, result: makeResult(HASH_A), info: albumA, selectedFile: 4 })
    await flushMicrotasks()

    mocks.streamAdd.mockRejectedValueOnce({ message: 'B failed' })
    rerender({ ...deps, result: makeResult(HASH_B), info: albumA, selectedFile: 4, initialFileIndex })
    await flushMicrotasks()
    expect(deps.setError).toHaveBeenCalledWith('B failed')

    vi.mocked(deps.setMediaToken).mockClear()
    vi.mocked(deps.setSelectedFile).mockClear()
    mocks.fetchMediaToken.mockClear()
    mocks.postToken.mockClear()
    mocks.streamAdd.mockResolvedValueOnce(albumB)

    act(() => { result.current.retrySession() })
    await flushMicrotasks()

    expect(deps.setMediaToken).not.toHaveBeenCalled()
    expect(mocks.fetchMediaToken).toHaveBeenCalledTimes(1)
    expect(mocks.postToken).not.toHaveBeenCalled()
    expect(deps.setSelectedFile).toHaveBeenCalledWith(expected)
  })

  it('asks for another token when the one it holds expired before the retry', async () => {
    const deps = makeDeps()
    mocks.streamAdd.mockRejectedValueOnce({ message: 'B failed' })
    const { result } = renderHook((d: Deps) => useStreamSession(d), {
      initialProps: { ...deps, result: makeResult(HASH_B), info: null, selectedFile: -1 } as Deps,
    })
    await flushMicrotasks()

    vi.mocked(deps.setMediaToken).mockClear()
    vi.setSystemTime(Date.now() + 61 * 60_000)
    mocks.postToken.mockResolvedValueOnce({ data: { token: 'renewed-token' } })
    mocks.streamAdd.mockResolvedValueOnce(album(HASH_B, 6, 0))
    act(() => { result.current.retrySession() })
    await flushMicrotasks()

    expect(vi.mocked(deps.setMediaToken).mock.calls).toEqual(expect.arrayContaining([[''], ['renewed-token']]))
    expect(deps.setMediaToken).toHaveBeenLastCalledWith('renewed-token')
  })

  it('reuses selectedFile when retrying B whose metadata already matches B and keeps the valid token', async () => {
    const albumB = album(HASH_B, 6, 0)
    const deps = makeDeps()
    mocks.streamMetadata.mockResolvedValueOnce(albumB)
    mocks.streamAdd.mockRejectedValueOnce({ message: 'B failed' })
    const { rerender, result } = renderHook((d: Deps) => useStreamSession(d), {
      initialProps: { ...deps, result: makeResult(HASH_B), info: null, selectedFile: -1, initialFileIndex: 1 } as Deps,
    })
    await flushMicrotasks()
    rerender({ ...deps, result: makeResult(HASH_B), info: albumB, selectedFile: 3, initialFileIndex: 1 })
    await flushMicrotasks()

    vi.mocked(deps.setMediaToken).mockClear()
    vi.mocked(deps.setSelectedFile).mockClear()
    mocks.fetchMediaToken.mockClear()
    mocks.postToken.mockClear()
    mocks.streamAdd.mockResolvedValueOnce(albumB)

    act(() => { result.current.retrySession() })
    await flushMicrotasks()

    expect(deps.setMediaToken).not.toHaveBeenCalled()
    expect(mocks.fetchMediaToken).toHaveBeenCalledTimes(1)
    expect(mocks.postToken).not.toHaveBeenCalled()
    expect(deps.setSelectedFile).toHaveBeenCalledWith(3)
  })
})

it.each([
  { label: 'keeps a file picked', picked: 2, expected: 2 },
  { label: 'follows the final list when nothing was picked', picked: 0, expected: 1 },
])('$label while the torrent was still connecting', async ({ picked, expected }) => {
  let answer: (info: TorrentInfo) => void = () => {}
  mocks.streamMetadata.mockReset().mockResolvedValueOnce(album(HASH_A, 6, 0)).mockResolvedValue(null)
  mocks.streamAdd.mockReset().mockReturnValueOnce(new Promise<TorrentInfo>(r => { answer = r }))
  const deps = { ...makeDeps(), result: makeResult(HASH_A), selectedFile: -1 }
  const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: deps as Deps })
  await flushMicrotasks()
  rerender({ ...deps, info: album(HASH_A, 6, 0), selectedFile: 0 })
  rerender({ ...deps, info: album(HASH_A, 6, 0), selectedFile: picked })
  await flushMicrotasks()
  await act(async () => { answer(album(HASH_A, 6, 1)) })
  expect(deps.setSelectedFile).toHaveBeenLastCalledWith(expected)
})

it('opens the requested file again only for a new request', async () => {
  const resetForFile = vi.fn()
  const info = album(HASH_A)
  const deps = { ...makeDeps(), result: makeResult(HASH_A), initialFileIndex: 1, fileRequest: 1, resetForFile }
  mocks.streamAdd.mockReset().mockResolvedValue(info)
  const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: deps as Deps })
  await flushMicrotasks()
  // Another file was picked inside the player.
  rerender({ ...deps, info, selectedFile: 2 })
  await flushMicrotasks()
  expect(resetForFile).not.toHaveBeenCalled()

  rerender({ ...deps, info, selectedFile: 2, fileRequest: 2 })
  await flushMicrotasks()
  expect(resetForFile.mock.calls).toEqual([[1]])
  expect(mocks.streamAdd).toHaveBeenCalledTimes(1)

  // Asking for what is already playing does not restart it.
  rerender({ ...deps, info, selectedFile: 1, fileRequest: 3 })
  await flushMicrotasks()
  expect(resetForFile).toHaveBeenCalledTimes(1)
})

it('keeps the selected file and private request when switching the same torrent to video with a fresh token', async () => {
  const deps = { ...makeDeps(), privatePlayback: true, result: makeResult(HASH_A), initialFileIndex: 1 }
  const info = album(HASH_A)
  mocks.streamAdd.mockResolvedValue(info)
  mocks.streamViewerOpen.mockClear()
  mocks.streamViewerClose.mockClear()
  const { rerender } = renderHook((d: Deps) => useStreamSession(d), { initialProps: deps as Deps })
  await flushMicrotasks()
  rerender({ ...deps, info, selectedFile: 3 })
  await flushMicrotasks()

  mocks.postToken.mockResolvedValueOnce({ data: { token: 'fresh-video' } })
  rerender({ ...deps, info, selectedFile: 3, audioMode: false })
  await flushMicrotasks()

  expect(mocks.streamAdd).toHaveBeenLastCalledWith(deps.result.magnetUri, 'video', HASH_A, true)
  expect(mocks.fetchMediaToken).toHaveBeenLastCalledWith({ fresh: true })
  expect(deps.setMediaToken).toHaveBeenLastCalledWith('fresh-video')
  const update = vi.mocked(deps.setSelectedFile).mock.lastCall?.[0]
  if (typeof update !== 'function') throw new Error('Expected a selection updater')
  expect(update(3)).toBe(3)
  expect(update(-1)).toBe(1)
  expect(mocks.streamViewerOpen).toHaveBeenCalledTimes(1)
  expect(mocks.streamViewerClose).not.toHaveBeenCalled()
})
