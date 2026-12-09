import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render } from '@testing-library/react'

// The component under test is never mounted elsewhere (god-file); these mocks
// only fake the heavy seams AROUND it so the real reset closures run. The
// mocks deliberately call the real callbacks (resetForNewResult/resetForFile)
// through the same seams the real hooks use, so PlayerModal's own lines —
// including the watched-accumulator resets — execute and get coverage.
const transportTrigger = vi.hoisted(() => ({ triggerFileReset: (): void => {} }))

vi.mock('./player/useStreamSession', async () => {
  const { useEffect } = await vi.importActual<typeof import('react')>('react')
  return {
    useStreamSession: (args: { result?: { infoHash?: string } | null; resetForNewResult: (warmHold: boolean) => void }) => {
      // Mirrors the real hook: the result-open effect calls resetForNewResult
      // on open and on every result?.infoHash change.
      useEffect(() => { args.resetForNewResult(false) }, [args.result?.infoHash])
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

vi.mock('./player/useResumePlayback', () => ({ useResumePlayback: () => ({ handleVideoCanPlay: () => {} }) }))
vi.mock('./player/useVideoFallback', () => ({ useVideoFallback: () => ({ videoDiagnostic: null, handleVideoError: () => {} }) }))
vi.mock('./player/usePlayerShellFocus', async () => {
  const { useRef } = await vi.importActual<typeof import('react')>('react')
  return { usePlayerShellFocus: () => useRef<HTMLDivElement>(null) }
})
vi.mock('./player/useFullscreen', () => ({ useFullscreen: () => ({ handleRequestFullscreen: () => {} }) }))
vi.mock('./player/mediaUrls', () => ({
  computeMediaUrls: (_args: Record<string, unknown>) => ({ streamURL: '', encoderLabel: '', isTranscoded: false, burnSubFileId: null }),
}))
vi.mock('./player/PlayerHeader', () => ({
  renderPlayerHeader: () => null,
  minimizedOrFullClass: () => 'player-shell-test',
  shellProps: () => ({ 'data-testid': 'player-modal-shell' }),
}))
vi.mock('./player/TorrentInfoSheet', () => ({ renderTorrentInfoModal: () => null }))
vi.mock('./player/PlaylistBar', () => ({ renderPlaylistBar: () => null }))
vi.mock('./player/ActiveStreamView', () => ({ ActiveStreamView: () => null }))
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
// Spy on the accumulator factory; the real implementation stays in place.
vi.mock('./player/watchedAccumulator', async () => {
  const actual = await vi.importActual<typeof import('./player/watchedAccumulator')>('./player/watchedAccumulator')
  return { ...actual, emptyWatched: vi.fn(() => actual.emptyWatched()) }
})

import PlayerModal from './PlayerModal'
import { emptyWatched } from './player/watchedAccumulator'
import type { SearchResult } from '../api/client'

function mkResult(infoHash: string): SearchResult {
  return { title: 'Test', tracker: '', categoryId: 0, category: '', size: 1, seeders: 1, leechers: 0, age: '', magnetUri: '', link: '', infoHash, publishDate: '' }
}

describe('PlayerModal watched accumulator', () => {
  let consoleErrors: string[]
  beforeEach(() => {
    vi.mocked(emptyWatched).mockClear()
    consoleErrors = []
    vi.spyOn(console, 'error').mockImplementation((...args: unknown[]) => { consoleErrors.push(args.join(' ')) })
  })
  afterEach(() => { vi.mocked(console.error).mockRestore(); cleanup() })

  it('initialises the accumulator and resets it when the result changes', () => {
    const { rerender } = render(<PlayerModal result={mkResult('a')} onClose={() => {}} />)
    const afterMount = vi.mocked(emptyWatched).mock.calls.length
    expect(afterMount).toBeGreaterThanOrEqual(1) // lazy init (+ result-open reset)

    // Re-renders of the SAME result must not construct (and discard) a fresh
    // accumulator: the factory runs once for the init, not per render.
    rerender(<PlayerModal result={mkResult('a')} onClose={() => {}} />)
    expect(vi.mocked(emptyWatched).mock.calls).toHaveLength(afterMount)

    rerender(<PlayerModal result={mkResult('b')} onClose={() => {}} />)
    expect(vi.mocked(emptyWatched).mock.calls.length).toBeGreaterThan(afterMount)
    expect(consoleErrors).toEqual([])
  })

  it('resets the accumulator on the per-file reset too', () => {
    render(<PlayerModal result={mkResult('a')} onClose={() => {}} />)
    const before = vi.mocked(emptyWatched).mock.calls.length
    act(() => { transportTrigger.triggerFileReset() })
    expect(vi.mocked(emptyWatched).mock.calls.length).toBeGreaterThan(before)
    expect(consoleErrors).toEqual([])
  })

  it('renders the shell and leaves nothing behind after unmount', () => {
    const { unmount, queryByTestId } = render(<PlayerModal result={mkResult('a')} onClose={() => {}} />)
    expect(queryByTestId('player-modal-shell')).not.toBeNull()
    unmount()
    expect(queryByTestId('player-modal-shell')).toBeNull()
    expect(consoleErrors).toEqual([])
  })
})
