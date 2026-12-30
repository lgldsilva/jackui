import { describe, expect, it, vi } from 'vitest'
import type { ChatIntent } from '../api/chat'
import type { SearchResult } from '../api/client'
import type { ManagerFile, ManagerFilesResponse } from '../components/downloads/manager/filesApi'
import {
  MAX_CHAT_TURNS,
  appendTurn,
  buildLibraryKeywords,
  buildSearchQuery,
  classifyChatError,
  dedupeManagerFiles,
  extractYears,
  filterSearchResults,
  formatSeasonEpisode,
  matchesLibraryFile,
  normalizeText,
  normalizeTokens,
  pickSearchWord,
  searchLibraryRoundRobin,
  toPreviousIntent,
} from './chat'

function baseIntent(overrides: Partial<ChatIntent> = {}): ChatIntent {
  return {
    action: 'library',
    title: '',
    aliases: [],
    year: 0,
    kind: 'unknown',
    season: 0,
    episode: 0,
    resolution: '',
    audio: '',
    suggestions: [],
    ...overrides,
  }
}

function makeFile(id: string, name: string, kind: ManagerFile['kind'] = 'local'): ManagerFile {
  return { id, kind, infoHash: 'abc', name, size: 1024, status: 'completed' }
}

function makeResult(overrides: Partial<SearchResult>): SearchResult {
  return {
    title: 'Sample',
    tracker: 'T1',
    categoryId: 2000,
    category: 'Movies',
    size: 1000,
    seeders: 10,
    leechers: 1,
    age: '1d',
    magnetUri: 'magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
    link: '',
    infoHash: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
    publishDate: '2026-01-01',
    ...overrides,
  }
}

describe('normalizeText / normalizeTokens', () => {
  it.each([
    ['Amélie', 'amelie', ['amelie']],
    ['Duna.Parte.Dois.2024.mkv', 'duna parte dois 2024 mkv', ['duna', 'parte', '2', '2024', 'mkv']],
    ['Dune.Part.Two.2024.mkv', 'dune part two 2024 mkv', ['dune', 'part', '2', '2024', 'mkv']],
    ['Rocky.III.mkv', 'rocky iii mkv', ['rocky', '3', 'mkv']],
    ['Rocky Three', 'rocky three', ['rocky', '3']],
    ['Capítulo 02 - Vinte', 'capitulo 02 vinte', ['capitulo', '2', '20']],
    ['   ', '', []],
  ])('normalizes %j', (input, expectedText, expectedTokens) => {
    expect(normalizeText(input)).toBe(expectedText)
    expect(normalizeTokens(input)).toEqual(expectedTokens)
  })
})

describe('pickSearchWord / buildLibraryKeywords', () => {
  it.each([
    ['Duna 2', ['duna']],
    ['O Senhor dos Anéis', ['senhor']],
    ['Os Anéis', ['anéis', 'aneis']],
    ['Amélie', ['amélie', 'amelie']],
    ['Parte Dois', ['parte dois']],
    ['', []],
  ])('builds keywords for %j', (title, expected) => {
    expect(buildLibraryKeywords(title)).toEqual(expected)
  })

  it('deduplicates keywords across title and aliases and skips markers/numbers', () => {
    expect(pickSearchWord('Dune Part Two')).toBe('dune')
    expect(buildLibraryKeywords('Duna 2', ['Dune Part Two', 'Duna Parte Dois', 'Dúna'])).toEqual([
      'duna',
      'dune',
      'dúna',
    ])
  })
})

