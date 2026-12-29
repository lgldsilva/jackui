import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render } from '@testing-library/react'

// The component under test is never mounted elsewhere (god-file); these mocks
// only fake the heavy seams AROUND it so the real reset closures run. The
// mocks deliberately call the real callbacks (resetForNewResult/resetForFile)
// through the same seams the real hooks use, so PlayerModal's own lines —
// including the watched-accumulator resets — execute and get coverage.
const transportTrigger = vi.hoisted(() => ({ triggerFileReset: (): void => {} }))
const session = vi.hoisted(() => ({ open: (_info: unknown): void => {} }))

vi.mock('./player/useStreamSession', async () => {
  const { useEffect } = await vi.importActual<typeof import('react')>('react')
  const { pickTorrentSource } = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    useStreamSession: (args: { result?: import('../api/client').SearchResult | null; resetForNewResult: (warmHold: boolean) => void; setInfo: (info: never) => void }) => {
      session.open = info => args.setInfo(info as never)
      // Mirrors the real result-open effect (useStreamSession.ts): it bails
      // without a torrent source and re-runs on the result OBJECT (its deps
      // include `result`, not only `result?.infoHash`), so a new result with
      // the same — or an empty — hash still resets.
      const { result } = args
      useEffect(() => {
        if (!result || !pickTorrentSource(result)) return
        args.resetForNewResult(false)
      }, [result])
      return { handlePlaybackStarted: () => {} }
    },
  }
})

vi.mock('./player/usePlayerTransport', async () => {
  const { useEffect } = await vi.importActual<typeof import('react')>('react')
  return {
    usePlayerTransport: (args: { resetForFile: (idx: number) => void }) => {
      useEffect(() => { transportTrigger.triggerFileReset = () => args.resetForFile(1) })
      return {
        displayFiles: [], mediaQueue: { indices: [], cursor: -1, nextIdx: -1 }, trackOrder: [],
        playFile: () => {}, handleNext: () => {}, handlePrev: () => {}, hasNext: false,
        hasPrev: false, handleVideoEnded: () => {}, inPlaylist: false, audioDirectSrc: '',
        activeMediaRef: { current: null }, aggregate: null, handleAudioTimeUpdate: () => {},
      }
    },
  }
})

vi.mock('./player/useSubtitles', () => ({
  useSubtitles: (_opts: Record<string, unknown>) => ({
    subOpen: false, subResults: [], subLoading: false, subError: '', subActive: null, subOffset: 0,
    autoSource: null, embeddedSub: null, customSubURL: null, customSubName: '', localEmbeddedVttURL: null,
    sidecars: [], sidecarIdx: null, autoSub: null, autoFailed: false, subtitleLabel: '',
    setSubOpen: () => {}, setSubActive: () => {}, setEmbeddedSub: () => {}, setSidecarIdx: () => {},
    setAutoSource: () => {}, handleCustomSubtitleUpload: async () => {}, clearCustomSub: async () => {},
    openSubtitlePanel: async () => {}, pickSubtitle: async () => {}, adjustSubOffset: () => {},
    resetSubOffset: () => {}, resetSubtitles: () => {}, resetSubtitlesForFile: () => {},
  }),
}))

vi.mock('./player/usePlayerDownloads', () => ({
  usePlayerDownloads: (_opts: Record<string, unknown>) => ({
    serverDownloadLoading: false, serverDownloadSuccess: false, playerDownload: null,
    setPlayerDownload: () => {}, localDownloadLoading: false, overrideCategory: '',
    setOverrideCategory: () => {}, classifyingCat: false, effectiveCategory: '',
    enqueueNextDownloadRef: { current: () => {} }, buildDownloadResult: () => null,
    handleServerDownload: () => {}, downloadFolderFromPlayer: async () => {},
    downloadDirFromPlayer: async () => {}, handleLocalDownload: async () => {},
    handleClassifyCategory: async () => {},
  }),
}))

