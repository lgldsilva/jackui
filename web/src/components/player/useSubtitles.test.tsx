// Lane W2 integration: useSubtitles wires the auto pipeline into the virtual
// auto subtitle state. Ready → autoSub set with the toast fired ONCE per file,
// sidecar/embedded slots untouched (no synthetic index), the choice saved to
// localStorage stays all-null (the auto pick is NEVER persisted), a quota
// failure toasts info while other failures stay quiet, and ANY manual pick
// replaces/disables the auto pick for the session.
import { useState } from 'react'
import { act, cleanup, fireEvent, render, renderHook, screen } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from '../../lib/i18n'

const mocks = vi.hoisted(() => ({
  castStart: vi.fn(),
  streamProbe: vi.fn(),
  streamSidecars: vi.fn(),
  subtitlesAuto: vi.fn(),
  subtitlesSearch: vi.fn(),
  localSubtrackBlobURL: vi.fn(),
  subtitleAutoStatus: vi.fn(),
  getSubtitleSettings: vi.fn(),
  isLocalHash: vi.fn(() => false),
  notify: vi.fn(),
  notifyError: vi.fn(),
}))

vi.mock('../../api/client', async (importOriginal) => ({
  // Real module otherwise (URL builders, types) — only the network surface is faked.
  ...(await importOriginal<typeof import('../../api/client')>()),
  streamProbe: mocks.streamProbe,
  streamSidecars: mocks.streamSidecars,
  subtitlesAuto: mocks.subtitlesAuto,
  subtitlesSearch: mocks.subtitlesSearch,
  localSubtrackBlobURL: mocks.localSubtrackBlobURL,
  subtitleAutoStatus: mocks.subtitleAutoStatus,
  getSubtitleSettings: mocks.getSubtitleSettings,
  isLocalHash: mocks.isLocalHash,
}))

// Toast is a module-level pub/sub — swap it for a spy recorder.
vi.mock('../Toast', () => ({
  useToast: () => ({ notify: mocks.notify, notifyError: mocks.notifyError }),
}))

import type { SearchResult, Subtitle, TorrentInfo } from '../../api/client'
import { load, save } from '../../lib/storage'
import { deferred } from '../../lib/deferred.testutil'
import { useSubtitles } from './useSubtitles'
import { useCast } from './useCast'
import { computeMediaUrls } from './mediaUrls'
import { EmbeddedTracksPanel } from './EmbeddedTracksPanel'

vi.mock('../../api/cast', () => ({ castDevices: async () => [], castStart: mocks.castStart }))

const HASH = 'a'.repeat(40)
const SETTINGS_ON = { default_languages: 'pt-BR,pt', auto_fetch: true, burn_default: false }
const AUTO_APPLIED_TOAST = 'PT-BR subtitle applied'
const AUTO_QUOTA_TOAST = 'OpenSubtitles quota exhausted — try later'

function torrentInfo(): TorrentInfo {
  return {
    infoHash: HASH,
    name: 'Show S01E01',
    totalSize: 100,
    // Two video files: the per-file reset test switches to index 1.
    files: [
      { index: 0, path: 'Show S01E01.mp4', size: 1, isVideo: true, downloaded: 1, progress: 1, priority: 'normal' },
      { index: 1, path: 'Show S01E02.mp4', size: 1, isVideo: true, downloaded: 1, progress: 1, priority: 'normal' },
    ],
    peers: 1,
    seeders: 2,
    downRate: 0,
    upRate: 0,
    progress: 1,
    primaryFile: 0,
  }
}

type SubsOpts = Parameters<typeof useSubtitles>[0]

// Minimal SearchResult fixture for the manual-panel tests (openSubtitlePanel
// needs a non-null result to fire; only `title` is really consumed).
function searchResult(): SearchResult {
  return {
    title: 'Show S01E01',
    tracker: 'TestTracker',
    categoryId: 5000,
    category: 'TV',
    size: 100,
    seeders: 5,
    leechers: 0,
    age: '1d',
    magnetUri: `magnet:?xt=urn:btih:${HASH}`,
    link: 'https://tracker.test/t/1',
    infoHash: HASH,
    publishDate: '2024-01-01',
  }
}

function makeOpts(over: Partial<SubsOpts> = {}): SubsOpts {
  return {
    // The offset effect walks video.textTracks — an empty iterable keeps every
    // path safe under jsdom (which has no TextTrack support).
    videoRef: { current: { textTracks: [] } as unknown as HTMLVideoElement },
    info: torrentInfo(),
    selectedFile: 0,
    serverReady: true,
    result: null,
    mediaToken: 'tok',
    setProbe: vi.fn(),
    autoFetchEnabled: true,
    ...over,
  }
}

