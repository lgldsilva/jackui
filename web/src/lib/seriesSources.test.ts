import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { SearchResult } from '../api/client'
import type { SeriesCatalog } from '../api/tmdb'
import { findSeriesSources } from './seriesSources'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('../api/http', () => ({ api }))

const hash = 'a'.repeat(40)
const other = 'b'.repeat(40)
const magnet = (id: string) => 'magnet:?xt=urn:btih:' + id
const catalog: SeriesCatalog = {
  id: 123, title: 'Série Azul', originalTitle: 'Blue Show', year: 2024,
  episodes: [1, 2].map(episode => ({ name: 'Title', episode, season: 1, airDate: '2024-03-01' })),
}
function result(title: string, infoHash = hash): SearchResult {
  return {
    title, infoHash, tracker: 'x', categoryId: 5000, category: 'TV', size: 1000,
    seeders: 4, leechers: 0, age: '', magnetUri: magnet(infoHash), link: '', publishDate: '',
  }
}
const video = (path: string, index = 0) => ({ path, index, size: 100, isVideo: true })
const find = () => findSeriesSources(catalog, new AbortController().signal)

beforeEach(() => {
  vi.resetAllMocks()
  localStorage.clear()
  api.post.mockResolvedValue({ data: { results: {} } })
})
describe('whole series preview', () => {
  it('maps a warm pack by file marker, not array position, skipping extras and unrelated releases', async () => {
    api.get.mockResolvedValue({ data: [
      result('Blue Show S01 COMPLETE'), result('Blue Show UK S01', other),
    ] })
    const files = [
      video('Blue.Show.S01E02.mkv', 5), video('S01E01.sample.mkv', 1),
      video('Season 1/S01E01.mp4', 3), video('Outside.Show.S01E02.mkv', 4),
      video('S01E03.mkv', 7), { ...video('S01E02.srt', 0), isVideo: false },
    ]
    api.post.mockResolvedValue({ data: { results: { [hash]: { infoHash: hash, files } } } })
    const plan = await find()
    expect(plan.choices.map(c => c.sources.map(s => s.file.index))).toEqual([[3], [5]])
    expect(api.post).toHaveBeenCalledTimes(1)
    expect(api.post).toHaveBeenCalledWith('/stream/metadata/batch', { hashes: [hash] }, expect.anything())
    expect(plan.failedMetadata).toBe(0)
  })
})

describe('failed searches', () => {
  it('fails when no search answered, instead of reporting every episode as missing', async () => {
    api.get.mockRejectedValue(new Error('Network Error'))
    await expect(find()).rejects.toThrow('No search answered')
    expect(api.post).not.toHaveBeenCalled()
  })

  it('keeps the preview when one search answered, even with nothing found', async () => {
    api.get.mockRejectedValue(new Error('Network Error')).mockResolvedValueOnce({ data: [] })
    const plan = await find()
    expect(plan.failedSearches).toBe(2)
    expect(plan.choices.every(c => c.sources.length === 0)).toBe(true)
  })
})

