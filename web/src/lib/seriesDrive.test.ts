import type { TFunction } from 'i18next'
import { beforeEach, expect, it, vi } from 'vitest'
import type { BatchJob } from '../api/publication'
import type { SeriesCatalog } from '../api/tmdb'
import { publishSeries } from './seriesDrive'
import type { DroppedFile } from './seriesOwned'
import { DEFAULT_OPTIONS } from './seriesOptions'
import { applyRelease, groupsFor, type QueueReport } from './seriesQueue'
import type { SeriesChoice, SeriesSource } from './seriesSources'

const m = vi.hoisted(() => ({ start: vi.fn(), get: vi.fn(), post: vi.fn() }))
vi.mock('../api/publication', () => ({ publishDirectBatch: m.start, getBatchJob: m.get }))
vi.mock('../api/http', () => ({ api: { post: m.post, get: vi.fn() } }))

const catalog = { id: 7, title: 'Blue', originalTitle: 'Blue', year: 2024, episodes: [] } as unknown as SeriesCatalog
const drive = { accountId: 'acc', logicalId: 'tv' }
const hashOf = (letter: string) => letter.repeat(40)
function choice(letter: string, season: number, episode: number, index = episode): SeriesChoice {
  const infoHash = hashOf(letter)
  return { episode: { season, episode, name: '', airDate: '' }, sources: [{
    info: { infoHash, files: [] }, result: { title: 'Blue S01E01' }, source: 'magnet:?xt=urn:btih:' + infoHash,
    file: { index, size: 5, path: '' } } as unknown as SeriesSource] }
}
const job = (over: Partial<BatchJob> = {}): BatchJob => ({ id: 'j', status: 'finished', total: 1, done: over.total ?? 1, created: 1, existing: 0,
  skipped: 0, failed: 0, startedAt: '', ...over })
const sleep = vi.fn(async () => {})
const t = ((key: string) => key) as unknown as TFunction
function publish(choices: SeriesChoice[], signal = new AbortController().signal, dest = {}, last?: QueueReport, dropped: DroppedFile[] = []) {
  const groups = groupsFor(choices, new Map(choices.map((_, i) => [i, 0])))
  const options = { ...DEFAULT_OPTIONS, dest: { ...DEFAULT_OPTIONS.dest, drive, ...dest } }
  return publishSeries({ catalog, groups, options, folders: new Map(), dropped, last }, drive, { t, signal, sleep, progress: vi.fn() })
}
const refused = (status: number) => ({ isAxiosError: true, response: { status, data: {} } })
beforeEach(() => vi.resetAllMocks())