// Resolve every pending microtask chain (settings read → status tick → apply).
async function drain() {
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)) })
}

async function renderSubs(over: Partial<SubsOpts> = {}) {
  const opts = makeOpts(over)
  const utils = renderHook(({ v }) => useSubtitles(v), { initialProps: { v: opts } })
  await drain()
  return { ...utils, opts }
}

beforeAll(async () => {
  await i18n.changeLanguage('en-US')
})

beforeEach(() => {
  localStorage.clear()
  mocks.streamProbe.mockReset().mockResolvedValue({ audio: [], subtitles: [] })
  mocks.streamSidecars.mockReset().mockResolvedValue([])
  mocks.subtitlesAuto.mockReset()
  mocks.subtitlesSearch.mockReset()
  mocks.localSubtrackBlobURL.mockReset()
  mocks.subtitleAutoStatus.mockReset().mockResolvedValue({ status: 'none' })
  mocks.getSubtitleSettings.mockReset().mockResolvedValue(SETTINGS_ON)
  mocks.isLocalHash.mockClear()
  mocks.notify.mockReset()
  mocks.notifyError.mockReset()
})

afterEach(cleanup)

describe('useSubtitles auto pipeline (lane W2)', () => {
  it('applies the ready answer as the virtual auto subtitle: dedicated state, one success toast, nothing persisted', async () => {
    mocks.subtitleAutoStatus.mockResolvedValueOnce({ status: 'ready', subtitle: { id: '77', language: 'pt-BR' } })
    const { result, opts, rerender } = await renderSubs()

    expect(result.current.autoSub).toEqual({ id: '77', language: 'pt-BR' })
    // Dedicated state: no synthetic sidecar/embedded index was touched.
    expect(result.current.sidecarIdx).toBeNull()
    expect(result.current.embeddedSub).toBeNull()
    expect(result.current.subActive).toBeNull()
    // Toast fires once per file — not per poll, not per rerender.
    expect(mocks.notify).toHaveBeenCalledTimes(1)
    expect(mocks.notify).toHaveBeenCalledWith(AUTO_APPLIED_TOAST, 'success')

    // The auto pick NEVER lands in the per-file choice persistence.
    const saved = load<Record<string, unknown> | null>(`sub.${HASH}.0`, null)
    expect(saved).toEqual({ external: null, embedded: null, sidecar: null, offset: 0 })
    expect(JSON.stringify(saved)).not.toContain('77')

    rerender({ v: opts })
    await drain()
    expect(mocks.subtitleAutoStatus).toHaveBeenCalledTimes(1)
    expect(mocks.notify).toHaveBeenCalledTimes(1)
  })

  it('toasts info once on a quota failure and sets the quiet failed flag', async () => {
    mocks.subtitleAutoStatus.mockResolvedValueOnce({ status: 'failed', reason: 'quota' })
    const { result } = await renderSubs()

    expect(result.current.autoSub).toBeNull()
    expect(result.current.autoFailed).toBe(true)
    expect(mocks.notify).toHaveBeenCalledTimes(1)
    expect(mocks.notify).toHaveBeenCalledWith(AUTO_QUOTA_TOAST, 'info')
  })

  it('stays quiet on other failures (hint only, no toast)', async () => {
    mocks.subtitleAutoStatus.mockResolvedValueOnce({ status: 'failed', reason: 'no_results' })
    const { result } = await renderSubs()

    expect(result.current.autoSub).toBeNull()
    expect(result.current.autoFailed).toBe(true)
    expect(mocks.notify).not.toHaveBeenCalled()
  })

  it('a manual search pick replaces the auto pick and disables the pipeline for the session', async () => {
    mocks.subtitleAutoStatus.mockResolvedValue({ status: 'ready', subtitle: { id: '77', language: 'pt-BR' } })
    const { result, opts, rerender } = await renderSubs()
    expect(result.current.autoSub).toEqual({ id: '77', language: 'pt-BR' })
    const callsAfterApply = mocks.subtitleAutoStatus.mock.calls.length

    const picked: Subtitle = {
      id: '42',
      language: 'pt-BR',
      release: 'Show.S01E01',
      url: '/api/subtitles/download/42',
      uploaderName: 'os-user',
      downloads: 10,
      hearingImpaired: false,
      trusted: true,
    }
    act(() => result.current.pickSubtitle(picked))
    await drain()

    expect(result.current.autoSub).toBeNull()
    expect(result.current.subActive).toBe('42')
    expect(result.current.autoFailed).toBe(false)
    // The pick itself persisted — a real manual choice wins.
    const saved = load<{ external: string | null } | null>(`sub.${HASH}.0`, null)
    expect(saved?.external).toBe('42')
    // No further status polls and no replacement toast after the manual pick.
    rerender({ v: opts })
    await drain()
    expect(mocks.subtitleAutoStatus).toHaveBeenCalledTimes(callsAfterApply)
    expect(mocks.notify).toHaveBeenCalledTimes(1)
  })

  it('an explicit user setter (remove/switch) drops the auto pick for the session', async () => {
    mocks.subtitleAutoStatus.mockResolvedValueOnce({ status: 'ready', subtitle: { id: '77', language: 'pt-BR' } })
    const { result } = await renderSubs()
    expect(result.current.autoSub).not.toBeNull()

    act(() => result.current.setSubActive(null))
    await drain()

    expect(result.current.autoSub).toBeNull()
    // Removing counts as a manual decision: the persisted choice stays all-null.
    const saved = load<{ external: string | null } | null>(`sub.${HASH}.0`, null)
    expect(saved?.external).toBeNull()
  })

  it('does not even read the pipeline when auto_fetch is off (fail closed)', async () => {
    await renderSubs({ autoFetchEnabled: false })
    expect(mocks.getSubtitleSettings).not.toHaveBeenCalled()
    expect(mocks.subtitleAutoStatus).not.toHaveBeenCalled()
  })

  it('arbitrates the probe auto-pick against the pipeline: an embedded pt pick landing AFTER the ready answer leaves exactly ONE active', async () => {
    // The designed RF7 replay race: the server-cached status answers ready
    // first, the ffprobe (embedded pt track) resolves later. Both auto-picks
    // fire through RAW setters — without arbitration both would stay active.
    let resolveStatus!: (v: { status: string; subtitle?: { id: string; language: string } }) => void
    mocks.subtitleAutoStatus.mockImplementationOnce(() => new Promise(res => { resolveStatus = res }))
    let resolveProbe!: (v: { audio: unknown[]; subtitles: Array<Record<string, unknown>> }) => void
    mocks.streamProbe.mockImplementationOnce(() => new Promise(res => { resolveProbe = res }))

    const { result } = await renderSubs()
    expect(result.current.autoSub).toBeNull()

    // 1. The pipeline answers ready → the virtual auto subtitle applies.
    await act(async () => { resolveStatus({ status: 'ready', subtitle: { id: '77', language: 'pt-BR' } }) })
    expect(result.current.autoSub).toEqual({ id: '77', language: 'pt-BR' })
    expect(result.current.embeddedSub).toBeNull()

    // 2. The probe lands late with an embedded pt track → it wins the display,
    //    the auto entry yields (cleared WITHOUT counting as a manual pick).
    await act(async () => { resolveProbe({ audio: [], subtitles: [{ index: 3, language: 'pt', image: false }] }) })

    expect(result.current.embeddedSub).toBe(3)
    expect(result.current.autoSub).toBeNull()
    expect(result.current.autoSource).toBe('embedded')
    // Exactly one decision, no re-poll, and the arbitration itself is silent:
    // the success toast fired once (for the apply), never again.
    expect(mocks.subtitleAutoStatus).toHaveBeenCalledTimes(1)
    expect(mocks.notify).toHaveBeenCalledTimes(1)
  })

  it('a file switch resets the auto state so the next file polls fresh', async () => {
    mocks.subtitleAutoStatus.mockResolvedValueOnce({ status: 'ready', subtitle: { id: '77', language: 'pt-BR' } })
    const { result, rerender } = await renderSubs()
    expect(result.current.autoSub).toEqual({ id: '77', language: 'pt-BR' })

    act(() => result.current.resetSubtitlesForFile())
    await drain()

    expect(result.current.autoSub).toBeNull()
    expect(result.current.autoFailed).toBe(false)

    // New file (index 1): the effect re-arms for the new session key.
    mocks.subtitleAutoStatus.mockResolvedValueOnce({ status: 'ready', subtitle: { id: '88', language: 'pt-BR' } })
    rerender({ v: makeOpts({ selectedFile: 1 }) })
    await drain()
    expect(result.current.autoSub).toEqual({ id: '88', language: 'pt-BR' })
  })

  // Cross-cutting review finding 5 (RF2): the manual panel must NOT hardcode
  // 'pt-BR,pt' — omitting the param lets the backend default (settings-driven
  // DefaultLanguages) apply, so an admin-configured language list reaches the
  // in-app picker too.
  it('manual panel auto-search sends no langs param (settings-driven default, RF2)', async () => {
    mocks.subtitleAutoStatus.mockResolvedValueOnce({ status: 'none' })
    mocks.subtitlesAuto.mockResolvedValueOnce({ osHash: 'x', osSize: 1, file: 'f', results: [] })
    const { result } = await renderSubs({ result: searchResult() })

    await act(async () => { await result.current.openSubtitlePanel() })

    expect(mocks.subtitlesAuto).toHaveBeenCalledTimes(1)
    // Exact arity: a third (langs) argument would pin the old hardcode.
    expect(mocks.subtitlesAuto).toHaveBeenCalledWith(HASH, 0)
  })

  it('manual panel fallback title search also omits langs (settings-driven default, RF2)', async () => {
    mocks.subtitleAutoStatus.mockResolvedValueOnce({ status: 'none' })
    mocks.subtitlesAuto.mockRejectedValueOnce(new Error('auto search down'))
    const { result } = await renderSubs({ result: searchResult() })

    await act(async () => { await result.current.openSubtitlePanel() })

    expect(mocks.subtitlesSearch).toHaveBeenCalledTimes(1)
    // Deep equality without a langs key: 'Show S01E01' parses to season 1,
    // episode 1, cleanQuery 'Show'; an explicit langs here would fail the match.
    expect(mocks.subtitlesSearch).toHaveBeenCalledWith('Show', { season: 1, episode: 1 })
  })
})