const resume = vi.hoisted(() => ({ args: null as null | { resumePosition: number | null; setResumePosition: (p: number | null) => void } }))
vi.mock('./player/useResumePlayback', () => ({ useResumePlayback: (args: NonNullable<typeof resume.args>) => { resume.args = args; return { handleVideoCanPlay: () => {} } } }))
const tv = vi.hoisted(() => ({ onReturn: (_position: number | null): void => {} }))
vi.mock('./player/useCast', async () => {
  const actual = await vi.importActual<typeof import('./player/useCast')>('./player/useCast')
  return { useCast: (args: Parameters<typeof actual.useCast>[0]) => { tv.onReturn = args.onReturn; return actual.useCast(args) } }
})
vi.mock('./player/useVideoFallback', () => ({ useVideoFallback: () => ({ videoDiagnostic: () => ({ isTranscoded: true }), handleVideoError: () => {} }) }))
vi.mock('./player/usePlayerShellFocus', async () => {
  const { useRef } = await vi.importActual<typeof import('react')>('react')
  return { usePlayerShellFocus: () => useRef<HTMLDivElement>(null) }
})
vi.mock('./player/useFullscreen', () => ({ useFullscreen: () => ({ handleRequestFullscreen: () => {} }) }))
vi.mock('./player/mediaUrls', () => ({
  computeIsTranscoded: () => false,
  computeMediaUrls: (_args: Record<string, unknown>) => ({ streamURL: '', encoderLabel: '', isTranscoded: false, burnSubFileId: null }),
}))
vi.mock('./player/PlayerHeader', () => ({
  renderPlayerHeader: () => null,
  minimizedOrFullClass: () => 'player-shell-test',
  shellProps: () => ({ 'data-testid': 'player-modal-shell' }),
}))
vi.mock('./player/TorrentInfoSheet', () => ({ renderTorrentInfoModal: () => null }))
vi.mock('./player/PlaylistBar', () => ({ renderPlaylistBar: () => null }))
type ViewProps = {
  videoRef: { current: Partial<HTMLVideoElement> | null }
  progressStore: { getSnapshot: () => { currentTime: number } }
  onVideoError: () => void
  onPlaybackFailure: (failure: { reason: string }) => void
  onVideoCanPlay: () => void
  videoError: boolean
  renderVideoError: () => { props: { lastErrorDiag: unknown; onRetry: () => void } }
}
const view = vi.hoisted(() => ({ props: null as unknown }))
vi.mock('./player/ActiveStreamView', () => ({ ActiveStreamView: (props: unknown) => { view.props = props; return null } }))
vi.mock('./player/VideoErrorOverlay', () => ({ VideoErrorOverlay: () => null }))
vi.mock('./FileThumbHover', () => ({ useHoverThumb: () => ({ hide: () => {}, popover: null }) }))
vi.mock('../lib/useSwipe', () => ({ useSwipe: () => {} }))
vi.mock('../lib/useScrollLock', () => ({ useScrollLock: () => {} }))
vi.mock('../auth/AuthContext', () => ({ useAuth: () => ({ enabled: false }) }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k }) }))
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    favoritesList: vi.fn(() => Promise.resolve([])),
    getSubtitleSettings: vi.fn(() => Promise.resolve(null)),
    favoriteAdd: vi.fn(() => Promise.resolve()),
    favoriteRemove: vi.fn(() => Promise.resolve()),
  }
})
// Capture the refs PlayerModal hands to its per-timeupdate consumer, so the
// tests can assert what that consumer actually SEES after a reset (the
// semantics), not merely that a reset path ran.
const progressDeps = vi.hoisted(() => ({
  current: null as null | {
    watchedRef: { current: { hash: string | null; seconds: number } }
    lastTickRef: { current: number }
  },
}))
vi.mock('./player/usePlaybackProgress', () => ({
  usePlaybackProgress: (deps: NonNullable<typeof progressDeps.current>) => {
    progressDeps.current = deps
    return { handleTimeUpdate: () => {} }
  },
}))
// Spy on the accumulator factory; the real implementation stays in place.
vi.mock('./player/watchedAccumulator', async () => {
  const actual = await vi.importActual<typeof import('./player/watchedAccumulator')>('./player/watchedAccumulator')
  return { ...actual, emptyWatched: vi.fn(() => actual.emptyWatched()) }
})

import PlayerModal from './PlayerModal'
import { accumulateWatched, emptyWatched } from './player/watchedAccumulator'
import type { SearchResult } from '../api/client'

