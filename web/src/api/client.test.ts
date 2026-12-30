import { vi, describe, it, expect, beforeEach, afterEach } from 'vitest'

// Mock the HTTP core so client.ts (and the domain modules it barrels) get a
// fake axios instance. `get` drives the local-file flow; `post` the download
// queue flow.
const getMock = vi.fn()
const postMock = vi.fn()
vi.mock('./http', () => ({
  api: { get: (...a: unknown[]) => getMock(...a), post: (...a: unknown[]) => postMock(...a), delete: vi.fn() },
  withToken: (u: string) => u,
  privately: () => undefined,
  fetchMediaToken: vi.fn(),
  MAGNET_PREFIX: 'magnet:?xt=urn:btih:',
}))

import { getHealth, streamInfo, streamAdd, resolveTorrentInfo, buildLocalHash, queueAllTorrentFiles, WHOLE_TORRENT_FILE_INDEX, type TorrentInfo } from './client'

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('streamAdd for local pseudo-magnet', () => {
  beforeEach(() => {
    getMock.mockReset()
    postMock.mockReset()
    getMock.mockImplementation((url: string) => {
      if (url.startsWith('/local/play')) {
        return Promise.resolve({ status: 200, data: { kind: 'direct', url: '/api/local/stream/x' } })
      }
      return Promise.resolve({ status: 404, data: {} })
    })
  })

  it('does not POST /stream/add when btih is a local- pseudo-hash', async () => {
    const hash = buildLocalHash('Downloads', 'externalDisk/foo.mpeg')
    const magnet = `magnet:?xt=urn:btih:${hash}`
    const info = await streamAdd(magnet)
    expect(info.infoHash).toBe(hash)
    expect(postMock).not.toHaveBeenCalled()
    expect(getMock.mock.calls.some(([u]) => String(u).startsWith('/local/play'))).toBe(true)
  })
})

// A favorite saved on another node keeps that node's Jackett .torrent link;
// the hash lets the server fall back to a bare-hash magnet when the fetch fails.
describe('streamAdd info_hash hint', () => {
  const HASH = '4731075e3b9da69d934513db47e767c940ac3872'
  beforeEach(() => {
    postMock.mockReset()
    postMock.mockResolvedValue({ data: { infoHash: HASH } })
  })

  it('sends a valid 40-hex infoHash alongside a .torrent URL', async () => {
    await streamAdd('http://jackett:9117/dl/x', 'video', HASH.toUpperCase())
    expect(postMock).toHaveBeenCalledWith('/stream/add', {
      magnet: 'http://jackett:9117/dl/x', kind: 'video', infoHash: HASH.toUpperCase(),
    }, undefined)
  })

  it('omits a missing or malformed infoHash (body unchanged for old callers)', async () => {
    await streamAdd('http://jackett:9117/dl/x')
    await streamAdd('http://jackett:9117/dl/x', undefined, 'local-abc')
    expect(postMock.mock.calls.map(c => c[1])).toEqual([
      { magnet: 'http://jackett:9117/dl/x' },
      { magnet: 'http://jackett:9117/dl/x' },
    ])
  })

  it('resolveTorrentInfo forwards the hash when the metadata cache misses', async () => {
    getMock.mockReset()
    getMock.mockResolvedValue({ status: 404, data: {} })
    const miss = 'c'.repeat(40) // fresh hash: not in the peek cache
    await resolveTorrentInfo('http://jackett:9117/dl/y', miss)
    expect(postMock).toHaveBeenCalledWith('/stream/add', { magnet: 'http://jackett:9117/dl/y', infoHash: miss }, undefined)
  })
})

describe('getHealth', () => {
  it('preserves a degraded readiness response for the Home banner', async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      status: 503,
      json: async () => ({ status: 'degraded', db: 'ok', streamer: 'down', time: 'now' }),
    })
    vi.stubGlobal('fetch', fetchMock)

    await expect(getHealth()).resolves.toEqual({
      status: 'degraded', db: 'ok', streamer: 'down', time: 'now', httpStatus: 503,
    })
    expect(fetchMock).toHaveBeenCalledWith('/healthz', { headers: { Accept: 'application/json' } })
  })
})

