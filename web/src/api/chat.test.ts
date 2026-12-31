import { beforeEach, describe, expect, it, vi } from 'vitest'

const postMock = vi.fn()
const getMock = vi.fn()

vi.mock('./http', () => ({
  api: {
    post: (...a: unknown[]) => postMock(...a),
    get: (...a: unknown[]) => getMock(...a),
    delete: vi.fn(),
  },
  withToken: (u: string) => u,
  fetchMediaToken: vi.fn(),
  MAGNET_PREFIX: 'magnet:?xt=urn:btih:',
}))

import { interpretChat } from './chat'
import { searchTorrents } from './client'

describe('interpretChat', () => {
  beforeEach(() => {
    postMock.mockReset()
    postMock.mockResolvedValue({ data: { action: 'unknown', title: '', aliases: [], year: 0, kind: 'unknown', season: 0, episode: 0, resolution: '', audio: '', suggestions: [] } })
  })

  it('sends message without previous when omitted', async () => {
    const ac = new AbortController()
    await interpretChat('tenho Duna 2?', undefined, ac.signal)
    expect(postMock).toHaveBeenCalledWith('/chat/interpret', { message: 'tenho Duna 2?' }, { signal: ac.signal })
  })

  it('sends previous when continuing a conversation', async () => {
    const prev = { action: 'search' as const, title: 'Duna', year: 0, kind: 'movie' as const, season: 0, episode: 0, resolution: '1080p' as const, audio: '' as const }
    await interpretChat('e em 4K?', prev)
    expect(postMock).toHaveBeenCalledWith('/chat/interpret', { message: 'e em 4K?', previous: prev }, { signal: undefined })
  })
})

describe('searchTorrents optional signal', () => {
  beforeEach(() => {
    getMock.mockReset()
    getMock.mockResolvedValue({ data: [] })
  })

  it('passes AbortSignal when provided', async () => {
    const ac = new AbortController()
    await searchTorrents('Duna 2021', ['all'], 'all', undefined, ac.signal)
    expect(getMock).toHaveBeenCalledWith('/search?q=Duna+2021', { signal: ac.signal })
  })

  it('asks for a partial search only when told to', async () => {
    getMock.mockResolvedValue({ data: [] })
    getMock.mockClear()
    await searchTorrents('Duna', ['all'], 'all')
    await searchTorrents('Duna', ['all'], 'all', undefined, undefined, true)
    expect(getMock.mock.calls.map(([url]) => url)).toEqual(['/search?q=Duna', '/search?q=Duna&partial=1'])
  })

  it('keeps single-arg api.get call when signal is omitted', async () => {
    await searchTorrents('Duna', ['all'], 'all')
    expect(getMock).toHaveBeenCalledWith('/search?q=Duna')
  })
})