describe('effective subtitle across the player, TV and saved choice', () => {
  const external: Subtitle = {
    id: '42', language: 'pt-BR', release: 'x', url: '/x', uploaderName: 'u', downloads: 1, hearingImpaired: false, trusted: true,
  }
  const sidecar = { index: 3, language: 'pt', format: 'srt', path: 'show.srt', size: 1 }
  const probe = { audio: [], subtitles: [{ index: 3, language: 'pt', image: false }] }
  const saved = (file = 0) => load(`sub.${HASH}.${file}`, null)

  async function player(over: Partial<SubsOpts> = {}) {
    const cue = { startTime: 10, endTime: 12 }
    const track = { cues: [cue], addEventListener: vi.fn(), removeEventListener: vi.fn() }
    const videoRef = { current: { textTracks: [track], pause: vi.fn() } as unknown as HTMLVideoElement }
    const opts = makeOpts({ autoFetchEnabled: false, videoRef, result: searchResult(), ...over })
    mocks.castStart.mockReset().mockResolvedValue({ state: 'starting', infoHash: HASH, fileIndex: 0 })
    const { result } = renderHook(() => {
      const [selectedFile, setFile] = useState(0)
      const subs = useSubtitles({ ...opts, selectedFile })
      const { subtitleVttURL } = computeMediaUrls({
        ...opts, ...subs, selectedFile, transcodeAudio: null, forceH264: false, burnSubTrack: null,
        burnDefault: false, caps: null, authEnabled: true, probe: null,
      })
      const cast = useCast({
        info: opts.info, selectedFile, videoRef, subtitle: subs, libraryEntryID: null, privatePlayback: false,
        audioMode: false, getPlayhead: () => 0, resumePosition: null, onStart: vi.fn(), onReturn: vi.fn(),
      })
      const switchFile = (file: number) => { setFile(file); subs.resetSubtitlesForFile(file) }
      return { ...subs, subtitleVttURL, start: cast.start, switchFile }
    })
    await drain()
    const check = async (url: string, body: object, choice: object, fileIndex = 0) => {
      await act(() => result.current.start(1))
      expect.soft(result.current.subtitleVttURL).toBe(url + '?token=tok')
      expect.soft(mocks.castStart).toHaveBeenLastCalledWith({ deviceId: 1, infoHash: HASH, fileIndex, position: 0, ...body })
      expect.soft(saved(fileIndex)).toEqual({ external: null, sidecar: null, embedded: null, offset: 0, ...choice })
    }
    return { result, cue, check }
  }

  async function episodes() {
    save(`sub.${HASH}.1`, { external: null, embedded: null, sidecar: 3, offset: 1.5 })
    mocks.streamSidecars.mockResolvedValueOnce([]).mockResolvedValue([sidecar])
    const { result, check } = await player()
    const next = async () => { await act(async () => result.current.switchFile(1)) }
    const verify = () => check(`/api/stream/sidecar/${HASH}/3`, { sidecarIndex: 3, subtitleOffsetMs: 1500 }, { sidecar: 3, offset: 1.5 }, 1)
    return { result, next, verify }
  }

  it('discards completed results and searches the new episode on reopen', async () => {
    const { result, next, verify } = await episodes()
    mocks.subtitlesAuto.mockResolvedValueOnce({ results: [external] }).mockResolvedValueOnce({ results: [] })
    await act(() => result.current.openSubtitlePanel())
    expect(result.current.subResults).toEqual([external])
    act(() => result.current.setSubOpen(false))
    await next()
    await act(() => result.current.openSubtitlePanel())
    expect.soft(mocks.subtitlesAuto).toHaveBeenLastCalledWith(HASH, 1)
    expect.soft(result.current.subResults).toEqual([])
    await verify()
  })

  it('clears a search error when the torrent changes at the same file index', async () => {
    const { result, rerender, opts } = await renderSubs({ result: searchResult() })
    mocks.subtitlesAuto.mockRejectedValueOnce(new Error('fallback'))
    mocks.subtitlesSearch.mockRejectedValueOnce(new Error('old error'))
    await act(() => result.current.openSubtitlePanel())
    expect(result.current.subError).toBe('old error')
    rerender({ v: { ...opts, info: { ...torrentInfo(), infoHash: 'b'.repeat(40) } } })
    expect(result.current.subError).toBe('')
  })

  it.each(['hash', 'title', 'title error', 'hash error'])('ignores a late %s while the new search is loading', async path => {
    const { result, next, verify } = await episodes()
    const old = deferred<unknown>()
    const current = deferred<unknown>()
    if (path.startsWith('title')) {
      mocks.subtitlesAuto.mockRejectedValueOnce(new Error('fallback'))
      mocks.subtitlesSearch.mockReturnValueOnce(old.promise)
    } else mocks.subtitlesAuto.mockReturnValueOnce(old.promise)
    mocks.subtitlesAuto.mockReturnValueOnce(current.promise)
    act(() => { void result.current.openSubtitlePanel() })
    await drain()
    expect(result.current.subLoading).toBe(true)
    await next()
    expect.soft(result.current.subLoading).toBe(false)
    act(() => { void result.current.openSubtitlePanel() })
    await act(async () => {
      if (path.endsWith('error')) old.reject(new Error('previous episode'))
      else old.resolve(path === 'hash' ? { results: [external] } : [external])
    })
    expect.soft(mocks.subtitlesSearch).toHaveBeenCalledTimes(path.startsWith('title') ? 1 : 0)
    expect.soft(result.current).toMatchObject({ subResults: [], subLoading: true, subError: '' })
    await act(async () => current.resolve({ results: [{ ...external, id: '99' }] }))
    expect(result.current.subResults[0].id).toBe('99')
    await verify()
  })

  it.each(['episode', 'manual pick', 'read error'])('discards a stale upload (%s) before creating a blob or notifying', async change => {
    const { result, next, verify } = await episodes()
    const read = deferred<string>()
    const create = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:old')
    const file = { name: 'old.vtt', text: () => read.promise }
    const event = { target: { files: [file] } } as unknown as React.ChangeEvent<HTMLInputElement>
    if (change === 'manual pick') await next()
    const pending = result.current.handleCustomSubtitleUpload(event)
    if (change === 'manual pick') act(() => result.current.setSidecarIdx(3))
    else await next()
    await act(async () => {
      if (change === 'read error') read.reject(new Error('old file'))
      else read.resolve('WEBVTT')
      await pending
    })
    expect.soft(mocks.notify).not.toHaveBeenCalled()
    expect.soft(create).not.toHaveBeenCalled()
    create.mockRestore()
    await verify()
  })

  it.each(['probe', 'sidecar'])('prefers a complete sidecar to a forced subtitle with %s first', async first => {
    const tracks = deferred<typeof probe>()
    const files = deferred<typeof sidecar[]>()
    mocks.streamProbe.mockReturnValue(tracks.promise)
    mocks.streamSidecars.mockReturnValue(files.promise)
    const { result, check } = await player()
    const forced = { audio: [], subtitles: [{ ...probe.subtitles[0], forced: true }] }
    const deliverProbe = () => act(async () => tracks.resolve(forced))
    const deliverSidecar = () => act(async () => files.resolve([sidecar]))
    if (first === 'probe') {
      await deliverProbe()
      expect(result.current.embeddedSub).toBe(3)
      await deliverSidecar()
    } else {
      await deliverSidecar()
      await deliverProbe()
    }
    expect.soft(result.current.embeddedSub).toBeNull()
    await check(`/api/stream/sidecar/${HASH}/3`, { sidecarIndex: 3 }, { sidecar: 3 })
  })

  it('keeps a restored embedded choice and its offset when a sidecar arrives', async () => {
    save(`sub.${HASH}.0`, { external: null, embedded: 3, sidecar: null, offset: -1 })
    mocks.streamSidecars.mockResolvedValue([sidecar])
    const { check } = await player()
    await check(`/api/stream/subtrack/${HASH}/0/3`, {}, { embedded: 3, offset: -1 })
  })

  it('skips unsupported sidecars for the current episode without picking another episode', async () => {
    mocks.streamSidecars.mockResolvedValue([
      { ...sidecar, index: 2, path: 'Show.S01E01.pt.ass', format: 'ass' },
      { ...sidecar, index: 3, path: 'Show.S01E02.pt.srt', format: 'srt' },
      { ...sidecar, index: 4, path: 'Show.S01E01.pt.vtt', format: 'vtt' },
    ])
    const { check } = await player()
    await check(`/api/stream/sidecar/${HASH}/4`, { sidecarIndex: 4 }, { sidecar: 4 })
  })

  it.each([
    ['probe', 'S01E01', 'S01E02'], ['sidecar', 'S01E01', 'S01E02'],
    ['probe', '1x01', '1x02'], ['sidecar', '1x01', '1x02'],
    ['probe', '01', '02'], ['sidecar', '01', '02'],
  ])('does not auto-pick another episode sidecar when this episode has an ass file (%s first, %s)', async (first, ep, other) => {
    const seasonInfo: TorrentInfo = {
      ...torrentInfo(),
      name: 'Serie',
      files: [
        { index: 0, path: `Serie.${ep}.mkv`, size: 1, isVideo: true, downloaded: 1, progress: 1, priority: 'normal' },
        { index: 1, path: `Serie.${other}.mkv`, size: 1, isVideo: true, downloaded: 1, progress: 1, priority: 'normal' },
      ],
    }
    const seasonSidecars = [
      { index: 2, path: `Serie.${ep}.pt.ass`, size: 1, language: 'pt', format: 'ass' as const },
      { index: 3, path: `Serie.${other}.pt.srt`, size: 1, language: 'pt', format: 'srt' as const },
    ]
    const embedded = { audio: [], subtitles: [{ index: 4, language: 'pt', image: false }] }
    const tracks = deferred<typeof embedded>()
    const files = deferred<typeof seasonSidecars>()
    mocks.streamProbe.mockReturnValue(tracks.promise)
    mocks.streamSidecars.mockReturnValue(files.promise)
    const { result, check } = await player({ info: seasonInfo })
    const deliverProbe = () => act(async () => tracks.resolve(embedded))
    const deliverSidecar = () => act(async () => files.resolve(seasonSidecars))
    if (first === 'probe') {
      await deliverProbe()
      await deliverSidecar()
    } else {
      await deliverSidecar()
      await deliverProbe()
    }
    expect.soft(result.current.sidecars).toEqual(seasonSidecars)
    expect.soft(result.current.sidecarIdx).toBeNull()
    await check(`/api/stream/subtrack/${HASH}/0/4`, {}, { embedded: 4 })
  })

  it('keeps this episode\'s sidecar when the folder names an episode range', async () => {
    const files = [{ index: 0, path: '/tv/Serie.S01E01-E10/Serie.S01E02.mkv', size: 1, isVideo: true, downloaded: 1, progress: 1, priority: 'normal' as const }]
    mocks.streamSidecars.mockResolvedValue([
      { index: 3, path: 'Serie.S01E02.pt.srt', size: 1, language: 'pt', format: 'srt' },
      { index: 2, path: 'Serie.S01E01.pt.srt', size: 1, language: 'pt', format: 'srt' },
    ])
    const { check } = await player({ info: { ...torrentInfo(), files } })
    await check(`/api/stream/sidecar/${HASH}/3`, { sidecarIndex: 3 }, { sidecar: 3 })
  })

  it.each([[0, null], [1, 2]])('reads the episode in a Subs folder of a season torrent (file %s)', async (file, picked) => {
    const root = 'Serie.S01E01-E10/'
    const video = (index: number, path: string) => ({ index, path, size: 1, isVideo: true, downloaded: 1, progress: 1, priority: 'normal' as const })
    const files = [video(0, `${root}Serie.S01E01.mkv`), video(1, `${root}Serie.S01E02.mkv`)]
    mocks.streamSidecars.mockResolvedValue([{ index: 2, path: `${root}Subs/S01E02.pt.srt`, size: 1, language: 'pt', format: 'srt' }])
    const { result } = await player({ info: { ...torrentInfo(), files } })
    await act(async () => result.current.switchFile(file))
    expect(result.current.sidecars).toHaveLength(1)
    expect(result.current.sidecarIdx).toBe(picked)
  })

  it('still auto-picks a sidecar with no episode tag', async () => {
    const untagged = { index: 3, path: 'Serie.pt.srt', size: 1, language: 'pt', format: 'srt' as const }
    mocks.streamSidecars.mockResolvedValue([untagged])
    const { check } = await player()
    await check(`/api/stream/sidecar/${HASH}/3`, { sidecarIndex: 3 }, { sidecar: 3 })
  })

  it('closes the subtitle panel when switching episodes', async () => {
    const { result, next, verify } = await episodes()
    mocks.subtitlesAuto.mockResolvedValueOnce({ results: [external] })
    await act(() => result.current.openSubtitlePanel())
    expect(result.current.subOpen).toBe(true)
    await next()
    expect(result.current.subOpen).toBe(false)
    expect(result.current.subResults).toEqual([])
    await verify()
  })

  it('preserves an external offset when reselected and restores it after batched file switches', async () => {
    const { result, check } = await player()
    act(() => result.current.pickSubtitle(external))
    act(() => result.current.adjustSubOffset(1.5))
    act(() => result.current.pickSubtitle(external))
    const verify = () => check('/api/subtitles/download/42', { subtitleFileId: '42', subtitleOffsetMs: 1500 }, { external: '42', offset: 1.5 })
    await verify()
    act(() => result.current.switchFile(1))
    expect(result.current.subOffset).toBe(0)
    expect(saved(1)).toEqual({ external: null, embedded: null, sidecar: null, offset: 0 })
    act(() => result.current.switchFile(0))
    expect(result.current.subOffset).toBe(1.5)
    await verify()
  })

  it('leaves an external choice intact when clearing an inactive source', async () => {
    const { result, check } = await player()
    act(() => result.current.pickSubtitle(external))
    act(() => result.current.adjustSubOffset(1))
    act(() => {
      result.current.setSidecarIdx(null)
      result.current.clearCustomSub()
    })
    await check('/api/subtitles/download/42', { subtitleFileId: '42', subtitleOffsetMs: 1000 }, { external: '42', offset: 1 })
  })

  it('restores only the effective saved track and never transfers its offset to another track or file', async () => {
    save(`sub.${HASH}.0`, { external: '42', embedded: 1, sidecar: 3, offset: 1.5 })
    save(`sub.${HASH}.1`, { external: '42', embedded: null, sidecar: null, offset: -2 })
    mocks.streamSidecars.mockResolvedValue([sidecar])
    const { result, check } = await player()
    await check(`/api/stream/sidecar/${HASH}/3`, { sidecarIndex: 3, subtitleOffsetMs: 1500 }, { sidecar: 3, offset: 1.5 })
    act(() => result.current.setSidecarIdx(4))
    expect(result.current.subOffset).toBe(0)
    act(() => result.current.switchFile(1))
    expect(result.current.subActive).toBe('42')
    expect(result.current.subOffset).toBe(-2)
    expect(saved(0)).toMatchObject({ sidecar: 4, offset: 0 })
  })

  it('keeps the offset when clicking the active sidecar button again', async () => {
    mocks.streamSidecars.mockResolvedValue([sidecar])
    const { result, check } = await player()
    act(() => result.current.adjustSubOffset(-0.5))
    render(<EmbeddedTracksPanel {...result.current} probe={{ audio: [], subtitles: [] }}
      activeAudioIndex={null} selectAudio={vi.fn()} seamlessAudioOn={false} forceH264={false}
      burnSubTrack={null} isTranscoded={false} setForceH264={vi.fn()} setBurnSubTrack={vi.fn()} />)
    fireEvent.click(screen.getByTitle(sidecar.path))
    await check(`/api/stream/sidecar/${HASH}/3`, { sidecarIndex: 3, subtitleOffsetMs: -500 }, { sidecar: 3, offset: -0.5 })
  })

  it('keeps the sidecar format and sync when reopening the current file', async () => {
    mocks.streamSidecars.mockResolvedValue([sidecar])
    const { result, check } = await player()
    act(() => result.current.adjustSubOffset(1))
    act(() => result.current.switchFile(0))
    await check(`/api/stream/sidecar/${HASH}/3`, { sidecarIndex: 3, subtitleOffsetMs: 1000 }, { sidecar: 3, offset: 1 })
  })

  it('switches exclusively between sidecar, OpenSubtitles and embedded, even at equal indices', async () => {
    mocks.streamSidecars.mockResolvedValue([sidecar])
    const { result, check } = await player()
    act(() => result.current.adjustSubOffset(1.5))
    const pick = async () => {
      act(() => result.current.pickSubtitle(external))
      await check('/api/subtitles/download/42', { subtitleFileId: '42' }, { external: '42' })
    }
    await pick()
    act(() => result.current.adjustSubOffset(-1))
    act(() => result.current.setSidecarIdx(3))
    await check(`/api/stream/sidecar/${HASH}/3`, { sidecarIndex: 3 }, { sidecar: 3 })
    act(() => result.current.adjustSubOffset(1))
    act(() => result.current.setEmbeddedSub(3))
    await check(`/api/stream/subtrack/${HASH}/0/3`, {}, { embedded: 3 })
    await pick()
  })

  it('does not apply the offset again when the probe reports another track late', async () => {
    let resolve!: (value: typeof probe) => void
    mocks.streamProbe.mockReturnValue(new Promise(r => { resolve = r }))
    mocks.streamSidecars.mockResolvedValue([sidecar])
    const { result, cue, check } = await player()
    act(() => result.current.adjustSubOffset(1))
    expect(cue.startTime).toBe(11)
    await act(async () => resolve(probe))
    expect.soft(cue).toEqual({ startTime: 11, endTime: 13 })
    await check(`/api/stream/sidecar/${HASH}/3`, { sidecarIndex: 3, subtitleOffsetMs: 1000 }, { sidecar: 3, offset: 1 })
  })

  it.each([true, false])('a late sidecar respects an explicit decision (removed=%s)', async removed => {
    let resolve!: (value: typeof sidecar[]) => void
    mocks.streamSidecars.mockReturnValue(new Promise(r => { resolve = r }))
    const { result } = await player()
    act(() => result.current.pickSubtitle(external))
    if (removed) act(() => result.current.setSubActive(null))
    await act(async () => resolve([sidecar]))
    expect(result.current.sidecars).toEqual([sidecar])
    expect(result.current.sidecarIdx).toBeNull()
    expect(result.current.subtitleVttURL).toBe(removed ? '' : '/api/subtitles/download/42?token=tok')
  })
})