describe('extractYears / matchesLibraryFile', () => {
  it('ignores resolutions such as 1080p and 2160p when extracting years', () => {
    expect(extractYears('Duna.2021.2160p.WEB-DL.mkv')).toEqual([2021])
    expect(extractYears('Blade.Runner.1080p.mkv')).toEqual([])
  })

  it.each([
    {
      label: 'Duna 2 matches Duna.Parte.Dois.2024.mkv',
      name: 'Duna.Parte.Dois.2024.mkv',
      intent: { title: 'Duna 2', aliases: ['Dune Part Two'], year: 0, season: 0, episode: 0 },
      want: true,
    },
    {
      label: 'Duna 2 matches Dune.Part.Two.2024.mkv',
      name: 'Dune.Part.Two.2024.mkv',
      intent: { title: 'Duna 2', aliases: ['Dune Part Two'], year: 0, season: 0, episode: 0 },
      want: true,
    },
    {
      label: 'Duna 2 rejects Duna.2021.mkv',
      name: 'Duna.2021.mkv',
      intent: { title: 'Duna 2', aliases: ['Dune Part Two'], year: 0, season: 0, episode: 0 },
      want: false,
    },
    {
      label: 'Rocky Three matches Rocky.III.mkv',
      name: 'Rocky.III.mkv',
      intent: { title: 'Rocky Three', aliases: [], year: 0, season: 0, episode: 0 },
      want: true,
    },
    {
      label: 'Rocky Three rejects Rocky.II.mkv',
      name: 'Rocky.II.mkv',
      intent: { title: 'Rocky Three', aliases: [], year: 0, season: 0, episode: 0 },
      want: false,
    },
    {
      label: 'Amélie matches Amelie.2001.mkv',
      name: 'Amelie.2001.mkv',
      intent: { title: 'Amélie', aliases: [], year: 0, season: 0, episode: 0 },
      want: true,
    },
    {
      label: 'Duna (2021) keeps file without year',
      name: 'Duna.mkv',
      intent: { title: 'Duna', aliases: [], year: 2021, season: 0, episode: 0 },
      want: true,
    },
    {
      label: 'Duna (2021) keeps file with matching year',
      name: 'Duna.2021.1080p.mkv',
      intent: { title: 'Duna', aliases: [], year: 2021, season: 0, episode: 0 },
      want: true,
    },
    {
      label: 'Duna (2021) rejects file with different year',
      name: 'Duna.1984.1080p.mkv',
      intent: { title: 'Duna', aliases: [], year: 2021, season: 0, episode: 0 },
      want: false,
    },
    {
      label: 'Season 2 matches S02E03 and rejects S01E03',
      name: 'Ruptura.S02E03.1080p.mkv',
      intent: { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 0 },
      want: true,
    },
    {
      label: 'Season 2 episode 3 matches 2x03',
      name: 'Ruptura.2x03.mkv',
      intent: { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 3 },
      want: true,
    },
    {
      label: 'Season 2 episode 3 rejects S02E04',
      name: 'Ruptura.S02E04.mkv',
      intent: { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 3 },
      want: false,
    },
    {
      label: 'Season 2 matches Temporada 2',
      name: 'Ruptura Temporada 2 Completa.mkv',
      intent: { title: 'Ruptura', aliases: [], year: 0, season: 2, episode: 0 },
      want: true,
    },
    {
      label: 'Empty title rejects',
      name: 'Duna.mkv',
      intent: { title: '', aliases: [], year: 0, season: 0, episode: 0 },
      want: false,
    },
  ])('$label', ({ name, intent, want }) => {
    expect(matchesLibraryFile(name, intent)).toBe(want)
  })
})

describe('dedupeManagerFiles', () => {
  it('keeps the first occurrence per id', () => {
    const a = makeFile('1', 'Duna.mkv', 'local')
    const b = makeFile('1', 'Duna.mkv', 'drive')
    const c = makeFile('2', 'Duna.2.mkv', 'stream')
    expect(dedupeManagerFiles([a, b, c])).toEqual([a, c])
  })
})

describe('searchLibraryRoundRobin', () => {
  it('fetches first page of each keyword, then nextCursor pages round-robin up to maxPages', async () => {
    const calls: Array<{ search: string; cursor?: string; limit: number }> = []
    const responses: Record<string, ManagerFilesResponse> = {
      'duna:': { items: [makeFile('1', 'Duna.Parte.Dois.2024.mkv')], total: 3, nextCursor: 'd1' },
      'dune:': { items: [makeFile('2', 'Dune.Part.Two.2024.mkv')], total: 3, nextCursor: 'e1' },
      'duna:d1': { items: [makeFile('1', 'Duna.Parte.Dois.2024.mkv')], total: 3, nextCursor: 'd2' },
      'dune:e1': { items: [makeFile('3', 'Dune.Part.Two.2160p.mkv')], total: 3, nextCursor: 'e2' },
      'duna:d2': { items: [makeFile('4', 'Outro.Filme.2024.mkv')], total: 3, nextCursor: 'd3' },
      'dune:e2': { items: [], total: 3, nextCursor: 'e3' },
    }
    const fetchPage = vi.fn(async (params: { limit: number; cursor?: string; search: string }) => {
      calls.push(params)
      return responses[`${params.search}:${params.cursor ?? ''}`] ?? { items: [], total: 0 }
    })
    const intent = baseIntent({ title: 'Duna 2', aliases: ['Dune Part Two'] })
    const out = await searchLibraryRoundRobin(intent, fetchPage, undefined, 4)

    expect(calls.map(c => `${c.search}:${c.cursor ?? ''}`)).toEqual(['duna:', 'dune:', 'duna:d1', 'dune:e1'])
    expect(calls.every(c => c.limit === 200)).toBe(true)
    expect(out.pagesFetched).toBe(4)
    expect(out.partial).toBe(true)
    expect(out.items.map(i => i.id)).toEqual(['1', '2', '3'])
  })

  it('stops cleanly when aborted', async () => {
    const ac = new AbortController()
    ac.abort()
    const fetchPage = vi.fn()
    await expect(
      searchLibraryRoundRobin(baseIntent({ title: 'Duna' }), fetchPage, ac.signal),
    ).rejects.toMatchObject({ name: 'AbortError' })
    expect(fetchPage).not.toHaveBeenCalled()
  })

  it('guards against stuck nextCursor repeating itself', async () => {
    const fetchPage = vi.fn(async () => ({ items: [makeFile('1', 'Duna.mkv')], total: 1, nextCursor: 'same' }))
    const out = await searchLibraryRoundRobin(baseIntent({ title: 'Duna' }), fetchPage)
    expect(out.pagesFetched).toBe(2)
    expect(out.partial).toBe(false)
  })
})

