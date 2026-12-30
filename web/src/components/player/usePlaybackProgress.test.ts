import { afterEach, describe, it, expect, vi } from 'vitest'
import { cleanup, renderHook } from '@testing-library/react'

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return { ...actual, favoriteAdd: vi.fn(() => Promise.resolve()) }
})

import { favoriteAdd } from '../../api/client'
import type { StreamFile, TorrentInfo } from '../../api/client'
import { usePlaybackProgress } from './usePlaybackProgress'
import { emptyWatched } from './watchedAccumulator'

const AUTO_FAV_THRESHOLD = 5 * 60

// updateBufferedRanges reads v.buffered.length (playerEffects.ts) and the
// hook only needs currentTime from the element, so a minimal fake is enough.
function mkVideo(): HTMLVideoElement {
  return { currentTime: 0, duration: 0, buffered: { length: 0 } } as unknown as HTMLVideoElement
}

function mkInfo(hash: string): TorrentInfo {
  const files: StreamFile[] = [
    { index: 0, path: 'File0.mkv', size: 1_000_000, isVideo: true, downloaded: 0, progress: 0, priority: 'normal' },
  ]
  return {
    infoHash: hash,
    name: 'Test Torrent',
    totalSize: files.reduce((s, f) => s + f.size, 0),
    files,
    peers: 5,
    seeders: 3,
    downRate: 100_000,
    upRate: 0,
    progress: 0,
    primaryFile: 0,
  }
}

type Deps = Parameters<typeof usePlaybackProgress>[0]

// Mirrors PlayerModal: watchedRef/lastTickRef are the component's persistent
// refs and survive a result switch (resetForNewResult only zeroes lastTickRef
// after the fix; watchedRef's own reset lives in the component, not here).
function buildDeps(
  info: TorrentInfo | null,
  isFavorite: boolean,
  video: HTMLVideoElement,
  watchedRef: { current: ReturnType<typeof emptyWatched> },
  lastTickRef: { current: number },
): Deps {
  return {
    videoRef: { current: video },
    info,
    selectedFile: 0,
    privatePlayback: false,
    serverReady: false,
    sidebarOpen: false,
    playbackSpeed: 1,
    mediaQueueNextIdx: -1,
    isFavorite,
    autoFavThreshold: AUTO_FAV_THRESHOLD,
    libraryEntryID: null,
    selectedFileRef: { current: null },
    watchedRef,
    lastTickRef,
    lastResumeSaveRef: { current: 0 },
    prefetchedNextEpRef: { current: false },
    prefetchedPlaylistN1Ref: { current: false },
    prefetchedPlaylistN2Ref: { current: false },
    autoDownloadDoneRef: { current: new Set<number>() },
    enqueueNextDownloadRef: { current: () => {} },
    setCurrentTime: vi.fn(),
    setDuration: vi.fn(),
    setBufferedEnd: vi.fn(),
    setBufferedRanges: vi.fn(),
    onAutoFavorite: vi.fn(),
  }
}

afterEach(cleanup)

describe('usePlaybackProgress', () => {
  it('does not carry watched seconds into a different result', () => {
    const video = mkVideo()
    // The component's persistent refs — the exact state that leaks today.
    const watchedRef = { current: emptyWatched() }
    const lastTickRef = { current: 0 }
    const depsA = buildDeps(mkInfo('a'), false, video, watchedRef, lastTickRef)

    const { result, rerender } = renderHook(({ deps }: { deps: Deps }) => usePlaybackProgress(deps), {
      initialProps: { deps: depsA },
    })

    // Result A: 300 × 1 s valid ticks earn the auto-favorite.
    for (let t = 1; t <= 300; t++) {
      video.currentTime = t
      result.current.handleTimeUpdate()
    }
    expect(depsA.onAutoFavorite).toHaveBeenCalledTimes(1)

    // Result B opens in the same PlayerModal instance: fresh isFavorite load,
    // cleared favorite mock. Resetting lastTickRef here mirrors
    // resetForNewResult (the hook-level test never passes through
    // PlayerModal.tsx's reset); without it B's first tick yields delta = -299
    // and B would only ever sum 299 s.
    const depsB = buildDeps(mkInfo('b'), false, video, watchedRef, lastTickRef)
    lastTickRef.current = 0
    rerender({ deps: depsB })
    // Never cache handleTimeUpdate across a rerender — re-read it so a stale
    // closure cannot mask the red.
    const handleB = result.current.handleTimeUpdate

    // B's own first 299 seconds must NOT favourite it.
    for (let t = 1; t <= 299; t++) {
      video.currentTime = t
      handleB()
    }
    expect(depsB.onAutoFavorite).not.toHaveBeenCalled()

    // B's 300th valid delta earns it.
    video.currentTime = 300
    handleB()
    expect(depsB.onAutoFavorite).toHaveBeenCalledTimes(1)
    // The test stops at 300 on purpose: with the isFavorite dep still false
    // (no rerender after the flip) the hook keeps re-asserting on later ticks
    // — today's behaviour, unchanged here.
    void favoriteAdd
  })

  it('keeps accumulating within the same result', () => {
    const video = mkVideo()
    const deps = buildDeps(mkInfo('a'), false, video, { current: emptyWatched() }, { current: 0 })
    const { result } = renderHook(({ deps }: { deps: Deps }) => usePlaybackProgress(deps), {
      initialProps: { deps },
    })

    for (let t = 1; t <= 299; t++) {
      video.currentTime = t
      result.current.handleTimeUpdate()
    }
    expect(deps.onAutoFavorite).not.toHaveBeenCalled()

    video.currentTime = 300
    result.current.handleTimeUpdate()
    expect(deps.onAutoFavorite).toHaveBeenCalledTimes(1)
  })

  it('ignores backward and >2 s jumps', () => {
    const video = mkVideo()
    const watchedRef = { current: emptyWatched() }
    const deps = buildDeps(mkInfo('a'), false, video, watchedRef, { current: 0 })
    const { result } = renderHook(({ deps }: { deps: Deps }) => usePlaybackProgress(deps), {
      initialProps: { deps },
    })
    const handle = () => result.current.handleTimeUpdate()

    video.currentTime = 1
    handle() // +1
    video.currentTime = 2
    handle() // +1
    video.currentTime = 1
    handle() // seek back: delta -1, ignored
    video.currentTime = 3
    handle() // delta 2: excluded by the < 2 filter
    video.currentTime = 8
    handle() // delta 5: excluded
    video.currentTime = 8.5
    handle() // +0.5

    expect(watchedRef.current.seconds).toBe(2.5)
    expect(deps.onAutoFavorite).not.toHaveBeenCalled()
  })
})