describe('candidate resolution', () => {
  it('resolves cold packs using only metadata, preserving alternatives and progress', async () => {
    api.get.mockResolvedValue({ data: [result('Blue Show S01'), result('Série.Azul.2024.1x02', other)] })
    api.post.mockResolvedValueOnce({ data: { results: {} } }).mockResolvedValueOnce({
      data: { infoHash: hash, files: [video('S01E01.mkv'), video('S01E02.mkv', 1)] },
    })
    const progress = vi.fn()
    const signal = new AbortController().signal
    const plan = await findSeriesSources(catalog, signal, progress)
    expect(api.post).toHaveBeenLastCalledWith('/stream/metadata/resolve', { magnet: magnet(hash) }, expect.objectContaining({ signal }))
    expect(plan.choices[1].sources.map(s => s.file.index)).toEqual([1, -1])
    expect(plan.choices[1].sources[1].source).toBe(magnet(other))
    expect(progress.mock.calls).toEqual([[0, 2], [1, 2], [2, 2]])
  })

  it('uses file lists from Jackett links even when the original hash was unknown', async () => {
    const link = 'https://example.test/dl/season'
    api.get.mockResolvedValue({ data: [{ ...result('Blue Show Season 1'), infoHash: '', link, magnetUri: '' }] })
    api.post.mockResolvedValue({ data: { infoHash: other, name: 'Blue Show', files: [video('Serie.Azul.S01E02.mkv', 2)] } })
    const plan = await find()
    expect(api.post).toHaveBeenCalledTimes(1)
    expect(api.post).toHaveBeenCalledWith('/stream/metadata/resolve', { url: link }, expect.anything())
    expect(api.get.mock.calls.every(([endpoint]) => endpoint === '/search')).toBe(true)
    expect(plan.choices[1].sources[0]).toMatchObject({ info: { infoHash: other }, file: { index: 2 }, source: link })
  })

  it('never auto-picks a range, ambiguous hash, missing pack or wrong series', async () => {
    api.get.mockResolvedValue({ data: [
      result('Blue Show S01E01-E02'), result('Blue Show S01E01', other), result('Blue Show S01E02', other),
      result('Blue Show UK S01E02'), result('Blue Show 1994 S01E02'), result('Blue Show E02'),
      result('Blue Show S03E20'), result('Blue Show S01E02 Sample'), { ...result('Blue Show S01E01'), mediaKind: 'audio' },
      { ...result('Blue Show S01E01'), magnetUri: magnet(other) }, { ...result('Blue Show S01E02'), magnetUri: '' },
    ] })
    api.post.mockRejectedValue(new Error('metadata offline'))
    expect(await find()).toMatchObject({ choices: [{ sources: [] }, { sources: [] }], failedMetadata: 2 })
  })

  it('reports search failures but continues with other valid searches and audio preferences', async () => {
    localStorage.setItem('jackui:search.preferDual', 'true')
    localStorage.setItem('jackui:search.dualOnly', 'true')
    api.get.mockRejectedValueOnce(new Error('indexer offline')).mockResolvedValueOnce({ data: null })
      .mockResolvedValueOnce({ data: [result('Blue Show S01E02')] })
    const plan = await find()
    expect(plan.failedSearches).toBe(1)
    expect(plan.choices[1].sources[0].file.index).toBe(-1)
    expect(api.get.mock.calls.map(c => c[1].params.q)).toEqual(['Blue Show', 'Série Azul', 'Blue Show S01'])
    expect(api.get.mock.calls[0][1].params).toMatchObject({ dual_only: '1', prefer_dual: '1' })
  })

  it('rejects mismatched hashes, unresolvable packs and duplicate file indexes', async () => {
    api.get.mockResolvedValue({ data: [result('Blue Show S01')] })
    for (const data of [
      { infoHash: other, files: [video('S01E01.mkv')] }, { infoHash: '', files: [video('S01E01.mkv')] }, { infoHash: hash, files: [] },
      { infoHash: hash, files: [video('S01E01.mkv'), video('S01E02.mkv')] },
    ]) {
      api.post.mockResolvedValueOnce({ data: { results: {} } }).mockResolvedValueOnce({ data })
      expect((await find()).failedMetadata).toBe(1)
    }
  })

  it('retains a working magnet on URL resolution failure, but cannot recover an expired URL alone', async () => {
    const link = 'https://example.test/dl/old'
    api.get.mockResolvedValue({ data: [
      { ...result('Blue Show S01E02'), link },
      { ...result('Blue Show S01E01', other), link, magnetUri: '' },
    ] })
    api.post.mockRejectedValue(new Error('expired'))
    const plan = await find()
    expect(plan.failedMetadata).toBe(1)
    expect(plan.choices[1].sources[0].source).toBe(magnet(hash))
  })

  it('will not guess when actual metadata contradicts a release title', async () => {
    api.get.mockResolvedValue({ data: [result('Blue Show S01E01')] })
    const files = [
      video('Blue.Show.S01E02.mkv'), video('sample/S01E01.mkv', 1), video('S01E01-E02.mp4', 2),
      video('Trailer.S01E01.mkv', 3), video('S01E01.mkv', -1), video('S01E01.mkv', 4), video('S01E01.mkv', 5),
    ]
    api.post.mockResolvedValue({ data: { results: { [hash]: { infoHash: hash, files } } } })
    expect((await find()).choices.map(c => c.sources.map(s => s.file.index))).toEqual([[4], []])
  })
})

