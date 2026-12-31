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
  partitionByChosenMovieYear,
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

  it('keeps an ambiguous suggestion unchanged without poster so the user chooses on click', async () => {
    const list: ChatSuggestion[] = [
      { title: 'Duna', year: 0, kind: 'unknown' },
      { title: 'Alien', year: 0, kind: 'unknown' },
    ]
    const d1984 = makeMatch({ tmdbId: 841, title: 'Duna', originalTitle: 'Dune', year: 1984 })
    const d2021 = makeMatch({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021 })
    const alien = makeMatch({ tmdbId: 348, title: 'Alien', originalTitle: 'Alien', year: 1979, kind: 'movie' })
    const fetchTitles = vi.fn(async (req: { query: string }) => {
      if (req.query === 'Duna') return [d1984, d2021]
      return [alien]
    })
    const out = await enrichSuggestions(list, fetchTitles, undefined, ['s-0', 's-1'])
    expect(out.suggestions).toEqual([
      { title: 'Duna', year: 0, kind: 'unknown' },
      { title: 'Alien', year: 1979, kind: 'movie' },
    ])
    expect(out.keys).toEqual(['s-0', 's-1'])
    expect(out.matches['Duna']).toBeUndefined()
    expect(out.matches['Alien 1979']).toEqual(alien)
    expect(out.unchecked).toBe(false)
  })

  it('preserves original suggestion keys when earlier suggestions are dropped and later ones gain a year', async () => {
    const list: ChatSuggestion[] = [
      { title: 'Ghost Film', year: 0, kind: 'unknown' },
      { title: 'Alien', year: 0, kind: 'unknown' },
    ]
    const alien = makeMatch({ tmdbId: 348, title: 'Alien', originalTitle: 'Alien', year: 1979, kind: 'movie' })
    const fetchTitles = vi.fn(async (req: { query: string }) => {
      if (req.query === 'Ghost Film') return []
      return [alien]
    })
    const out = await enrichSuggestions(list, fetchTitles, undefined, ['turn9:0', 'turn9:1'])
    expect(out.suggestions).toEqual([{ title: 'Alien', year: 1979, kind: 'movie' }])
    expect(out.keys).toEqual(['turn9:1'])
    expect(out.originYears).toEqual({ 'turn9:1': 0 })
  })

  it('keeps AI-provided suggestion year separate from catalog-added year', async () => {
    const list: ChatSuggestion[] = [
      { title: 'Ruptura', year: 0, kind: 'tv' },
      { title: 'Duna', year: 1984, kind: 'movie' },
    ]
    const ruptura = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
    const d1984 = makeMatch({ tmdbId: 841, title: 'Duna', originalTitle: 'Dune', year: 1984, kind: 'movie' })
    const fetchTitles = vi.fn(async (req: { query: string }) => (req.query === 'Ruptura' ? [ruptura] : [d1984]))
    const out = await enrichSuggestions(list, fetchTitles, undefined, ['t1:0', 't1:1'])
    expect(out.suggestions).toEqual([
      { title: 'Ruptura', year: 2022, kind: 'tv' },
      { title: 'Duna', year: 1984, kind: 'movie' },
    ])
    expect(out.originYears).toEqual({ 't1:0': 0, 't1:1': 1984 })
  })

  it('demotes wrong-year movie files to maybe while keeping yearless movies and series episodes', () => {
    const duna2021 = makeMatch({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    const movieIntent = makeIntent({ action: 'library', title: 'Duna', aliases: ['Dune'], year: 0, kind: 'movie' })
    const movieOut = partitionByChosenMovieYear(
      [{ name: 'Dune.1984.mkv' }, { name: 'Dune.2021.mkv' }, { name: 'Dune.mkv' }],
      [{ name: 'Dune.Special.mkv' }],
      movieIntent,
      duna2021,
    )
    expect(movieOut.items.map((x) => x.name)).toEqual(['Dune.2021.mkv', 'Dune.mkv'])
    expect(movieOut.maybe.map((x) => x.name)).toEqual(['Dune.Special.mkv', 'Dune.1984.mkv'])

    const blade2049 = makeMatch({ tmdbId: 335984, title: 'Blade Runner 2049', originalTitle: 'Blade Runner 2049', year: 2017, kind: 'movie' })
    const bladeOut = partitionByChosenMovieYear(
      [{ name: 'Blade.Runner.2049.2017.mkv' }, { name: 'Blade.Runner.2049.1982.mkv' }],
      [],
      makeIntent({ action: 'library', title: 'Blade Runner 2049', year: 0, kind: 'movie' }),
      blade2049,
    )
    expect(bladeOut.items.map((x) => x.name)).toEqual(['Blade.Runner.2049.2017.mkv'])
    expect(bladeOut.maybe.map((x) => x.name)).toEqual(['Blade.Runner.2049.1982.mkv'])

    const ruptura = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
    const tvOut = partitionByChosenMovieYear(
      [{ name: 'Ruptura.S02E03.2025.mkv' }],
      [],
      makeIntent({ action: 'library', title: 'Ruptura', aliases: ['Severance'], year: 0, kind: 'tv' }),
      ruptura,
      [ruptura],
    )
    expect(tvOut.items.map((x) => x.name)).toEqual(['Ruptura.S02E03.2025.mkv'])
    expect(tvOut.maybe).toEqual([])
  })

  it('demotes series library files before the chosen premiere or matching another homonym year', () => {
    const officeUk = makeMatch({ tmdbId: 2996, title: 'The Office', originalTitle: 'The Office', year: 2001, kind: 'tv' })
    const officeUs = makeMatch({ tmdbId: 2316, title: 'The Office', originalTitle: 'The Office', year: 2005, kind: 'tv' })
    const officeIntent = makeIntent({ action: 'library', title: 'The Office', aliases: [], year: 0, kind: 'tv', season: 1, episode: 1 })
    const candidates = [officeUk, officeUs]

    const usOut = partitionByChosenMovieYear(
      [
        { name: 'The.Office.2001.S01E01.mkv' },
        { name: 'The.Office.2005.S01E01.mkv' },
        { name: 'The.Office.2006.S02E01.mkv' },
        { name: 'The.Office.S01E01.mkv' },
      ],
      [],
      officeIntent,
      officeUs,
      candidates,
    )
    expect(usOut.items.map((x) => x.name)).toEqual(['The.Office.2005.S01E01.mkv', 'The.Office.2006.S02E01.mkv'])
    expect(usOut.maybe.map((x) => x.name)).toEqual(['The.Office.2001.S01E01.mkv', 'The.Office.S01E01.mkv'])

    const ukOut = partitionByChosenMovieYear(
      [
        { name: 'The.Office.2001.S01E01.mkv' },
        { name: 'The.Office.2002.S02E01.mkv' },
        { name: 'The.Office.2005.S01E01.mkv' },
        { name: 'The.Office.S01E01.mkv' },
      ],
      [],
      officeIntent,
      officeUk,
      candidates,
    )
    expect(ukOut.items.map((x) => x.name)).toEqual(['The.Office.2001.S01E01.mkv', 'The.Office.2002.S02E01.mkv'])
    expect(ukOut.maybe.map((x) => x.name)).toEqual(['The.Office.2005.S01E01.mkv', 'The.Office.S01E01.mkv'])

    const locUk = makeMatch({ tmdbId: 2996, title: 'Escritorio Britanico', originalTitle: 'The Office', year: 2001, kind: 'tv' })
    const locUs = makeMatch({ tmdbId: 2316, title: 'Escritorio Americano', originalTitle: 'The Office', year: 2005, kind: 'tv' })
    const locOut = partitionByChosenMovieYear(
      [{ name: 'The.Office.2005.S01E01.mkv' }, { name: 'The.Office.2001.S01E01.mkv' }],
      [],
      makeIntent({ action: 'library', title: 'Escritorio Britanico', aliases: ['The Office'], year: 0, kind: 'tv' }),
      locUk,
      [locUk, locUs],
    )
    expect(locOut.items.map((x) => x.name)).toEqual(['The.Office.2001.S01E01.mkv'])
    expect(locOut.maybe.map((x) => x.name)).toEqual(['The.Office.2005.S01E01.mkv'])

    const loneShow = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
    const prePremiere = partitionByChosenMovieYear(
      [{ name: 'Ruptura.2020.S01E01.mkv' }, { name: 'Ruptura.2025.S02E03.mkv' }],
      [],
      makeIntent({ action: 'library', title: 'Ruptura', aliases: ['Severance'], year: 0, kind: 'tv' }),
      loneShow,
      [loneShow],
    )
    expect(prePremiere.items.map((x) => x.name)).toEqual(['Ruptura.2025.S02E03.mkv'])
    expect(prePremiere.maybe.map((x) => x.name)).toEqual(['Ruptura.2020.S01E01.mkv'])
  })

  it('keeps originalTitle in rank candidates when present', () => {
    const candidates = toRankCandidates([
      makeMatch({ tmdbId: 1, title: 'Escritorio Britanico', originalTitle: 'The Office', year: 2001, kind: 'tv' }),
      makeMatch({ tmdbId: 2, title: 'Duna', originalTitle: '', year: 2021, kind: 'movie' }),
    ])
    expect(candidates).toEqual([
      { title: 'Escritorio Britanico', originalTitle: 'The Office', year: 2001, kind: 'tv' },
      { title: 'Duna', year: 2021, kind: 'movie' },
    ])
  })

  describe('partitionByChosenMovieYear decision matrix (choice × filename)', () => {
    const duna2021 = makeMatch({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    const duna1984 = makeMatch({ tmdbId: 841, title: 'Duna', originalTitle: 'Dune', year: 1984, kind: 'movie' })
    const ruptura2022 = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
    const officeUk = makeMatch({ tmdbId: 2996, title: 'The Office', originalTitle: 'The Office', year: 2001, kind: 'tv' })
    const officeUs = makeMatch({ tmdbId: 2316, title: 'The Office', originalTitle: 'The Office', year: 2005, kind: 'tv' })
    const watchmenMovie = makeMatch({ tmdbId: 13183, title: 'Watchmen', originalTitle: 'Watchmen', year: 2009, kind: 'movie' })
    const watchmenTv = makeMatch({ tmdbId: 79788, title: 'Watchmen', originalTitle: 'Watchmen', year: 2019, kind: 'tv' })
    const starWarsEp4 = makeMatch({ tmdbId: 11, title: 'Star Wars: Episode 4', originalTitle: 'Star Wars: Episode 4', year: 1977, kind: 'movie' })
    const fooTv2009 = makeMatch({ tmdbId: 100, title: 'Foo', originalTitle: 'Foo', year: 2009, kind: 'tv' })
    const fooMovie2015 = makeMatch({ tmdbId: 101, title: 'Foo', originalTitle: 'Foo', year: 2015, kind: 'movie' })

    const movieNoHom = { title: 'Duna', aliases: ['Dune'], chosen: duna2021, candidates: [duna2021] }
    const movieWithHom = { title: 'Duna', aliases: ['Dune'], chosen: duna2021, candidates: [duna1984, duna2021] }
    const seriesNoHom = { title: 'Ruptura', aliases: ['Severance'], chosen: ruptura2022, candidates: [ruptura2022] }
    const seriesWithHom = { title: 'The Office', aliases: [], chosen: officeUs, candidates: [officeUk, officeUs] }

    const matrix: ReadonlyArray<readonly [string, { title: string; aliases: string[]; chosen: TmdbMatch; candidates: TmdbMatch[] }, string, 'yes' | 'maybe']> = [
      // Filme sem homônimas conhecidas
      ['movie without homonyms | no year', movieNoHom, 'Dune.mkv', 'yes'],
      ['movie without homonyms | choice year', movieNoHom, 'Dune.2021.mkv', 'yes'],
      ['movie without homonyms | previous year', movieNoHom, 'Dune.2020.mkv', 'maybe'],
      ['movie without homonyms | next year', movieNoHom, 'Dune.2022.mkv', 'maybe'],
      ['movie without homonyms | different year', movieNoHom, 'Dune.1984.mkv', 'maybe'],
      ['movie without homonyms | SxxEyy without year', movieNoHom, 'Dune.S01E01.mkv', 'maybe'],
      ['movie without homonyms | SxxEyy with choice year', movieNoHom, 'Dune.2021.S01E01.mkv', 'maybe'],

      // Filme com homônimas conhecidas
      ['movie with homonyms | no year', movieWithHom, 'Dune.mkv', 'maybe'],
      ['movie with homonyms | choice year', movieWithHom, 'Dune.2021.mkv', 'yes'],
      ['movie with homonyms | previous year', movieWithHom, 'Dune.2020.mkv', 'maybe'],
      ['movie with homonyms | next year', movieWithHom, 'Dune.2022.mkv', 'maybe'],
      ['movie with homonyms | other homonym year', movieWithHom, 'Dune.1984.mkv', 'maybe'],
      ['movie with homonyms | SxxEyy without year', movieWithHom, 'Dune.S01E01.mkv', 'maybe'],
      ['movie with homonyms | SxxEyy with choice year', movieWithHom, 'Dune.2021.S01E01.mkv', 'maybe'],

      // Série sem homônimas conhecidas
      ['series without homonyms | no year', seriesNoHom, 'Ruptura.mkv', 'yes'],
      ['series without homonyms | choice year', seriesNoHom, 'Ruptura.2022.mkv', 'yes'],
      ['series without homonyms | previous year', seriesNoHom, 'Ruptura.2021.mkv', 'maybe'],
      ['series without homonyms | next year', seriesNoHom, 'Ruptura.2025.mkv', 'yes'],
      ['series without homonyms | earlier year', seriesNoHom, 'Ruptura.2019.mkv', 'maybe'],
      ['series without homonyms | SxxEyy without year', seriesNoHom, 'Ruptura.S02E03.mkv', 'yes'],
      ['series without homonyms | SxxEyy with next year', seriesNoHom, 'Ruptura.S02E03.2025.mkv', 'yes'],

      // Série com homônimas conhecidas
      ['series with homonyms | no year', seriesWithHom, 'The.Office.mkv', 'maybe'],
      ['series with homonyms | choice year', seriesWithHom, 'The.Office.2005.mkv', 'yes'],
      ['series with homonyms | previous year', seriesWithHom, 'The.Office.2004.mkv', 'maybe'],
      ['series with homonyms | next year', seriesWithHom, 'The.Office.2006.mkv', 'yes'],
      ['series with homonyms | other homonym year', seriesWithHom, 'The.Office.2001.mkv', 'maybe'],
      ['series with homonyms | SxxEyy without year', seriesWithHom, 'The.Office.S01E01.mkv', 'maybe'],
      ['series with homonyms | SxxEyy with choice year', seriesWithHom, 'The.Office.2005.S01E01.mkv', 'yes'],
      ['series with homonyms | SxxEyy with next year', seriesWithHom, 'The.Office.2006.S02E01.mkv', 'yes'],
      ['series with homonyms | SxxEyy with other homonym year', seriesWithHom, 'The.Office.2001.S01E01.mkv', 'maybe'],

      // Outros marcadores inequívocos de série e homônima filme+série
      ['movie vs 1x01', { title: 'Watchmen', aliases: [], chosen: watchmenMovie, candidates: [watchmenMovie, watchmenTv] }, 'Watchmen.1x01.mkv', 'maybe'],
      ['movie vs S01', { title: 'Watchmen', aliases: [], chosen: watchmenMovie, candidates: [watchmenMovie, watchmenTv] }, 'Watchmen.S01.mkv', 'maybe'],
      ['movie vs EP01', { title: 'Watchmen', aliases: [], chosen: watchmenMovie, candidates: [watchmenMovie, watchmenTv] }, 'Watchmen.EP01.mkv', 'maybe'],
      ['movie vs S01E01', { title: 'Watchmen', aliases: [], chosen: watchmenMovie, candidates: [watchmenMovie, watchmenTv] }, 'Watchmen.S01E01.mkv', 'maybe'],
      ['movie with tv homonym | no year no markers', { title: 'Watchmen', aliases: [], chosen: watchmenMovie, candidates: [watchmenMovie, watchmenTv] }, 'Watchmen.mkv', 'maybe'],
      ['movie with tv homonym | choice year', { title: 'Watchmen', aliases: [], chosen: watchmenMovie, candidates: [watchmenMovie, watchmenTv] }, 'Watchmen.2009.mkv', 'yes'],
      ['movie with Episode N in own title', { title: 'Star Wars: Episode 4', aliases: [], chosen: starWarsEp4, candidates: [starWarsEp4] }, 'Star.Wars.Episode.4.1977.mkv', 'yes'],
      ['series with later movie homonym | SxxEyy with movie year', { title: 'Foo', aliases: [], chosen: fooTv2009, candidates: [fooTv2009, fooMovie2015] }, 'Foo.S07E01.2015.mkv', 'yes'],
      ['series with movie homonym | no year no markers', { title: 'Foo', aliases: [], chosen: fooTv2009, candidates: [fooTv2009, fooMovie2015] }, 'Foo.mkv', 'maybe'],
      ['series with movie homonym | SxxEyy no year', { title: 'Foo', aliases: [], chosen: fooTv2009, candidates: [fooTv2009, fooMovie2015] }, 'Foo.S01E01.mkv', 'yes'],
    ]

    it.each(matrix.map(([label, cfg, filename, expected]) => ({ label, cfg, filename, expected })))(
      '$label: $filename -> $expected',
      ({ cfg, filename, expected }) => {
        const out = partitionByChosenMovieYear(
          [{ name: filename }],
          [],
          makeIntent({ action: 'library', title: cfg.title, aliases: cfg.aliases, year: 0, kind: cfg.chosen.kind }),
          cfg.chosen,
          cfg.candidates,
        )
        if (expected === 'yes') {
          expect(out.items.map((x) => x.name)).toEqual([filename])
          expect(out.maybe).toEqual([])
        } else {
          expect(out.items).toEqual([])
          expect(out.maybe.map((x) => x.name)).toEqual([filename])
        }
      },
    )
  })
})
