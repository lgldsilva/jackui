import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { useVideoFallback } from './useVideoFallback'
import type { TorrentInfo } from '../../api/stream-types'

afterEach(() => { cleanup(); vi.useRealTimers() })

it('respects local Direct Play even when generic HEVC and AC3 classifiers disagree', () => {
  vi.useFakeTimers()
  const setForceH264 = vi.fn()
  const setTranscodeAudio = vi.fn()
  const video = document.createElement('video')
  const info = { infoHash: 'local-test', localPlaybackKind: 'direct' } as TorrentInfo
  const props: Parameters<typeof useVideoFallback>[0] = {
    info, selectedFile: 0, streamURL: '/api/local/file', isTranscoded: false, audioMode: false,
    videoRef: { current: video }, audioAutoRef: { current: false }, bufferRetryRef: { current: 0 },
    setForceH264, setTranscodeAudio, forceH264: false, transcodeAudio: null, burnSubTrack: null,
    burnRoutingActive: false, videoError: false, transcodeFallbackAttempted: false,
    setBurnFailed: vi.fn(), setVideoError: vi.fn(), setLastErrorDiag: vi.fn(), setTranscodeFallbackAttempted: vi.fn(),
    caps: {
      hasNvidia: true, hasVaapi: false, hasQsv: false, preferred: 'h264_nvenc', preferredHevc: '',
      encoders: [], decoders: [], probedAt: '', os: '', ffmpegPath: '', ffmpegVersion: '',
    },
    probe: { videoCodec: 'hevc', needsTranscode: true, subtitles: [],
      audio: [{ index: 0, type: 'audio', codec: 'ac3', default: true }] },
  }
  renderHook(() => useVideoFallback(props))
  act(() => { vi.advanceTimersByTime(21000) })
  expect(setTranscodeAudio).not.toHaveBeenCalled()
  expect(setForceH264).not.toHaveBeenCalled()
})
