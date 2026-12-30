import { beforeEach, expect, it, vi } from 'vitest'
import type { SeriesChoice, SeriesSource } from './seriesSources'
import type { DownloadEntry } from '../api/downloads'
import type { SeriesCatalog } from '../api/tmdb'
import { DEFAULT_OPTIONS, type SeriesOptions } from './seriesOptions'
import { covers } from './seriesOwned'
import { applyRelease, groupsFor, initialSelection, queueSeries, releaseSpreads, type SeriesJob } from './seriesQueue'

const mocks = vi.hoisted(() => ({ post: vi.fn(), add: vi.fn() }))
vi.mock('../api/http', () => ({ api: { post: mocks.post } }))
vi.mock('../api/downloads', async importOriginal => ({
  ...await importOriginal<typeof import('../api/downloads')>(), downloadBatchCreate: mocks.add,
}))
const hash = 'a'.repeat(40)
const source = { info: { infoHash: hash }, result: { title: 'Blue' }, source: 'https://indexer.invalid/dl/item',
  file: { index: 0, size: 5, path: 'S01E01.mkv' } } as SeriesSource
const episode = { season: 1, episode: 1, name: '', airDate: '' }
const choice: SeriesChoice = { episode, sources: [source] }
const catalog = { id: 7, title: 'Blue', year: 2024 } as SeriesCatalog
const selected = new Map([[0, 0]])
const groups = groupsFor([choice], selected)
const job = (options: Partial<SeriesOptions> = {}, more: Partial<SeriesJob> = {}): SeriesJob =>
  ({ catalog, groups, options: { ...DEFAULT_OPTIONS, ...options }, folders: new Map(), dropped: [], ...more })
const send = (j = job()) => queueSeries(j, new AbortController().signal, vi.fn())
beforeEach(() => vi.resetAllMocks())

it('pins reviewed metadata at confirmation and submits no mutable link or tracker credentials', async () => {
  mocks.post.mockResolvedValue({ data: { infoHash: hash } })
  mocks.add.mockResolvedValue({ created: [{}] })
  const signal = new AbortController().signal
  const result = await queueSeries(job(), signal, vi.fn())
  expect(mocks.post).toHaveBeenCalledWith('/stream/metadata/resolve', { url: source.source, pinHash: hash }, expect.objectContaining({ signal }))
  expect(mocks.add.mock.calls[0][0].magnet).toBe('magnet:?xt=urn:btih:' + hash)
  expect(result.created).toBe(1)
})
it('refuses a changed release and retries an incomplete response', async () => {
  mocks.post.mockResolvedValueOnce({ data: { infoHash: 'other' } })
  const run = () => send()
  expect((await run()).failures).toEqual(selected)
  expect(mocks.add).not.toHaveBeenCalled()
  mocks.post.mockResolvedValueOnce({ data: { infoHash: hash } })
  mocks.add.mockResolvedValueOnce({ created: [] })
  expect((await run()).failures).toEqual(selected)
})
it('deduplicates file indexes and protects existing automatic or archived entries', () => {
  expect(groupsFor([choice, choice], new Map([[0, 0], [1, 0], [2, 1]]))).toEqual(groups)
  const row = { infoHash: hash, fileIndex: -1, archivedAt: '2020' } as DownloadEntry
  expect(covers([row])(source)).toBe(true)
  expect(covers([{ ...row, fileIndex: 3 }])({ ...source, file: { ...source.file, index: -1 } })).toBe(true)
})

function torrent(letter: string, season: number, number: number): SeriesChoice {
  const infoHash = letter.repeat(40)
  return { episode: { season, episode: number, name: '', airDate: '' }, sources: [{
    info: { infoHash }, result: { title: letter }, source: 'magnet:?xt=urn:btih:' + infoHash,
    file: { index: number, size: 5, path: 'x' } } as SeriesSource] }
}
const show = [torrent('a', 1, 1), torrent('a', 1, 2), torrent('b', 1, 3), torrent('b', 2, 1), torrent('c', 2, 2)]
const dest = { ...DEFAULT_OPTIONS.dest, destBase: '/media', destSubdir: 'TV' }