describe('bounded work', () => {
  it('does not search without episodes or after cancellation', async () => {
    const controller = new AbortController()
    expect((await findSeriesSources({ ...catalog, episodes: [] }, controller.signal)).choices).toEqual([])
    controller.abort()
    await expect(findSeriesSources(catalog, controller.signal)).rejects.toMatchObject({ name: 'AbortError' })
    expect(api.get).not.toHaveBeenCalled()
  })

  it('bounds cold requests, batches 100 hashes and stops dispatch after cancellation', async () => {
    const c = new AbortController()
    const releases = Array.from({ length: 101 }, (_, i) => result('Blue Show S01', (i + 1).toString(16).padStart(40, '0')))
    api.get.mockResolvedValue({ data: releases })
    api.post.mockImplementation(async (url, _body, options) => {
      if (url.endsWith('batch')) return { data: { results: {} } }
      await Promise.resolve()
      expect(options.signal).toBe(c.signal)
      c.abort()
      throw new Error('cancelled')
    })
    await expect(findSeriesSources(catalog, c.signal)).rejects.toMatchObject({ name: 'AbortError' })
    expect(api.post.mock.calls.map(args => args[1].hashes?.length)).toEqual([100, 1, undefined, undefined])
  })
})

describe('distinct episodes and release alternatives', () => {
  it('prefers an identified file over a title-only guess and rejects ambiguous indexes', async () => {
    api.get.mockResolvedValue({ data: [result('Blue Show S01E01'), result('Blue Show S01', other)] })
    api.post.mockResolvedValue({ data: { results: {
      [hash]: { infoHash: hash, files: [] },
      [other]: { infoHash: other, files: [video('Season 1/Episode 01.mkv', 4), video('Season 1/E02.mp4', 9)] },
    } } })
    const { choices } = await find()
    expect(choices.map(c => c.sources.map(s => s.file.index))).toEqual([[4, -1], [9]])
  })

  it('never mixes an auto-pick with an identified file for the same torrent', async () => {
    const urlOnly = { ...result('Blue Show S01'), infoHash: '', magnetUri: '', link: 'https://example.test/dl/pack' }
    api.get.mockResolvedValue({ data: [result('Blue Show S01E01'), urlOnly] })
    api.post.mockResolvedValueOnce({ data: { results: {} } })
      .mockResolvedValue({ data: { infoHash: hash, files: [video('S01E02.mp4', 1)] } })
    expect((await find()).choices.map(c => c.sources.map(s => s.file.index))).toEqual([[], [1]])
  })

  it('keeps exactly one choice per file even when two indexer URLs point to the same hash', async () => {
    const links = ['a', 'b'].map(id => ({
      ...result('Blue Show S01'), infoHash: '', magnetUri: '', link: 'https://example.test/dl/' + id,
    }))
    api.get.mockResolvedValue({ data: links })
    api.post.mockResolvedValue({ data: { infoHash: hash, files: [video('Blue Show S01E01.mp4', 1)] } })
    expect((await find()).choices.map(c => c.sources.length)).toEqual([1, 0])
  })
})

it('requires explicit, unambiguous episode numbers in season folders', async () => {
  const paths = [
    'Season 1/Episode 01-02.mkv', 'Different Show S01/E01.mp4', 'Blue.Show.S01/01.mp4',
    'Blue.Show.S01/E01 Complete.mp4', 'Serie Azul Temporada 1/Episódio 01.mkv', 'E02.mp4', 'Unknown/01.mp4',
  ]
  api.get.mockResolvedValue({ data: [
    { ...result('Blue Show 1ª Temporada'), magnetUri: '', link: 'https://example.test/dl/file' }, result('Blue Show', other),
  ] })
  api.post.mockResolvedValue({ data: { results: { [hash]: { infoHash: hash, files: paths.map(video) } } } })
  const plan = await find()
  expect(plan.choices[0].sources[0]).toMatchObject({ source: 'https://example.test/dl/file', file: { index: 4 } })
  expect(plan.choices[1].sources).toEqual([])
})