describe('streamInfo for local files', () => {
  beforeEach(() => {
    getMock.mockReset()
    getMock.mockImplementation((url: string) => {
      if (url.startsWith('/local/play')) {
        return Promise.resolve({ status: 200, data: { kind: 'hls', url: '/api/local/hls/index.m3u8?mount=M&path=p' } })
      }
      if (url.startsWith('/local/transfer-status')) {
        return Promise.resolve({
          status: 200,
          data: { bytesRead: 5_000_000, ratePerSec: 1_048_576, size: 10_000_000, active: true, stalled: false },
        })
      }
      return Promise.resolve({ status: 404, data: {} })
    })
  })

  it('maps transfer-status onto downRate / totalSize / progress', async () => {
    const hash = buildLocalHash('Movies', 'film/movie.mkv')

    // First call resolves the playable URL (caches it) via /local/play.
    await streamInfo(hash)
    // Second call takes the cheap transfer-status path and maps throughput.
    const info = await streamInfo(hash)

    expect(info.localPlaybackKind).toBe('hls')
    expect(info.downRate).toBe(1_048_576)
    expect(info.totalSize).toBe(10_000_000)
    expect(info.progress).toBeCloseTo(0.5, 5)
    expect(info.files[0].downloaded).toBe(5_000_000)
    expect(info.stalled).toBe(false)
    // The poll path must NOT re-run ffprobe via /local/play on every tick.
    const playCalls = getMock.mock.calls.filter(([u]) => String(u).startsWith('/local/play'))
    expect(playCalls).toHaveLength(1)
  })

  it('reports stalled when no bytes flow and rate is zero', async () => {
    const hash = buildLocalHash('Drive', 'slow.mkv')
    await streamInfo(hash) // prime the URL cache

    getMock.mockImplementation((url: string) => {
      if (url.startsWith('/local/transfer-status')) {
        return Promise.resolve({ status: 200, data: { bytesRead: 1024, ratePerSec: 0, size: 999999, active: false, stalled: true } })
      }
      return Promise.resolve({ status: 200, data: { kind: 'hls', url: '/x' } })
    })

    const info = await streamInfo(hash)
    expect(info.downRate).toBe(0)
    expect(info.stalled).toBe(true)
  })
})

describe('queueAllTorrentFiles', () => {
  beforeEach(() => {
    postMock.mockReset()
    postMock.mockResolvedValue({ status: 200, data: { id: 7, status: 'queued' } })
  })

  it('queues the WHOLE torrent as ONE request with the sentinel fileIndex', async () => {
    // 5699 files — the old version did 5699 POSTs (1 per file) and
    // blew up the browser; now it must be exactly ONE call.
    const files = Array.from({ length: 5699 }, (_, i) => ({
      index: i, path: `dir/f${i}.bin`, size: 1000, isVideo: false,
    }))
    const info = {
      infoHash: 'abc123', name: 'Big', files, totalSize: 5_699_000,
    } as unknown as TorrentInfo

    const entry = await queueAllTorrentFiles(info, 'magnet:?xt=urn:btih:abc123', 'Big', 'trk', 'cat')

    expect(postMock).toHaveBeenCalledTimes(1)
    const [url, body] = postMock.mock.calls[0] as [string, Record<string, unknown>]
    expect(url).toBe('/downloads')
    expect(body.fileIndex).toBe(WHOLE_TORRENT_FILE_INDEX)
    expect(body.infoHash).toBe('abc123')
    expect(body.fileSize).toBe(5_699_000)
    expect(body.tracker).toBe('trk')
    expect(body.category).toBe('cat')
    expect(entry.id).toBe(7)
  })

  it('propagates a rejected create (no allSettled swallowing)', async () => {
    postMock.mockRejectedValue(new Error('boom'))
    const info = { infoHash: 'x', name: 'N', files: [], totalSize: 0 } as unknown as TorrentInfo
    await expect(queueAllTorrentFiles(info, 'magnet:?xt=urn:btih:x', 'N')).rejects.toThrow('boom')
  })
})