it('sends episodes in order, however they were ticked, each behind the ones before it', async () => {
  mocks.add.mockImplementation(p => Promise.resolve({ created: p.files, optionsIgnored: p.name === 'b' }))
  const ticked = groupsFor(show, new Map([[4, 0], [3, 0], [1, 0], [0, 0], [2, 0]]))
  const report = await send(job({ start: 'top', priority: 'high', seedAfter: true, dest }, { groups: ticked }))
  const calls = mocks.add.mock.calls.map(([p]) => p)
  expect(calls.map(p => p.name)).toEqual(['a', 'b', 'c'])
  // b was there already and kept its place: c does not wait behind it.
  expect(calls.map(p => p.queueTopAfter)).toEqual([undefined, ['a'.repeat(40)], ['a'.repeat(40)]])
  expect(calls[0]).toMatchObject({ queueTop: true, priority: 'high', seedAfter: true, onlyNew: true })
  // A torrent with two seasons lands whole in one folder: the show's.
  expect(calls.map(p => p.destSubdir)).toEqual(['TV/Blue (2024)/Season 01', 'TV/Blue (2024)', 'TV/Blue (2024)/Season 02'])
  expect(report).toMatchObject({ created: 5, kept: 1 })
})
it.each([400, 403, 503])('gives each failed episode a safe reason for status %i', async status => {
  mocks.add.mockRejectedValue({ isAxiosError: true, response: { status, data: { error: 'invalid destination: /private' } } })
  const report = await send(job({ dest }, { groups: groupsFor(show, new Map([[0, 0], [1, 0]])) }))
  expect(report.reasons.size).toBe(2)
  expect(report.reasons.get(0)).toBeTruthy()
  expect(report.reasons.get(1)).toBe(report.reasons.get(0))
  expect(report.reasons.get(0)).not.toContain('/private')
  expect(!!report.rejectedDest).toBe(status !== 503)
})

it('does not ask for a different destination when downloads themselves are forbidden', async () => {
  mocks.add.mockRejectedValue({ isAxiosError: true, response: { status: 403, data: { error: 'permission denied' } } })
  const report = await send(job({}, { groups: groupsFor(show, selected) }))
  expect(report.rejectedDest).toBeUndefined()
  expect(report.reasons.get(0)).toBeTruthy()
})

it('does not mistake refused source metadata for a destination error', async () => {
  mocks.post.mockRejectedValueOnce({ isAxiosError: true, response: { status: 403, data: { error: 'source refused' } } })
  const report = await send()
  expect(report.rejectedDest).toBeUndefined()
  expect(report.reasons.get(0)).toBeTruthy()
  expect(mocks.add).not.toHaveBeenCalled()
})

it('puts a retried episode behind the earlier ones only', async () => {
  mocks.add.mockImplementation(p => p.name === 'b' ? Promise.reject(new Error()) : Promise.resolve({ created: p.files }))
  const all = groupsFor(show, new Map(show.map((_, i) => [i, 0])))
  const first = await send(job({ start: 'top' }, { groups: all }))
  mocks.add.mockReset()
  mocks.add.mockImplementation(p => Promise.resolve({ created: p.files }))
  const retry = await send(job({ start: 'top' }, { groups: groupsFor(show, first.failures), last: first }))
  expect(mocks.add.mock.calls.map(([p]) => [p.name, p.queueTopAfter])).toEqual([['b', ['a'.repeat(40)]]])
  expect(retry.sent.size).toBe(3)
})
it.each([
  ['lost', () => Promise.reject({ isAxiosError: true })], ['incomplete', () => Promise.resolve({ created: [] })],
])('keeps the order when an answer is %s', async (_, answer) => {
  mocks.add.mockImplementationOnce(answer).mockImplementation(p => Promise.resolve({ created: p.files }))
  const report = await send(job({ start: 'top' }, { groups: groupsFor(show, new Map([[0, 0], [2, 0]])) }))
  expect(mocks.add.mock.calls[1][0].queueTopAfter).toEqual(['a'.repeat(40)])
  expect([...report.failures.keys()]).toEqual([0])
})
it.each([['now', undefined, undefined], ['paused', true, undefined], ['top', undefined, true]] as const)('starts %s', async (start, paused, queueTop) => {
  mocks.add.mockResolvedValue({ created: [{}] })
  await send(job({ start }, { groups: [groupsFor(show, new Map([[4, 0]]))[0]] }))
  const sent = mocks.add.mock.calls[0][0]
  expect([sent.paused, sent.queueTop, sent.priority, sent.destBase, sent.destSubdir, sent.seedAfter]).toEqual([paused, queueTop, undefined, undefined, undefined, undefined])
})
it('asks which folder to use when the torrent has several, then sends the choice', async () => {
  const folders = [{ destBase: '/media', destSubdir: 'a' }, { destBase: '', destSubdir: '' }]
  mocks.add.mockRejectedValueOnce({ isAxiosError: true, response: { status: 409, data: { destinations: folders } } })
  const one = [groupsFor(show, new Map([[4, 0]]))[0]]
  const report = await send(job({ dest }, { groups: one }))
  const hash = 'c'.repeat(40)
  expect(report.conflicts).toEqual([{ hash, title: 'c', folders }])
  expect(report.failures.size).toBe(1)
  mocks.add.mockResolvedValueOnce({ created: [{}] })
  await send(job({ dest }, { groups: one, folders: new Map([[hash, folders[1]]]) }))
  expect(mocks.add.mock.calls[1][0]).toMatchObject({ ...folders[1], destChosen: true })
  mocks.add.mockRejectedValueOnce({ isAxiosError: true, response: { status: 409, data: {} } })
  expect((await send(job({}, { groups: one }))).conflicts).toEqual([])
})
it('leaves out what is owned, and what was cancelled unless asked', () => {
  const owned = { files: [{ infoHash: 'A'.repeat(40), fileIndex: 1 }], dropped: [{ infoHash: 'c'.repeat(40), fileIndex: 2, accountId: 'acc', logicalId: 'tv' }] }
  expect([...initialSelection(show, owned).keys()]).toEqual([1, 2, 3])
  expect([...initialSelection(show, owned, true).keys()]).toEqual([1, 2, 3, 4])
})