it('maps the same episode numbers across multiple seasons in catalog order, regardless of file order', async () => {
  const episodes = Array.from({ length: 60 }, (_, i) => ({
    ...catalog.episodes[0], season: 1 + Math.floor(i / 20), episode: 1 + i % 20,
  }))
  const files = episodes.map((e, n) => video('S' + e.season + 'E' + e.episode + '.mp4', n))
  api.get.mockResolvedValue({ data: [result('Blue Show Complete')] })
  for (let i = 0; i < files.length; i += 7) {
    const reordered = [...files.slice(i), ...files.slice(0, i)].reverse()
    api.post.mockResolvedValue({ data: { results: { [hash]: { infoHash: hash, files: reordered } } } })
    const plan = await findSeriesSources({ ...catalog, episodes }, new AbortController().signal)
    expect(plan.choices.map(c => c.sources[0].file.index)).toEqual(files.map(f => f.index))
  }
})

it('keeps the sanitized Jackett link after a successful probe and falls back to a magnet on failure', async () => {
  const link = 'https://example.test/jackett/dl/pack/?file=season.torrent'
  api.get.mockResolvedValue({ data: [{ ...result('Blue Show S01'), link }] })
  const found = { data: { infoHash: hash, files: [video('S01E01.mkv')] } }
  api.post.mockResolvedValueOnce({ data: { results: {} } }).mockResolvedValueOnce(found)
  expect((await find()).choices[0].sources[0].source).toEqual(link)

  api.post.mockResolvedValueOnce({ data: { results: {} } }).mockRejectedValueOnce(new Error('expired')).mockResolvedValueOnce(found)
  expect((await find()).choices[0].sources[0].source).toEqual(magnet(hash))
  expect(api.post).toHaveBeenLastCalledWith('/stream/metadata/resolve', { magnet: magnet(hash) }, expect.anything())
})

it('does not send unrelated URLs or unsanitized indexer links to the preview API', async () => {
  const links = ['not a URL', 'https://example.test/upload', 'https://example.test/dl/1?apikey=fixture',
    'https://user@example.test/dl/1', 'file:///dl/1']
  api.get.mockResolvedValue({ data: links.map(link => ({ ...result('Blue Show S01E01'), link, magnetUri: '' })) })
  expect((await find()).choices[0].sources).toEqual([])
  expect(api.post).not.toHaveBeenCalled()
})

it.each(['The Pack', 'The Complete Adventures', 'Extras'])('keeps words that belong to the series title %s', async title => {
  const show = { ...catalog, title, originalTitle: title }
  api.get.mockResolvedValue({ data: [result(title + ' S01 COMPLETE'), result(title + ' S01E02', other)] })
  const files = [video(title + '/' + title + ' S01E01.mp4'), video(title + '/Extras/S01E02.mkv', 1)]
  api.post.mockResolvedValue({ data: { results: { [hash]: { infoHash: hash, files } } } })
  const plan = await findSeriesSources(show, new AbortController().signal)
  expect(plan.choices.map(c => c.sources.map(s => s.file.index))).toEqual([[0], [-1]])
})

it('does not trust bare filenames when the parent identifies another show or season', async () => {
  api.get.mockResolvedValue({ data: [result('Blue Show S01')] })
  const files = ['Different Show/S01E01.mkv', 'Season 2/S01E01.mkv', 'Blue Show UK/Season 1/Episode 01.mkv',
    'Blue Show S01 COMPLETE/Season 1/S01E02.mkv'].map(video)
  api.post.mockResolvedValue({ data: { results: { [hash]: { infoHash: hash, files } } } })
  expect((await find()).choices.map(c => c.sources.map(s => s.file.index))).toEqual([[], [3]])
})

it('checks the complete season interval when a folder spans multiple seasons', async () => {
  const episodes = [1, 2, 3].map(season => ({ ...catalog.episodes[0], season }))
  const files = episodes.map(({ season }, index) => video('Blue Show S01-S02 Complete/S0' + season + 'E01.mp4', index))
  api.get.mockResolvedValue({ data: [result('Blue Show S01-S02 Complete')] })
  api.post.mockResolvedValue({ data: { results: { [hash]: { infoHash: hash, files } } } })
  const plan = await findSeriesSources({ ...catalog, episodes }, new AbortController().signal)
  expect(plan.choices.map(c => c.sources.length)).toEqual([1, 1, 0])
})
