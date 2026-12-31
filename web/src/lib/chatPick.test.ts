import { describe, expect, it, vi, beforeEach } from 'vitest'
import type { ChatIntent, ChatSuggestion } from '../api/chat'
import type { SearchResult } from '../api/client'
import type { TmdbMatch } from '../api/tmdb'
import {
  MAX_PICK_CARDS,
  NOTICE_VERSION,
  applyChosenLibraryTitle,
  applyChosenTitle,
  enrichSuggestions,
  isExactCatalogMatch,
  isNoticeAccepted,
  isValidImdbId,
  mapWithConcurrency,
  needsOriginalTitleSearch,
  pickExactCandidate,
  rankWithChosenIdentity,
  toRankCandidates,
  toTitlesRequest,
} from './chatPick'

const NO_AUDIO = { dual: false, dub: false, ptbr: false, multi: false, legendado: false, latino: false }

function makeIntent(overrides: Partial<ChatIntent> = {}): ChatIntent {
  return {
    action: 'search',
    title: 'Duna',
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

function makeMatch(overrides: Partial<TmdbMatch> = {}): TmdbMatch {
  return {
    tmdbId: 438631,
    title: 'Duna',
    originalTitle: 'Dune',
    year: 2021,
    posterUrl: 'https://img/dune2021.jpg',
    overview: 'Paul Atreides viaja para Arrakis.',
    voteAverage: 7.8,
    kind: 'movie',
    ...overrides,
  }
}

function makeRelease(title: string, overrides: Partial<SearchResult> = {}): SearchResult {
  const hash = [...title].map((c) => c.charCodeAt(0).toString(16)).join('').padEnd(40, '0').slice(0, 40)
  return {
    title,
    tracker: 'TrackerA',
    categoryId: 2000,
    category: 'Movies',
    size: 4_000_000_000,
    seeders: 25,
    leechers: 2,
    age: '1d',
    magnetUri: `magnet:?xt=urn:btih:${hash}`,
    link: '',
    infoHash: hash,
    publishDate: '2026-01-01',
    quality: { resolution: '1080p' },
    audioFlags: NO_AUDIO,
    ...overrides,
  }
}

describe('chatPick', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
  })

  it('sends kind only when movie or tv, and omits zero year', () => {
    expect(toTitlesRequest({ title: ' Duna ', year: 0, kind: 'unknown' })).toEqual({ query: 'Duna' })
    expect(toTitlesRequest({ title: 'Ruptura', year: 2022, kind: 'tv' })).toEqual({
      query: 'Ruptura',
      year: 2022,
      kind: 'tv',
    })
    expect(toTitlesRequest({ title: 'Duna', year: 2021, kind: 'movie' })).toEqual({
      query: 'Duna',
      year: 2021,
      kind: 'movie',
    })
  })

  it('auto-picks only on exactly one exact normalized match matching year and kind when given', () => {
    const d1984 = makeMatch({ tmdbId: 841, title: 'Duna', originalTitle: 'Dune', year: 1984 })
    const d2021 = makeMatch({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021 })

    expect(pickExactCandidate(makeIntent({ title: 'duna' }), [d1984, d2021])).toBeNull()
    expect(pickExactCandidate(makeIntent({ title: 'duna', year: 2021 }), [d1984, d2021])).toEqual(d2021)
    expect(pickExactCandidate(makeIntent({ title: 'dune', year: 1984 }), [d1984, d2021])).toEqual(d1984)
    expect(pickExactCandidate(makeIntent({ title: 'Duna', kind: 'tv' }), [d2021])).toBeNull()
    expect(pickExactCandidate(makeIntent({ title: 'Duna', year: 1999 }), [d2021])).toBeNull()
    expect(pickExactCandidate(makeIntent({ title: 'Duna' }), [makeMatch({ title: 'Duna: Parte Dois' })])).toBeNull()
    expect(isExactCatalogMatch(makeIntent({ title: 'Ruptura' }), makeMatch({ title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' }))).toBe(true)
  })

  it('keeps catalog identity for search and separates AI-only aliases', () => {
    const intent = makeIntent({
      title: 'Ruptura',
      aliases: ['Severance', 'Escape Work'],
      year: 0,
      kind: 'unknown',
      season: 2,
      episode: 3,
    })
    const chosen = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
    const applied = applyChosenTitle(intent, chosen)
    expect(applied.intent).toMatchObject({
      title: 'Ruptura',
      aliases: ['Severance'],
      year: 2022,
      kind: 'tv',
      season: 2,
      episode: 3,
    })
    expect(applied.extraAliases).toEqual(['Escape Work'])
  })

  it('gives an AI-only alias at most uncertain when ranking chosen search results', () => {
    const chosen = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
    const applied = applyChosenTitle(
      makeIntent({ title: 'Ruptura', aliases: ['Severance', 'Work Escape'], kind: 'tv', season: 2, episode: 3 }),
      chosen,
    )
    const ranked = rankWithChosenIdentity(
      [
        makeRelease('Ruptura.S02E03.2025.1080p', { categoryId: 5000 }),
        makeRelease('Work.Escape.S02E03.2025.1080p', { categoryId: 5000 }),
        makeRelease('Outro.Show.S02E03.2025.1080p', { categoryId: 5000 }),
      ],
      applied.intent,
      applied.extraAliases,
      toRankCandidates([chosen]),
    )
    expect(ranked.serve.map((r) => r.title)).toEqual(['Ruptura.S02E03.2025.1080p'])
    expect(ranked.uncertain.map((r) => r.title)).toEqual(['Work.Escape.S02E03.2025.1080p'])
    expect(ranked.other.map((r) => r.title)).toEqual(['Outro.Show.S02E03.2025.1080p'])
  })

  it('preserves user intent year in library lookup and only adds originalTitle', () => {
    const intent = makeIntent({ action: 'library', title: 'Ruptura', aliases: [], year: 0, kind: 'tv', season: 2, episode: 3 })
    const chosen = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
    const next = applyChosenLibraryTitle(intent, chosen)
    expect(next.year).toBe(0)
    expect(next.aliases).toEqual(['Severance'])
    expect(next.title).toBe('Ruptura')
  })

  it('requests a second search by original title only when query differs and no live full serve hit exists', () => {
    const intent = makeIntent({ title: 'Ruptura', aliases: ['Severance'], year: 2022, kind: 'tv', season: 2, episode: 3, resolution: '1080p' })
    const liveGood = rankWithChosenIdentity(
      [makeRelease('Ruptura.S02E03.2025.1080p', { categoryId: 5000, seeders: 10 })],
      intent,
      [],
      [],
    )
    const cachedOnly = rankWithChosenIdentity(
      [makeRelease('Ruptura.S02E03.2025.1080p', { categoryId: 5000, cached: true, seeders: 50 })],
      intent,
      [],
      [],
    )
    const wrongRes = rankWithChosenIdentity(
      [makeRelease('Ruptura.S02E03.2025.720p', { categoryId: 5000, quality: { resolution: '720p' }, seeders: 10 })],
      intent,
      [],
      [],
    )
    expect(needsOriginalTitleSearch(liveGood, intent, 'Ruptura S02E03', 'Severance')).toBeNull()
    expect(needsOriginalTitleSearch(cachedOnly, intent, 'Ruptura S02E03', 'Severance')).toBe('Severance S02E03')
    expect(needsOriginalTitleSearch(wrongRes, intent, 'Ruptura S02E03', 'Severance')).toBe('Severance S02E03')
    expect(needsOriginalTitleSearch(wrongRes, intent, 'Ruptura S02E03', 'Ruptura')).toBeNull()
  })

  it('validates IMDb ids and checks versioned notice acceptance', () => {
    expect(isValidImdbId('tt1160419')).toBe(true)
    expect(isValidImdbId('')).toBe(false)
    expect(isValidImdbId('javascript:alert(1)')).toBe(false)
    expect(isNoticeAccepted(NOTICE_VERSION)).toBe(true)
    expect(isNoticeAccepted(true)).toBe(false)
    expect(isNoticeAccepted(1)).toBe(false)
    expect(isNoticeAccepted(null)).toBe(false)
    expect(MAX_PICK_CARDS).toBe(4)
  })

  it('limits concurrent calls to 2 when enriching suggestions', async () => {
    let active = 0
    let maxActive = 0
    const items = [1, 2, 3, 4, 5, 6]
    const out = await mapWithConcurrency(items, 2, async (n) => {
      active += 1
      maxActive = Math.max(maxActive, active)
      await Promise.resolve()
      await new Promise((r) => setTimeout(r, 5))
      active -= 1
      return n * 10
    })
    expect(maxActive).toBe(2)
    expect(out).toEqual([10, 20, 30, 40, 50, 60])
  })

  it('drops suggestions missing from the catalog and keeps failed ones with unchecked flag', async () => {
    const list: ChatSuggestion[] = [
      { title: 'Blade Runner', year: 1982, kind: 'movie' },
      { title: 'Invented Movie', year: 2099, kind: 'movie' },
      { title: 'Alien', year: 1979, kind: 'movie' },
    ]
    const fetchTitles = vi.fn(async (req: { query: string }) => {
      if (req.query === 'Blade Runner') {
        return [makeMatch({ tmdbId: 78, title: 'Blade Runner', originalTitle: 'Blade Runner', year: 1982, overview: 'Replicantes.' })]
      }
      if (req.query === 'Invented Movie') return []
      throw { response: { status: 503 } }
    })
    const out = await enrichSuggestions(list, fetchTitles)
    expect(out.suggestions.map((s) => s.title)).toEqual(['Blade Runner', 'Alien'])
    expect(out.unchecked).toBe(true)
    expect(out.matches['Blade Runner 1982']?.overview).toBe('Replicantes.')
  })
})
