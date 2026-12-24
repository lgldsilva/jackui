import { afterEach, describe, it, expect } from 'vitest'
import { cleanup, renderHook } from '@testing-library/react'
import { computeAudioDirectUrl, useAudioDirectUrl } from './useAudioDirectUrl'
import { buildLocalHash, type TorrentInfo } from '../../api/client'

describe('computeAudioDirectUrl', () => {
  const baseInfo: TorrentInfo = {
    infoHash: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
    name: 'album',
    files: [{ index: 0, path: 'song.mp3', size: 100, downloaded: 0, progress: 0, priority: 'normal', isVideo: false }],
    totalSize: 100,
    peers: 0,
    seeders: 0,
    downRate: 0,
    upRate: 0,
    progress: 1,
    primaryFile: 0,
  }

  it('returns empty when info is null', () => {
    expect(computeAudioDirectUrl(null, 0, 'tok', true)).toBe('')
  })

  it('returns empty when selectedFile is negative', () => {
    expect(computeAudioDirectUrl(baseInfo, -1, 'tok', true)).toBe('')
  })

  it('returns empty when media token is missing', () => {
    expect(computeAudioDirectUrl(baseInfo, 0, '', true)).toBe('')
  })

  it('returns empty for a torrent before serverReady (streamAdd still pending)', () => {
    expect(computeAudioDirectUrl(baseInfo, 0, 'tok', false)).toBe('')
  })

  it('returns torrent direct URL once serverReady', () => {
    expect(computeAudioDirectUrl(baseInfo, 0, 'tok', true)).toBe(
      '/api/stream/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/0?token=tok',
    )
  })

  it('serves local files regardless of serverReady (locals never POST)', () => {
    const loc = { mount: 'Downloads', path: 'music/song.m4a' }
    const info: TorrentInfo = {
      ...baseInfo,
      infoHash: buildLocalHash(loc.mount, loc.path),
      files: [{ index: 0, path: loc.path, size: 100, downloaded: 0, progress: 0, priority: 'normal', isVideo: false }],
    }
    expect(computeAudioDirectUrl(info, 0, 'tok', false)).toBe(
      '/api/local/file?mount=Downloads&path=music%2Fsong.m4a&token=tok',
    )
  })

  it('returns empty for malformed local hash', () => {
    const info: TorrentInfo = { ...baseInfo, infoHash: 'local-' }
    expect(computeAudioDirectUrl(info, 0, 'tok', true)).toBe('')
  })
})

// Hook-level coverage (renderHook): computeAudioDirectUrl-only tests never
// render the hook, so dropping `serverReady` from the useMemo deps array would
// leave the audio src '' forever after the add resolves — H2 pins exactly that.
describe('useAudioDirectUrl (hook)', () => {
  afterEach(() => {
    cleanup()
  })

  const hookInfo: TorrentInfo = {
    infoHash: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
    name: 'album',
    files: [{ index: 0, path: 'song.mp3', size: 100, downloaded: 0, progress: 0, priority: 'normal', isVideo: false }],
    totalSize: 100,
    peers: 0,
    seeders: 0,
    downRate: 0,
    upRate: 0,
    progress: 1,
    primaryFile: 0,
  }

  it('H1: returns empty for a torrent before serverReady', () => {
    const { result } = renderHook(() => useAudioDirectUrl(hookInfo, 0, 'tok', false))
    expect(result.current).toBe('')
  })

  it('H2: flips to the torrent URL when ONLY serverReady turns true (guards the deps array)', () => {
    // The SAME info object, file and token across both renders — readiness is
    // the only dep that changes, so a dropped dep keeps the URL stuck at ''.
    const { result, rerender } = renderHook(
      ({ ready }: { ready: boolean }) => useAudioDirectUrl(hookInfo, 0, 'tok', ready),
      { initialProps: { ready: false } },
    )
    expect(result.current).toBe('')
    rerender({ ready: true })
    expect(result.current).toBe('/api/stream/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/0?token=tok')
  })

  it('H3: serves local files regardless of serverReady', () => {
    const loc = { mount: 'Downloads', path: 'music/song.m4a' }
    const info: TorrentInfo = {
      ...hookInfo,
      infoHash: buildLocalHash(loc.mount, loc.path),
      files: [{ index: 0, path: loc.path, size: 100, downloaded: 0, progress: 0, priority: 'normal', isVideo: false }],
    }
    const { result } = renderHook(() => useAudioDirectUrl(info, 0, 'tok', false))
    expect(result.current).toBe('/api/local/file?mount=Downloads&path=music%2Fsong.m4a&token=tok')
  })
})