it('sends one batch per torrent, waits for each and reads each file\'s outcome', async () => {
  m.start.mockResolvedValueOnce(job({ status: 'running' })).mockResolvedValueOnce(job())
  m.get.mockResolvedValueOnce(job({ total: 3, created: 1, existing: 1, failed: 1, files: [
    { index: 2, status: 'existing', folder: 'Old/Season 1' }, { index: 3, status: 'failed', error: 'not allowed to publish there' }] }))
  const report = await publish([choice('a', 1, 1), choice('a', 1, 2), choice('a', 1, 3), choice('b', 2, 1)], undefined, { seed: true, node: 'edge' })
  expect(m.start.mock.calls.map(([p]) => [p.infoHash[0], p.fileIndices, p.subdir, p.seed, p.targetNodeId])).toEqual([
    ['a', [1, 2, 3], 'Blue (2024)/Season 01', true, 'edge'], ['b', [1], 'Blue (2024)/Season 02', true, 'edge']])
  expect(report).toMatchObject({ created: 2, skipped: 1 })
  expect([...report.failures.keys()]).toEqual([2])
  expect(report.reasons.get(2)).toBe('publication.direct.errors.notAllowed')
  expect([...report.folders]).toEqual(['Old/Season 1'])
})
it('sends again only the cancelled files the user was shown', async () => {
  m.start.mockResolvedValueOnce(job({ total: 2, created: 0, existing: 1, skipped: 1, files: [{ index: 1, status: 'skipped' }, { index: 2, status: 'existing', folder: 'Blue' }] }))
  const report = await publish([choice('a', 1, 1), choice('a', 1, 2)], undefined, {}, undefined, [{ infoHash: hashOf('A'), fileIndex: 2, ...drive }, { infoHash: hashOf('A'), fileIndex: 1, accountId: 'acc', logicalId: 'other' }])
  expect(m.start.mock.calls[0][0].restage).toEqual([2])
  expect(report).toMatchObject({ created: 0, skipped: 1, notSent: 1 })
  expect([...report.folders]).toEqual(['Blue'])
})
it('waits while the server is busy, then gives up on that torrent only', async () => {
  m.start.mockRejectedValueOnce(refused(429)).mockResolvedValueOnce(job())
  expect((await publish([choice('a', 1, 1)])).created).toBe(1)
  m.start.mockReset()
  m.start.mockImplementation(p => p.infoHash === hashOf('a') ? Promise.reject(refused(429)) : Promise.resolve(job()))
  const report = await publish([choice('a', 1, 1), choice('b', 1, 2)])
  expect(report.created).toBe(1)
  expect([...report.failures.keys()]).toEqual([0])
  expect(m.start).toHaveBeenCalledTimes(25)
})
it('fails the whole torrent when the job was cut short or names no file', async () => {
  const two = [choice('a', 1, 1), choice('a', 1, 2)]
  for (const over of [{ status: 'aborted' as const, error: 'the batch was interrupted' }, { failed: 1, firstError: 'odd' }, { failed: 1 }, { total: 2, created: 0, existing: 2 }, { total: 2, created: 0, skipped: 2 }, {},
    { total: 2, done: 1, created: 2 }, { total: 2, created: 1, failed: 1, files: [{ index: 77, status: 'failed' as const }] },
    { total: 2, created: 0, existing: 2, files: [{ index: 1, status: 'existing' as const }, { index: 1, status: 'existing' as const }] }]) {
    m.start.mockResolvedValueOnce(job(over))
    expect((await publish(two)).failures.size).toBe(2)
  }
  m.start.mockResolvedValueOnce(job({ status: 'running' }))
  m.get.mockRejectedValue(new Error('offline'))
  expect((await publish(two)).reasons.get(0)).toBe('publication.direct.batchDetached')
})
it('says an empty file was left out', async () => {
  m.start.mockResolvedValueOnce(job({ created: 0, skipped: 1, files: [{ index: 1, status: 'skipped' }] }))
  const report = await publish([choice('a', 1, 1)])
  expect([report.created, report.skipped, report.notSent, report.folders.size]).toEqual([0, 0, 1, 0])
})
it('sends nothing else once it loses sight of a job', async () => {
  m.start.mockResolvedValue(job({ status: 'running' }))
  m.get.mockRejectedValue(new Error('offline'))
  const report = await publish([choice('a', 1, 1), choice('b', 1, 2, -1)])
  expect(m.start).toHaveBeenCalledTimes(1)
  expect(m.post).not.toHaveBeenCalled()
  expect([...report.failures.keys()]).toEqual([0, 1])
})
it.each([{ isAxiosError: true }, refused(504)])('stops at a lost answer, without asking again (%o)', async lost => {
  m.start.mockRejectedValue(lost)
  const report = await publish([choice('a', 1, 1), choice('b', 1, 2)])
  expect(m.start).toHaveBeenCalledTimes(1)
  expect([...report.reasons.values()]).toEqual(Array(2).fill('publication.direct.batchDetached'))
})
it('keeps the folder of a torrent when only one of its seasons is retried', async () => {
  m.start.mockResolvedValueOnce(job({ total: 2, failed: 1, files: [{ index: 9, status: 'failed', error: 'x' }] })).mockResolvedValueOnce(job())
  const first = await publish([choice('a', 1, 1), choice('a', 2, 1, 9)])
  await publish([choice('a', 2, 1, 9)], undefined, {}, first)
  expect(m.start.mock.calls.map(([p]) => p.subdir)).toEqual(['Blue (2024)', 'Blue (2024)'])
})
it('splits a torrent too big to be reported file by file, in one folder', async () => {
  m.start.mockResolvedValueOnce(job({ total: 1000, created: 1000 })).mockRejectedValueOnce(refused(400))
  const report = await publish(Array.from({ length: 1001 }, (_, i) => choice('a', i < 1000 ? 1 : 2, i + 1)))
  expect(m.start.mock.calls.map(([p]) => [p.fileIndices.length, p.subdir])).toEqual([[1000, 'Blue (2024)'], [1, 'Blue (2024)']])
  expect([report.created, [...report.failures.keys()]]).toEqual([1000, [1000]])
})
it('finds the episode\'s own file first and never sends a torrent it cannot read', async () => {
  const video = (index: number, path: string) => ({ index, path, size: 5, isVideo: true })
  m.post.mockResolvedValueOnce({ data: { infoHash: hashOf('a'), files: [video(0, 'Blue S01E09.mkv'), video(4, 'Blue S01E01.mkv')] } })
    .mockResolvedValueOnce({ data: { infoHash: hashOf('b'), files: [video(0, 'other.mkv')] } })
    .mockResolvedValueOnce({ data: { infoHash: hashOf('f'), files: [video(0, 'Blue S01E03.mkv')] } })
  m.start.mockResolvedValue(job())
  const report = await publish([choice('a', 1, 1, -1), choice('b', 1, 2, -1), choice('c', 1, 3, -1)])
  expect(m.start).toHaveBeenCalledTimes(1)
  expect(m.start.mock.calls[0][0].fileIndices).toEqual([4])
  expect([...report.reasons.values()]).toEqual(['seriesDownload.driveNoFiles', 'seriesDownload.driveNoFiles'])
})
it('stops when the page is left', async () => {
  const page = new AbortController()
  m.start.mockImplementation(() => { page.abort(); return Promise.resolve(job()) })
  await expect(publish([choice('a', 1, 1), choice('b', 1, 2)], page.signal)).rejects.toBeTruthy()
  expect(m.start).toHaveBeenCalledTimes(1)
})
it('uploads an applied release as one batch with every episode it now covers', async () => {
  const both = (n: number, pack: number): SeriesChoice => ({ ...choice('b', 1, n), sources: [...choice('b', 1, n).sources, ...choice('a', 1, n, pack).sources] })
  const choices = [choice('a', 1, 1), ...Array.from({ length: 8 }, (_, i) => both(i + 2, i + 2)), choice('c', 1, 10)]
  const groups = groupsFor(choices, applyRelease(choices, new Map(choices.map((_, i) => [i, 0])), 0))
  m.start.mockResolvedValueOnce(job({ total: 9, created: 9 })).mockResolvedValueOnce(job())
  const options = { ...DEFAULT_OPTIONS, dest: { ...DEFAULT_OPTIONS.dest, drive } }
  const report = await publishSeries({ catalog, groups, options, folders: new Map(), dropped: [] }, drive, { t, signal: new AbortController().signal, sleep, progress: vi.fn() })
  expect(m.start.mock.calls.map(([p]) => [p.infoHash[0], p.fileIndices, p.subdir])).toEqual([
    ['a', [1, 2, 3, 4, 5, 6, 7, 8, 9], 'Blue (2024)/Season 01'], ['c', [10], 'Blue (2024)/Season 01']])
  expect([report.created, report.failures.size]).toEqual([10, 0])
})
