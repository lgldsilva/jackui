import { beforeEach, expect, it, vi } from 'vitest'
import type { DownloadEntry } from '../api/downloads'
import { ownedFiles } from './seriesOwned'
import type { SeriesPlan } from './seriesSources'

const m = vi.hoisted(() => ({ packs: vi.fn(), files: vi.fn(), single: vi.fn() }))
vi.mock('../api/publication', () => ({ listPublicationPacks: m.packs, listPackPublications: m.files, listPublications: m.single }))
const a = 'a'.repeat(40)
const plan = { choices: [{ sources: [{ info: { infoHash: a.toUpperCase() } }] }] } as SeriesPlan
const rows = [{ infoHash: 'x', fileIndex: 3 }] as DownloadEntry[]
const pub = (index: number, state = 'remote_verified', hash = a) => ({ assetId: `torrent:${hash}:${index}`, state })
const refused = (status: number) => ({ isAxiosError: true, response: { status } })
beforeEach(() => {
  vi.resetAllMocks()
  m.packs.mockResolvedValue([])
  m.single.mockResolvedValue([])
})

it('adds every Drive upload of the show, page by page, and sets cancelled ones apart', async () => {
  m.packs.mockResolvedValue([{ infoHash: a }, { infoHash: 'f'.repeat(40) }])
  m.files.mockResolvedValueOnce(Array.from({ length: 200 }, (_, i) => pub(i))).mockResolvedValueOnce([pub(200, 'failed'), { assetId: 'odd', state: 'staged' }])
  m.single.mockResolvedValue([{ ...pub(0, 'staged', 'b'.repeat(40)), archivedAt: '2026' }])
  const owned = await ownedFiles(plan, rows)
  expect(m.files.mock.calls.map(c => c[2])).toEqual([0, 200])
  expect(owned.files).toHaveLength(202)
  expect(owned.dropped).toEqual([{ infoHash: a, fileIndex: 200 }])
})
it.each([403, 404])('has nothing on Drive when the feature answers %i', async status => {
  m.single.mockRejectedValue(refused(status))
  expect(await ownedFiles(plan, rows)).toEqual({ files: rows, dropped: [] })
})
it('stops instead of guessing when Drive cannot be read, and asks nothing for an empty plan', async () => {
  m.single.mockRejectedValue(refused(500))
  await expect(ownedFiles(plan, rows)).rejects.toBeTruthy()
  m.single.mockClear()
  expect((await ownedFiles({ ...plan, choices: [] }, rows)).files).toEqual(rows)
  expect(m.single).not.toHaveBeenCalled()
})
