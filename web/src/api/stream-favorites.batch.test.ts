import { vi, describe, it, expect, beforeEach } from 'vitest'

const postMock = vi.fn()
const deleteMock = vi.fn()
const patchMock = vi.fn()
vi.mock('./http', () => ({
  api: {
    get: vi.fn(),
    post: (...a: unknown[]) => postMock(...a),
    delete: (...a: unknown[]) => deleteMock(...a),
    patch: (...a: unknown[]) => patchMock(...a),
  },
  withToken: (u: string) => u,
  fetchMediaToken: vi.fn(),
  MAGNET_PREFIX: 'magnet:?xt=urn:btih:',
}))

import { favoriteRemove, favoriteRemoveBatch, favoriteSetFolder, favoriteSetFolderBatch } from './stream-favorites'

describe('favoriteRemoveBatch', () => {
  beforeEach(() => {
    postMock.mockReset()
    postMock.mockResolvedValue({ status: 200, data: { affected: 2, total: 2, failed: [] } })
  })

  it('no-ops without a network call when names is empty', async () => {
    const res = await favoriteRemoveBatch([])
    expect(postMock).not.toHaveBeenCalled()
    expect(res).toEqual({ affected: 0, total: 0, failed: [] })
  })

  it('posts names once to /stream/favorites/batch/remove', async () => {
    const res = await favoriteRemoveBatch(['Alpha', 'Beta'])
    expect(postMock).toHaveBeenCalledTimes(1)
    const [url, body] = postMock.mock.calls[0] as [string, Record<string, unknown>]
    expect(url).toBe('/stream/favorites/batch/remove')
    expect(body).toEqual({ names: ['Alpha', 'Beta'] })
    expect(res.affected).toBe(2)
  })
})

describe('favoriteSetFolderBatch', () => {
  beforeEach(() => {
    postMock.mockReset()
    postMock.mockResolvedValue({ status: 200, data: { affected: 2, total: 2, failed: [] } })
  })

  it('no-ops without a network call when names is empty', async () => {
    const res = await favoriteSetFolderBatch([], 3)
    expect(postMock).not.toHaveBeenCalled()
    expect(res).toEqual({ affected: 0, total: 0, failed: [] })
  })

  it('posts names + folderId once to /stream/favorites/batch/folder', async () => {
    const res = await favoriteSetFolderBatch(['Alpha', 'Beta'], 7)
    expect(postMock).toHaveBeenCalledTimes(1)
    const [url, body] = postMock.mock.calls[0] as [string, Record<string, unknown>]
    expect(url).toBe('/stream/favorites/batch/folder')
    expect(body).toEqual({ names: ['Alpha', 'Beta'], folderId: 7 })
    expect(res.affected).toBe(2)
  })

  it('uses toRoot when folderId is null', async () => {
    await favoriteSetFolderBatch(['Alpha'], null)
    const [, body] = postMock.mock.calls[0] as [string, Record<string, unknown>]
    expect(body).toEqual({ names: ['Alpha'], toRoot: true })
  })
})

describe('the torrent each name was of', () => {
  beforeEach(() => {
    for (const m of [postMock, deleteMock, patchMock]) m.mockReset()
    postMock.mockResolvedValue({ status: 200, data: { affected: 1, total: 1, failed: [] } })
  })

  it('goes with the batch, only for the names asked about and known', async () => {
    const hashes = { Alpha: 'aa', Beta: '', Gamma: 'cc' }
    await favoriteRemoveBatch(['Alpha', 'Beta', 'constructor'], hashes)
    await favoriteSetFolderBatch(['Alpha'], 5, hashes)
    await favoriteSetFolderBatch(['Beta'], null, hashes)
    expect(postMock.mock.calls.map(c => c[1])).toEqual([
      { names: ['Alpha', 'Beta', 'constructor'], hashes: { Alpha: 'aa' } },
      { names: ['Alpha'], folderId: 5, hashes: { Alpha: 'aa' } },
      { names: ['Beta'], toRoot: true },
    ])
  })

  it('goes with a single removal and move', async () => {
    await favoriteRemove('Alpha', 'aa', true)
    await favoriteRemove('Alpha', 'aa')
    await favoriteRemove('Alpha', '', true)
    expect(deleteMock.mock.calls.map(c => c[1])).toEqual([
      { params: { infoHash: 'aa', single: 1 } }, { params: { infoHash: 'aa' } }, { params: {} },
    ])
    await favoriteSetFolder('Alpha', 5, 'aa')
    await favoriteSetFolder('Alpha', null)
    expect(patchMock.mock.calls.map(c => c[1])).toEqual([{ folderId: 5, infoHash: 'aa' }, { toRoot: true }])
  })
})
