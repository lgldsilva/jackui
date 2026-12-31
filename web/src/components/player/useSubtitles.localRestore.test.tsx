import { act, cleanup, fireEvent, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const apiMocks = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
}))

vi.mock('../../api/http', () => ({
  api: { get: apiMocks.get, post: apiMocks.post },
  withToken: (u: string, override?: string) => `${u}${u.includes('?') ? '&' : '?'}token=${override ?? 'tok'}`,
}))

vi.mock('../Toast', () => ({
  useToast: () => ({ notify: vi.fn(), notifyError: vi.fn() }),
}))

import { buildLocalHash } from '../../api/local-base'
import type { TorrentInfo } from '../../api/client'
import { save } from '../../lib/storage'
import { deferred } from '../../lib/deferred.testutil'
import { computeMediaUrls } from './mediaUrls'
import { useSubtitles } from './useSubtitles'

afterEach(cleanup)
beforeEach(() => {
  localStorage.clear()
  apiMocks.get.mockReset()
  apiMocks.post.mockReset().mockResolvedValue({ data: { language: 'unknown', video: 'unknown' } })
})

describe('restoring a saved local sidecar with empty name cache', () => {
  it('rebinds the manual offset when the sidecar URL switches from index to name', async () => {
    const hash = buildLocalHash('Movies', 'ReloadOffset/film.mkv')
    save(`sub.${hash}.0`, { external: null, embedded: null, sidecar: 0, offset: 1.5 })

    const sidecarResp = deferred<{ data: Array<{ name: string; size: number; language: string; format: string; match: number }> }>()
    apiMocks.get.mockImplementation((url: string) => {
      if (url.startsWith('/local/sidecars')) return sidecarResp.promise
      return Promise.resolve({ data: { audio: [], subtitles: [] } })
    })

    const initialTrackEl = document.createElement('track')
    let activeTrackEl = initialTrackEl
    const firstTrack = { mode: '', cues: [{ startTime: 2, endTime: 4 }], addEventListener: vi.fn(), removeEventListener: vi.fn() }
    const tracks = [firstTrack]
    const video = { textTracks: tracks, querySelectorAll: () => [activeTrackEl] } as unknown as HTMLVideoElement
    const videoRef = { current: video }
    const info: TorrentInfo = {
      infoHash: hash,
      name: 'film.mkv',
      totalSize: 100,
      files: [{ index: 0, path: 'ReloadOffset/film.mkv', size: 100, isVideo: true, downloaded: 100, progress: 1, priority: 'normal' }],
      peers: 0,
      seeders: 0,
      downRate: 0,
      upRate: 0,
      progress: 1,
      primaryFile: 0,
    }

    const { result } = renderHook(() => {
      const subs = useSubtitles({
        videoRef,
        info,
        selectedFile: 0,
        serverReady: true,
        privatePlayback: false,
        result: null,
        mediaToken: 'tok',
        setProbe: vi.fn(),
        autoFetchEnabled: false,
      })
      const { subtitleVttURL } = computeMediaUrls({
        ...subs, info, selectedFile: 0, serverReady: true, mediaToken: 'tok',
        transcodeAudio: null, forceH264: false, burnSubTrack: null, burnDefault: false,
        caps: null, authEnabled: true, probe: null,
      })
      return { ...subs, subtitleVttURL }
    })

    // Cache is empty on initial mount: URL falls back to index=0.
    expect(result.current.subtitleVttURL).toContain('index=0')
    expect(result.current.subOffset).toBe(1.5)
    expect(firstTrack.cues[0]).toEqual({ startTime: 3.5, endTime: 5.5 })

    // Listing finishes: cache fills and URL switches to name=..., so VideoPlayerElement remounts <track>.
    activeTrackEl = document.createElement('track')
    const replacementTrack = { mode: '', cues: [] as Array<{ startTime: number; endTime: number }>, addEventListener: vi.fn(), removeEventListener: vi.fn() }
    tracks[0] = replacementTrack

    await act(async () => {
      sidecarResp.resolve({ data: [{ name: 'film.pt.srt', size: 42, language: 'pt', format: 'srt', match: 1 }] })
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    expect(result.current.subtitleVttURL).toContain('name=film.pt.srt')
    expect(result.current.subtitleVttURL).not.toContain('index=0')

    // New cues arrive on the replacement <track> element.
    replacementTrack.cues.push({ startTime: 7, endTime: 9 })
    act(() => { fireEvent.load(activeTrackEl) })

    expect(replacementTrack.cues[0]).toEqual({ startTime: 8.5, endTime: 10.5 })
    expect(replacementTrack.mode).toBe('showing')
  })
})
