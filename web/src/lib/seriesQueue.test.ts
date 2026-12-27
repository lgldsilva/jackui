import { beforeEach, expect, it, vi } from 'vitest'
import type { SeriesChoice, SeriesSource } from './seriesSources'
import type { DownloadEntry } from '../api/downloads'
import { existingFiles, groupsFor, queueSeries } from './seriesQueue'

const mocks = vi.hoisted(() => ({ post: vi.fn(), add: vi.fn() }))
vi.mock('../api/http', () => ({ api: { post: mocks.post } }))
vi.mock('../api/downloads', async importOriginal => ({
  ...await importOriginal<typeof import('../api/downloads')>(), downloadBatchCreate: mocks.add,
}))
const hash = 'a'.repeat(40)
const source = { info: { infoHash: hash }, result: { title: 'Blue' }, source: 'https://indexer.invalid/dl/item',
  file: { index: 0, size: 5, path: 'S01E01.mkv' } } as SeriesSource
const choice = { sources: [source] } as SeriesChoice
const selected = new Map([[0, 0]])
const groups = groupsFor([choice], selected)
beforeEach(() => vi.resetAllMocks())

it('pins reviewed metadata at confirmation and submits no mutable link or tracker credentials', async () => {
  mocks.post.mockResolvedValue({ data: { infoHash: hash } })
  mocks.add.mockResolvedValue({ created: [{}] })
  const signal = new AbortController().signal
  const result = await queueSeries(groups, signal, vi.fn())
  expect(mocks.post).toHaveBeenCalledWith('/stream/metadata/resolve', { url: source.source, pinHash: hash }, expect.objectContaining({ signal }))
  expect(mocks.add.mock.calls[0][0].magnet).toBe('magnet:?xt=urn:btih:' + hash)
  expect(result.created).toBe(1)
})
it('refuses a changed release and retries an incomplete response', async () => {
  mocks.post.mockResolvedValueOnce({ data: { infoHash: 'other' } })
  const run = () => queueSeries(groups, new AbortController().signal, vi.fn())
  expect((await run()).failures).toEqual(selected)
  expect(mocks.add).not.toHaveBeenCalled()
  mocks.post.mockResolvedValueOnce({ data: { infoHash: hash } })
  mocks.add.mockResolvedValueOnce({ created: [] })
  expect((await run()).failures).toEqual(selected)
})
it('deduplicates file indexes and protects existing automatic or archived entries', () => {
  expect(groupsFor([choice, choice], new Map([[0, 0], [1, 0], [2, 1]]))).toEqual(groups)
  const row = { infoHash: hash, fileIndex: -1, archivedAt: '2020' } as DownloadEntry
  expect(existingFiles([row])(source)).toBe(true)
  expect(existingFiles([{ ...row, fileIndex: 3 }])({ ...source, file: { ...source.file, index: -1 } })).toBe(true)
})