describe('buildSearchQuery / formatSeasonEpisode', () => {
  it.each([
    [{ title: 'Ruptura', season: 2, episode: 0, year: 2025 }, 'Ruptura S02'],
    [{ title: 'Ruptura', season: 2, episode: 5, year: 2025 }, 'Ruptura S02E05'],
    [{ title: 'Duna', season: 0, episode: 0, year: 2021 }, 'Duna 2021'],
    [{ title: 'Duna', season: 0, episode: 0, year: 0 }, 'Duna'],
    [{ title: '  ', season: 1, episode: 2, year: 2020 }, ''],
  ])('builds query for %j', (intent, expected) => {
    expect(buildSearchQuery(intent)).toBe(expected)
  })

  it('formats empty tag when season is 0', () => {
    expect(formatSeasonEpisode(0, 3)).toBe('')
  })
})

describe('filterSearchResults', () => {
  const h1 = '1111111111111111111111111111111111111111'
  const h2 = '2222222222222222222222222222222222222222'
  const h3 = '3333333333333333333333333333333333333333'

  it('groups by infoHash and filters by resolution and audio', () => {
    const results = [
      makeResult({ infoHash: h1, tracker: 'T1', seeders: 5, quality: { resolution: '1080p' }, audioFlags: { dual: false, dub: true, ptbr: true, multi: false, legendado: false, latino: false } }),
      makeResult({ infoHash: h1, tracker: 'T2', seeders: 20, quality: { resolution: '1080p' }, audioFlags: { dual: false, dub: true, ptbr: true, multi: false, legendado: false, latino: false } }),
      makeResult({ infoHash: h2, tracker: 'T1', seeders: 50, quality: { resolution: '4K' }, audioFlags: { dual: true, dub: false, ptbr: true, multi: false, legendado: false, latino: false } }),
      makeResult({ infoHash: h3, tracker: 'T1', seeders: 15, quality: { resolution: '720p' } }),
    ]
    const dub1080 = filterSearchResults(results, { resolution: '1080p', audio: 'dubbed' })
    expect(dub1080.filterRelaxed).toBe(false)
    expect(dub1080.totalGroups).toBe(1)
    expect(dub1080.items[0].infoHash).toBe(h1)
    expect(dub1080.items[0].seeders).toBe(20)

    const dual4k = filterSearchResults(results, { resolution: '2160p', audio: 'dual' })
    expect(dual4k.items.map(i => i.infoHash)).toEqual([h2])
  })

  it('relaxes filters with a flag when nothing passes', () => {
    const results = [makeResult({ infoHash: h1, quality: { resolution: '720p' } })]
    const out = filterSearchResults(results, { resolution: '2160p', audio: 'dual' })
    expect(out.filterRelaxed).toBe(true)
    expect(out.items).toHaveLength(1)
  })

  it('caps grouped results to 10 without filters', () => {
    const many = Array.from({ length: 14 }, (_, i) => makeResult({ infoHash: String(i).padStart(40, '0') }))
    const out = filterSearchResults(many, { resolution: '', audio: '' })
    expect(out.items).toHaveLength(10)
    expect(out.totalGroups).toBe(14)
    expect(out.filterRelaxed).toBe(false)
  })
})

describe('toPreviousIntent / appendTurn / classifyChatError', () => {
  it('strips aliases and suggestions from previous intent', () => {
    const prev = toPreviousIntent(baseIntent({
      action: 'suggest',
      title: 'Duna',
      aliases: ['Dune'],
      year: 2021,
      suggestions: [{ title: 'Arrival', year: 2016, kind: 'movie' }],
    }))
    expect(prev).toEqual({
      action: 'suggest',
      title: 'Duna',
      year: 2021,
      kind: 'unknown',
      season: 0,
      episode: 0,
      resolution: '',
      audio: '',
    })
    expect('aliases' in prev).toBe(false)
    expect('suggestions' in prev).toBe(false)
  })

  it('keeps at most MAX_CHAT_TURNS turns', () => {
    let list: number[] = []
    for (let i = 1; i <= MAX_CHAT_TURNS + 5; i++) list = appendTurn(list, i)
    expect(list).toHaveLength(MAX_CHAT_TURNS)
    expect(list[0]).toBe(6)
    expect(list.at(-1)).toBe(MAX_CHAT_TURNS + 5)
  })

  it.each([
    [{ name: 'AbortError' }, { kind: 'canceled' }],
    [{ code: 'ERR_CANCELED' }, { kind: 'canceled' }],
    [{ response: { status: 404 } }, { kind: 'not_found' }],
    [{ response: { status: 401 } }, { kind: 'forbidden' }],
    [{ response: { status: 403 } }, { kind: 'forbidden' }],
    [{ response: { status: 429, headers: { 'retry-after': '12' } } }, { kind: 'rate_limited', retryAfterSec: 12 }],
    [{ response: { status: 503 } }, { kind: 'unavailable' }],
    [new Error('offline'), { kind: 'network' }],
  ])('classifies error %j', (err, expected) => {
    expect(classifyChatError(err)).toEqual(expected)
  })
})