// Regression (#200): blob: URLs created for subtitles leaked when the player
// unmounted — the embedded-VTT effect never revoked on unmount, and the custom
// upload's cleanup used a state updater that never runs after unmount.
describe('useSubtitles blob URL lifetime', () => {
  let revoke: ReturnType<typeof vi.spyOn>
  beforeEach(() => { revoke = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {}) })
  afterEach(() => { vi.restoreAllMocks(); mocks.isLocalHash.mockReturnValue(false) })

  it('revokes the local embedded VTT blob on unmount', async () => {
    mocks.isLocalHash.mockReturnValue(true)
    mocks.localSubtrackBlobURL.mockResolvedValue('blob:embedded')
    const { result, unmount } = await renderSubs()
    act(() => { result.current.setEmbeddedSub(0) })
    await drain()
    expect(result.current.localEmbeddedVttURL).toBe('blob:embedded')

    revoke.mockClear()
    unmount()
    expect(revoke).toHaveBeenCalledWith('blob:embedded')
  })

  it('revokes the uploaded subtitle blob on unmount', async () => {
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:custom')
    const { result, unmount } = await renderSubs()
    const file = new File(['WEBVTT\n'], 'x.vtt', { type: 'text/vtt' })
    await act(async () => {
      await result.current.handleCustomSubtitleUpload({ target: { files: [file] } } as unknown as React.ChangeEvent<HTMLInputElement>)
    })
    expect(result.current.customSubURL).toBe('blob:custom')

    revoke.mockClear()
    unmount()
    expect(revoke).toHaveBeenCalledWith('blob:custom')
  })
})
