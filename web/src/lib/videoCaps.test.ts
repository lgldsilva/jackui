import { afterEach, expect, it, vi } from 'vitest'
import { refineProbe, videoCapsParam } from './videoCaps'

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals() })

it('only advertises codecs the browser recognizes with high confidence', () => {
  vi.spyOn(HTMLMediaElement.prototype, 'canPlayType').mockImplementation(type => type.includes('hvc1') ? 'probably' : 'maybe')
  expect(videoCapsParam()).toBe('hevc')
})

it('refines a nominally compatible HEVC stream with the actual stream parameters', async () => {
  const decodingInfo = vi.fn().mockResolvedValue({ supported: false })
  vi.stubGlobal('navigator', { mediaCapabilities: { decodingInfo } })
  const probe = {
    audio: [], subtitles: [], videoWidth: 1920, videoHeight: 1080, videoCodec: 'hevc', container: 'mp4',
    videoLevel: 120, videoProfile: 'Main', videoFrameRate: 30, videoBitrate: 6000000,
  }
  expect(await refineProbe(probe)).toMatchObject({ playMethod: 'transcode', reason: 'decoder' })
  expect(decodingInfo).toHaveBeenCalledWith({ type: 'file', video: {
    width: 1920, height: 1080, framerate: 30, bitrate: 6000000, contentType: 'video/mp4; codecs="hvc1.1.6.L120.B0"',
  } })
  decodingInfo.mockRejectedValue(new TypeError())
  expect(await refineProbe(probe)).toBe(probe)
  const incomplete = { ...probe, videoBitrate: 0 }
  expect(await refineProbe(incomplete)).toBe(incomplete)
  expect(decodingInfo).toHaveBeenCalledTimes(2)
})

it.each([['yuv420p10le', '10'], ['yuv420p', '08']])('checks AV1 depth for %s without forcing a supported file through HLS', async (videoPixelFormat, depth) => {
  const decodingInfo = vi.fn().mockResolvedValue({ supported: true })
  vi.stubGlobal('navigator', { mediaCapabilities: { decodingInfo } })
  const probe = {
    audio: [], subtitles: [], videoWidth: 1280, videoHeight: 720, videoCodec: 'av1', container: 'webm',
    videoLevel: 5, videoProfile: 'Main', videoFrameRate: 24, videoBitrate: 1000000, videoPixelFormat,
  }
  expect(await refineProbe(probe)).toBe(probe)
  expect(decodingInfo.mock.calls[0][0].video.contentType).toBe(`video/webm; codecs="av01.0.05M.${depth}"`)
})
