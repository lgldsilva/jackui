import { afterEach, describe, expect, it, vi } from 'vitest'
import type { TorrentInfo } from './stream-types'
import { api } from './http'
import { streamAdd, streamMetadata } from './stream-core'

const info = (hash: string): TorrentInfo => ({
  infoHash: hash,
  name: 'Movie',
  totalSize: 1,
  files: [{ index: 0, path: 'a.mkv', size: 1, isVideo: true, downloaded: 0, progress: 0, priority: 'none' }],
  peers: 0,
  seeders: 0,
  downRate: 0,
  upRate: 0,
  progress: 0,
  primaryFile: 0,
})

afterEach(() => { vi.restoreAllMocks() })

describe('streamMetadata cancellation', () => {
  it('does not fetch or cache when the signal is already aborted', async () => {
    const hash = 'e'.repeat(40)
    const getSpy = vi.spyOn(api, 'get').mockResolvedValue({ status: 200, data: info(hash) } as never)
    const controller = new AbortController()
    controller.abort()
    await expect(streamMetadata(hash, false, controller.signal)).resolves.toBeNull()
    expect(getSpy).not.toHaveBeenCalled()
    getSpy.mockResolvedValue({ status: 404, data: {} } as never)
    await expect(streamMetadata(hash)).resolves.toBeNull()
    expect(getSpy).toHaveBeenCalledTimes(1)
  })

  it('does not feed metadataPeekCache when aborted while the request is in flight', async () => {
    const hash = 'f'.repeat(40)
    let finish!: (value: { status: number; data: unknown }) => void
    const getSpy = vi.spyOn(api, 'get').mockImplementation(
      () => new Promise((resolve) => { finish = resolve as typeof finish }) as never,
    )
    const controller = new AbortController()
    const pending = streamMetadata(hash, false, controller.signal)
    controller.abort()
    finish({ status: 200, data: info(hash) })
    await expect(pending).resolves.toBeNull()
    getSpy.mockResolvedValue({ status: 404, data: {} } as never)
    await expect(streamMetadata(hash)).resolves.toBeNull()
    expect(getSpy).toHaveBeenCalledTimes(2)
  })
})

describe('streamMetadata failure cancellation', () => {
  it('does not cache a failure when the request was aborted', async () => {
    const hash = '9'.repeat(40)
    const getSpy = vi.spyOn(api, 'get').mockImplementation((_url, config) => {
      if (!config?.signal) return Promise.resolve({ status: 404, data: {} }) as never
      const signal = config.signal as AbortSignal
      return new Promise((_resolve, reject) => {
        signal.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')))
      }) as never
    })
    const controller = new AbortController()
    const pending = streamMetadata(hash, false, controller.signal)
    controller.abort()
    await expect(pending).resolves.toBeNull()
    getSpy.mockResolvedValue({ status: 404, data: {} } as never)
    await expect(streamMetadata(hash)).resolves.toBeNull()
    expect(getSpy).toHaveBeenCalledTimes(2)
  })
})

describe('streamAdd signal', () => {
  it('forwards the AbortSignal to /stream/add', async () => {
    const hash = '8'.repeat(40)
    const postSpy = vi.spyOn(api, 'post').mockResolvedValue({ data: info(hash) } as never)
    const controller = new AbortController()
    await streamAdd('http://jackett/x', 'video', undefined, false, controller.signal)
    expect(postSpy).toHaveBeenCalledWith(
      '/stream/add',
      { magnet: 'http://jackett/x', kind: 'video' },
      { signal: controller.signal },
    )
  })
})
