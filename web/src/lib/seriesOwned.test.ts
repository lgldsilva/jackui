import { beforeEach, expect, it, vi } from 'vitest'
import { ownedFiles } from './seriesOwned'
import type { SeriesPlan } from './seriesSources'

const { lookup, disk } = vi.hoisted(() => ({ lookup: vi.fn(), disk: vi.fn() }))
vi.mock('../api/downloads', () => ({ lookupDownloads: disk }))
vi.mock('../api/publication', () => ({ lookupPublishedFiles: lookup }))
const a = 'a'.repeat(40)
const plan = { choices: [{ sources: [{ info: { infoHash: a.toUpperCase() } }] }] } as SeriesPlan
const rows = [{ infoHash: 'x', fileIndex: 3 }]
const pub = (index: number, state = 'remote_verified', hash = a) => ({ assetId: `torrent:${hash}:${index}`, state, accountId: 'acc', logicalId: 'tv' })
const refused = (status: number) => ({ isAxiosError: true, response: { status } })
beforeEach(() => {
  vi.resetAllMocks()
  disk.mockResolvedValue(rows)
})

it('adds every Drive upload of the show and sets cancelled ones apart', async () => {
  lookup.mockResolvedValue([pub(0), pub(1, 'staged'), pub(2, 'failed'), { assetId: 'odd', state: 'staged' }])
  const owned = await ownedFiles(plan)
  expect(lookup.mock.calls).toEqual([[[a]]])
  expect(owned.files).toEqual([...rows, { infoHash: a, fileIndex: 0 }, { infoHash: a, fileIndex: 1 }])
  expect(owned.dropped).toEqual([{ infoHash: a, fileIndex: 2, accountId: 'acc', logicalId: 'tv' }])
})
it('asks for many torrents in parts, and for none at all', async () => {
  lookup.mockResolvedValue([])
  const sources = Array.from({ length: 1001 }, (_, i) => ({ info: { infoHash: String(i) } }))
  await ownedFiles({ choices: [{ sources }] } as unknown as SeriesPlan)
  for (const ask of [lookup, disk]) expect(ask.mock.calls.map(([h]) => h.length)).toEqual([1000, 1])
  lookup.mockClear()
  expect((await ownedFiles({ ...plan, choices: [] })).files).toEqual([])
  expect(lookup).not.toHaveBeenCalled()
})
it.each([403, 404])('has nothing on Drive when the feature answers %i', async status => {
  lookup.mockRejectedValue(refused(status))
  expect(await ownedFiles(plan)).toEqual({ files: rows, dropped: [] })
})
it('stops instead of guessing when Drive cannot be read', async () => {
  lookup.mockRejectedValue(refused(500))
  await expect(ownedFiles(plan)).rejects.toBeTruthy()
  lookup.mockResolvedValue([])
  disk.mockRejectedValue(refused(403))
  await expect(ownedFiles(plan)).rejects.toBeTruthy()
})
it('reads more files than a call takes arguments', async () => {
  disk.mockResolvedValue(Array.from({ length: 300_000 }, (_, fileIndex) => ({ infoHash: a, fileIndex })))
  lookup.mockResolvedValue([])
  expect((await ownedFiles(plan)).files).toHaveLength(300_000)
})
