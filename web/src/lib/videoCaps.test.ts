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