const hashOf = (tag: string) => tag.padEnd(40, '0')
// One episode and the files it has in each release: the pack "a" and singles.
function filmed(season: number, number: number, ...releases: readonly [tag: string, index: number][]): SeriesChoice {
  return { episode: { season, episode: number, name: '', airDate: '' }, sources: releases.map(([tag, index]) => ({
    info: { infoHash: hashOf(tag) }, result: { title: tag }, source: 'magnet:?xt=urn:btih:' + hashOf(tag),
    file: { index, size: 5, path: `${tag}-${index}.mkv` } } as SeriesSource)) }
}
const all = (choices: readonly SeriesChoice[]) => new Map(choices.map((_, i) => [i, 0] as const))
// Ten episodes, nine in the pack: E01 is the only one on it at first.
const ten = [filmed(1, 1, ['a', 1]), ...Array.from({ length: 8 }, (_, i) => filmed(1, i + 2, [`s${i + 2}`, 1], ['a', i + 2])), filmed(1, 10, ['s10', 1])]

it('applies a release to the other ticked episodes of its season that have a file in it', () => {
  expect(releaseSpreads(ten, all(ten)).get(0)).toEqual({ changes: 8, keeps: 1 })
  expect([...applyRelease(ten, all(ten), 0)]).toEqual([[0, 0], ...Array.from({ length: 8 }, (_, i) => [i + 1, 1]), [9, 0]])
  // Once on it, there is nothing left to apply: no button, same selection.
  const applied = applyRelease(ten, all(ten), 0)
  expect(releaseSpreads(ten, applied).size).toBe(0)
  expect(applyRelease(ten, applied, 0)).toEqual(applied)
})
it('finds the file whatever the order the sources are listed in', () => {
  const choices = [filmed(1, 1, ['b', 1], ['a', 1]), filmed(1, 2, ['a', 2], ['b', 2]), filmed(1, 3, ['c', 3], ['a', 3], ['b', 3])]
  expect(releaseSpreads(choices, new Map([[0, 1], [1, 1], [2, 0]])).get(0)).toEqual({ changes: 2, keeps: 0 })
  expect([...applyRelease(choices, new Map([[0, 1], [1, 1], [2, 0]]), 0)]).toEqual([[0, 1], [1, 0], [2, 1]])
})
it('leaves unticked episodes and other seasons alone, and does not count an episode already on the release', () => {
  const choices = [filmed(1, 1, ['a', 1]), filmed(1, 2, ['a', 2]), filmed(1, 3, ['b', 1], ['a', 3]), filmed(2, 1, ['a', 4]), filmed(2, 2, ['c', 1], ['a', 5])]
  const selected = new Map([[0, 0], [2, 0], [3, 0], [4, 0]])
  // E02 is compatible but unticked: neither changed nor counted.
  expect(releaseSpreads(choices, selected).get(0)).toEqual({ changes: 1, keeps: 0 })
  expect([...applyRelease(choices, selected, 0)]).toEqual([[0, 0], [2, 1], [3, 0], [4, 0]])
  // From season 2 the same pack reaches season 2 only.
  expect(releaseSpreads(choices, selected).get(3)).toEqual({ changes: 1, keeps: 0 })
  expect([...applyRelease(choices, selected, 3)]).toEqual([[0, 0], [2, 0], [3, 0], [4, 1]])
})
it('needs an identified file: an automatic source is neither a target nor a release to spread', () => {
  const automatic = (tag: string) => ({ ...filmed(1, 2, [tag, 1]).sources[0], file: { index: -1, size: 5, path: '' } }) as SeriesSource
  const choices = [filmed(1, 1, ['a', 1]), { ...filmed(1, 2), sources: [automatic('a')] }, filmed(1, 3, ['b', 1], ['a', 3]),
    { ...filmed(1, 4), sources: [automatic('d')] }]
  const selected = new Map([[0, 0], [1, 0], [2, 0], [3, 0]])
  expect(releaseSpreads(choices, selected).get(0)).toEqual({ changes: 1, keeps: 2 })
  expect([...applyRelease(choices, selected, 0)]).toEqual([[0, 0], [1, 0], [2, 1], [3, 0]])
  // An automatic file names no file of a torrent: nothing follows from it.
  for (const index of [1, 3]) {
    expect(releaseSpreads(choices, selected).get(index)).toBeUndefined()
    expect(applyRelease(choices, selected, index)).toEqual(selected)
  }
})
it('ignores incomplete file indices and missing torrent identities', () => {
  const choices = [filmed(1, 1, ['a', 0]), filmed(1, 2, ['b', 0], ['a', Number.NaN]), filmed(1, 3, ['a', 2])]
  Reflect.deleteProperty(choices[2].sources[0].info, 'infoHash')
  expect(applyRelease(choices, all(choices), 0)).toEqual(all(choices))
  expect(releaseSpreads(choices, all(choices)).size).toBe(0)
})
it('matches the torrent whatever the case of its hash, but never without one', () => {
  const upper = (c: SeriesChoice): SeriesChoice => ({ ...c, sources: c.sources.map(s => ({ ...s, info: { ...s.info, infoHash: s.info.infoHash.toUpperCase() } })) })
  const choices = [filmed(1, 1, ['a', 1]), upper(filmed(1, 2, ['b', 1], ['a', 2]))]
  expect(releaseSpreads(choices, all(choices)).get(0)).toEqual({ changes: 1, keeps: 0 })
  const blind = (c: SeriesChoice): SeriesChoice => ({ ...c, sources: c.sources.map(s => ({ ...s, info: { ...s.info, infoHash: '' } })) })
  const unknown = [filmed(1, 1, ['a', 1]), blind(filmed(1, 2, ['b', 1])), blind(filmed(1, 3, ['c', 1]))]
  expect(releaseSpreads(unknown, all(unknown)).size).toBe(0)
  expect(applyRelease(unknown, all(unknown), 1)).toEqual(all(unknown))
})
it('answers nothing for an empty selection, an index without a source or an option that is not there', () => {
  expect(releaseSpreads(ten, new Map()).size).toBe(0)
  expect(applyRelease(ten, new Map(), 0).size).toBe(0)
  expect(releaseSpreads([], new Map([[0, 0]])).size).toBe(0)
  expect(applyRelease([], new Map([[0, 0]]), 0)).toEqual(new Map([[0, 0]]))
  // An index the plan does not have is neither changed nor counted.
  const sparse = new Map([[0, 0], [1, 0], [42, 0]])
  expect(releaseSpreads(ten, sparse).get(0)).toEqual({ changes: 1, keeps: 0 })
  expect([...applyRelease(ten, sparse, 0)]).toEqual([[0, 0], [1, 1], [42, 0]])
  // A choice without that option, or without any source.
  expect(releaseSpreads(ten, new Map([[0, 9]])).size).toBe(0)
  const bare = [{ ...ten[0], sources: [] }, ten[1]]
  expect(releaseSpreads(bare, new Map([[0, 0], [1, 0]])).size).toBe(0)
  expect(applyRelease(bare, new Map([[0, 0], [1, 0]]), 0)).toEqual(new Map([[0, 0], [1, 0]]))
})
it('sends an applied release as one torrent, leaving owned files out of it', async () => {
  mocks.add.mockImplementation(p => Promise.resolve({ created: p.files }))
  // E09 is already there from that very torrent: never selected, so never applied.
  const selected = initialSelection(ten, { files: [{ infoHash: hashOf('a'), fileIndex: 9 }], dropped: [] })
  expect([...selected.keys()]).toEqual([0, 1, 2, 3, 4, 5, 6, 7, 9])
  const applied = applyRelease(ten, selected, 0)
  expect(applied.has(8)).toBe(false)
  const groups = groupsFor(ten, applied)
  expect(groups.map(g => [g[0].source.info.infoHash[0], g.length])).toEqual([['a', 8], ['s', 1]])
  const report = await send(job({}, { groups }))
  expect(mocks.add.mock.calls.map(([p]) => [p.infoHash[0], p.files.map((f: { fileIndex: number }) => f.fileIndex)])).toEqual([
    ['a', [1, 2, 3, 4, 5, 6, 7, 8]], ['s', [1]]])
  expect(report).toMatchObject({ created: 9, failures: new Map() })
})
