import { describe, expect, it, vi } from 'vitest'
import type { ChatIntent } from '../api/chat'
import type { ManagerFile, ManagerFilesResponse } from '../components/downloads/manager/filesApi'
import {
  MAX_CHAT_TURNS,
  appendTurn,
  buildSearchQuery,
  classifyChatError,
  formatSeasonEpisode,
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

  it('tries another word of the title when the first finds nothing', async () => {
    const all = ['O Rei Leão (1994).mkv']
    const fetchPage = vi.fn(async ({ search }: { search: string }) => {
      const items = all.filter(n => n.toLowerCase().includes(search)).map(n => makeFile(n, n))
      return { items, total: items.length }
    })
    const out = await searchLibraryRoundRobin(baseIntent({ title: 'O Rei Leao', year: 1994 }), fetchPage)
    expect(fetchPage.mock.calls.map(c => c[0].search)).toEqual(['leao', 'rei'])
    expect(out.items).toHaveLength(1)
  })

  it('tries another word too when the first only finds an uncertain file', async () => {
    const all = ['O Rei Leão (1994).mkv', 'O.Rei.Leao.1994.pt-BR.mka']
    const fetchPage = vi.fn(async ({ search }: { search: string }) => {
      const items = all.filter(n => n.toLowerCase().includes(search)).map(n => makeFile(n, n))
      return { items, total: items.length }
    })
    const out = await searchLibraryRoundRobin(baseIntent({ title: 'O Rei Leao', year: 1994 }), fetchPage)
    expect(out.items.map(i => i.name)).toEqual([all[0]])
    expect(out.maybe.map(i => i.name)).toEqual([all[1]])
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
    [{ title: 'Chernobyl', season: 0, episode: 3, year: 2019 }, 'Chernobyl S01E03'],
    [{ title: '  ', season: 1, episode: 2, year: 2020 }, ''],
  ])('builds query for %j', (intent, expected) => {
    expect(buildSearchQuery(intent)).toBe(expected)
  })

  it('formats empty tag when season is 0', () => {
    expect(formatSeasonEpisode(0, 3)).toBe('')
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