function mkResult(infoHash: string): SearchResult {
  return { title: 'Test', tracker: '', categoryId: 0, category: '', size: 1, seeders: 1, leechers: 0, age: '', magnetUri: `magnet:?xt=urn:btih:${infoHash || 'none'}`, link: '', infoHash, publishDate: '' }
}

describe('PlayerModal watched accumulator', () => {
  let consoleErrors: string[]
  beforeEach(() => {
    progressDeps.current = null
    vi.mocked(emptyWatched).mockClear()
    consoleErrors = []
    vi.spyOn(console, 'error').mockImplementation((...args: unknown[]) => { consoleErrors.push(args.join(' ')) })
  })
  afterEach(() => { vi.mocked(console.error).mockRestore(); cleanup() })

  it('initialises the accumulator and resets it when the result changes', () => {
    const a = mkResult('a')
    const { rerender } = render(<PlayerModal privatePlayback={false} result={a} onClose={() => {}} />)
    const afterMount = vi.mocked(emptyWatched).mock.calls.length
    expect(afterMount).toBeGreaterThanOrEqual(1) // lazy init (+ result-open reset)

    // Re-renders of the SAME result must not construct (and discard) a fresh
    // accumulator: the factory runs once for the init, not per render.
    rerender(<PlayerModal privatePlayback={false} result={a} onClose={() => {}} />)
    expect(vi.mocked(emptyWatched).mock.calls).toHaveLength(afterMount)

    rerender(<PlayerModal privatePlayback={false} result={mkResult('b')} onClose={() => {}} />)
    expect(vi.mocked(emptyWatched).mock.calls.length).toBeGreaterThan(afterMount)
    expect(consoleErrors).toEqual([])
  })

  it('resets the accumulator on the per-file reset too', () => {
    render(<PlayerModal privatePlayback={false} result={mkResult('a')} onClose={() => {}} />)
    const before = vi.mocked(emptyWatched).mock.calls.length
    act(() => { transportTrigger.triggerFileReset() })
    expect(vi.mocked(emptyWatched).mock.calls.length).toBeGreaterThan(before)
    expect(consoleErrors).toEqual([])
  })

  // During a seek the last timeupdate is still the old position: the retry after
  // an error must start where the element was going.
  it('keeps the position of the element when the video fails', () => {
    render(<PlayerModal privatePlayback={false} result={mkResult('a')} onClose={() => {}} />)
    act(() => { session.open({ infoHash: 'a', name: 'a', files: [] }) })
    const props = view.props as ViewProps
    props.videoRef.current = { currentTime: 320, error: null }
    act(() => { props.onVideoError() })
    expect((view.props as ViewProps).progressStore.getSnapshot().currentTime).toBe(320)
  })

  // Regression: the next episode offered to continue from the previous one's.
  it("the TV's position stays with its episode; the library's is not touched", () => {
    render(<PlayerModal privatePlayback={false} result={mkResult('a')} onClose={() => {}} />)
    act(() => { tv.onReturn(1200) })
    expect(resume.args?.resumePosition).toBe(1200)
    act(() => { transportTrigger.triggerFileReset() })
    expect(resume.args?.resumePosition).toBeNull()
    act(() => { resume.args?.setResumePosition(900) })
    act(() => { transportTrigger.triggerFileReset() })
    expect(resume.args?.resumePosition).toBe(900)
  })

  it('renders the shell and leaves nothing behind after unmount', () => {
    const { unmount, queryByTestId } = render(<PlayerModal privatePlayback={false} result={mkResult('a')} onClose={() => {}} />)
    expect(queryByTestId('player-modal-shell')).not.toBeNull()
    unmount()
    expect(queryByTestId('player-modal-shell')).toBeNull()
    expect(consoleErrors).toEqual([])
  })

  // T1.4 (#321): the cases above prove the reset paths RUN; these prove what
  // they DO, through the ref the playback-progress consumer actually reads.
  const seen = () => {
    const deps = progressDeps.current
    if (!deps) throw new Error('usePlaybackProgress was not rendered')
    return deps
  }

  it('keeps accumulated watch time across re-renders of the same result', () => {
    const a = mkResult('a') // same reference: the parent re-rendered, the result did not change
    const { rerender } = render(<PlayerModal privatePlayback={false} result={a} onClose={() => {}} />)
    const ref = seen().watchedRef
    accumulateWatched(ref.current, 'a', 1.5)
    seen().lastTickRef.current = 42
    rerender(<PlayerModal privatePlayback={false} result={a} onClose={() => {}} />)
    expect(seen().watchedRef).toBe(ref) // the consumer keeps reading the same container
    expect(seen().watchedRef.current).toEqual({ hash: 'a', seconds: 1.5 })
    expect(seen().lastTickRef.current).toBe(42)
    expect(consoleErrors).toEqual([])
  })

  it("does not carry result A's watch time into result B", () => {
    const { rerender } = render(<PlayerModal privatePlayback={false} result={mkResult('a')} onClose={() => {}} />)
    const ref = seen().watchedRef
    // Just under the 5-min auto-favorite threshold on A.
    for (let i = 0; i < 299; i++) accumulateWatched(ref.current, 'a', 1)
    seen().lastTickRef.current = 299
    expect(ref.current.seconds).toBe(299)

    rerender(<PlayerModal privatePlayback={false} result={mkResult('b')} onClose={() => {}} />)
    expect(seen().watchedRef).toBe(ref)
    expect(seen().watchedRef.current).toEqual(emptyWatched())
    expect(seen().lastTickRef.current).toBe(0)
    expect(consoleErrors).toEqual([])
  })

  // Hashless results share the accumulator key ('' === ''), so the hash check
  // in accumulateWatched cannot tell them apart: the explicit result-change
  // reset is the ONLY guard (see watchedAccumulator.ts).
  it('zeroes watch time between two consecutive hashless results', () => {
    const { rerender } = render(<PlayerModal privatePlayback={false} result={mkResult('')} onClose={() => {}} />)
    const ref = seen().watchedRef
    for (let i = 0; i < 299; i++) accumulateWatched(ref.current, '', 1)
    seen().lastTickRef.current = 299
    rerender(<PlayerModal privatePlayback={false} result={{ ...mkResult(''), title: 'Other' }} onClose={() => {}} />)
    expect(seen().watchedRef.current).toEqual(emptyWatched())
    expect(seen().lastTickRef.current).toBe(0)
    // Without that reset, 1s of the second result would cross 300s.
    accumulateWatched(seen().watchedRef.current, '', 1)
    expect(seen().watchedRef.current.seconds).toBe(1)
    expect(consoleErrors).toEqual([])
  })

  it('zeroes watch time and the tick baseline on a track switch within the torrent', () => {
    render(<PlayerModal privatePlayback={false} result={mkResult('a')} onClose={() => {}} />)
    accumulateWatched(seen().watchedRef.current, 'a', 1)
    seen().lastTickRef.current = 120
    act(() => { transportTrigger.triggerFileReset() })
    // Same hash, so the accumulator's own hash check would NOT reset it: only
    // the explicit per-file reset does.
    expect(seen().watchedRef.current).toEqual(emptyWatched())
    expect(seen().lastTickRef.current).toBe(0)
    expect(consoleErrors).toEqual([])
  })
})

it('explains a source that hls.js gave up on and tries again from the same position', async () => {
  render(<PlayerModal privatePlayback={false} result={mkResult('a')} onClose={() => {}} />)
  act(() => { session.open({ infoHash: 'a', name: 'a', files: [] }) })
  const props = () => view.props as ViewProps
  props().videoRef.current = { currentTime: 73 }
  await act(async () => { props().onPlaybackFailure({ reason: 'no_seeds' }) })
  expect(props().videoError).toBe(true)
  const screen = props().renderVideoError()
  expect(screen.props.lastErrorDiag).toEqual({ isTranscoded: true, failure: { reason: 'no_seeds' } })

  act(() => { screen.props.onRetry() })
  expect(props().videoError).toBe(false)
  const fresh = { currentTime: 0 }
  props().videoRef.current = fresh
  act(() => { props().onVideoCanPlay() })
  expect(fresh.currentTime).toBe(73)
})
