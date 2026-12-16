import { afterEach, expect, it, vi } from 'vitest'
import { api } from './http'
import { buildLocalHash } from './local-base'
import { streamProbe } from './stream-probe'

vi.mock('./http', () => ({ api: { get: vi.fn() } }))
afterEach(() => { vi.restoreAllMocks() })

it('sends supported codecs on torrent probes and keeps the library path scoped to its mount', async () => {
  const get = vi.mocked(api.get)
  const data = { videoCodec: 'h264', audio: [], subtitles: [], needsTranscode: false }
  get.mockResolvedValue({ data })
  vi.spyOn(HTMLMediaElement.prototype, 'canPlayType').mockImplementation(type =>
    type.includes('hvc1') || type.includes('av01') ? 'probably' : '')
  expect(await streamProbe('abc', 2)).toBe(data)
  expect(get).toHaveBeenCalledWith('/stream/probe/abc/2?caps=hevc%2Cav1')
  expect(await streamProbe(buildLocalHash('films', 'one & two.mp4'), 0)).toBe(data)
  const url = new URL(get.mock.calls[1][0], 'https://example.test')
  expect(url.pathname).toBe('/local/probe')
  expect(url.searchParams.get('path')).toBe('one & two.mp4')
  expect(url.searchParams.get('mount')).toBe('films')
})
