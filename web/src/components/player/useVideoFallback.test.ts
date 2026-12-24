import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { useVideoFallback } from './useVideoFallback'
import type { TorrentInfo } from '../../api/stream-types'

vi.mock('../../lib/diag', () => ({ clientLog: vi.fn() }))

afterEach(() => { cleanup(); vi.useRealTimers() })

function fixture() {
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
  return props
}

it('respects local Direct Play even when generic HEVC and AC3 classifiers disagree', () => {
  vi.useFakeTimers()
  const props = fixture()
  const { setTranscodeAudio, setForceH264 } = props
  renderHook(() => useVideoFallback(props))
  act(() => { vi.advanceTimersByTime(21000) })
  expect(setTranscodeAudio).not.toHaveBeenCalled()
  expect(setForceH264).not.toHaveBeenCalled()
})

it.each([
  { code: 1, expected: 'ignore' },
  { code: 2, expected: 'error' },
  { code: 3, expected: 'convert' },
  { code: 3, expected: 'error', preference: 'direct' as const },
  { code: 3, expected: 'ignore', playbackBlocked: true },
  { code: 3, expected: 'error', transcodeFallbackAttempted: true },
])('handles copied video failure %# without looping', ({ code, expected, ...overrides }) => {
  const props = { ...fixture(), isTranscoded: true, streamURL: '/hls/clip?smart=1', ...overrides }
  Object.defineProperties(props.videoRef.current, {
    currentSrc: { value: props.streamURL },
    error: { value: { code } },
  })
  const { result } = renderHook(() => useVideoFallback(props))
  act(() => result.current.handleVideoError())
  expect(props.setForceH264).toHaveBeenCalledTimes(expected === 'convert' ? 1 : 0)
  if (expected === 'ignore') expect(props.setVideoError).not.toHaveBeenCalled()
  else expect(props.setVideoError).toHaveBeenCalledWith(expected === 'error')
})

it('converts the audio when Direct Play was only a guess', () => {
  const props = fixture()
  props.info = { ...props.info!, localPlaybackGuess: true }
  renderHook(() => useVideoFallback(props))
  expect(props.setTranscodeAudio).toHaveBeenCalledWith(0)
})
