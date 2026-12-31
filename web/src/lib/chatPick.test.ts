import { describe, expect, it, vi, beforeEach } from 'vitest'
import type { ChatIntent, ChatSuggestion } from '../api/chat'
import type { SearchResult } from '../api/client'
import type { TmdbMatch } from '../api/tmdb'
import { searchLibraryRoundRobin } from './chat'
import {
  MAX_PICK_CARDS,
  NOTICE_VERSION,
  applyChosenLibraryTitle,
  applyChosenTitle,
  enrichSuggestions,
  identifyChosenTitle,
  isExactCatalogMatch,
  isNoticeAccepted,
  isValidImdbId,
  knownCategoryFromId,
  makeYearOrigin,
  mapWithConcurrency,
  needsOriginalTitleSearch,
  partitionByChosenMovieYear,
  pickExactCandidate,
  queryIntentForSearch,
  rankWithChosenIdentity,
  resolveUserYear,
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

type ChoiceKind = 'movie' | 'tv'
type HomonymCell = 'none' | 'earlier-movie' | 'later-movie' | 'earlier-tv' | 'later-tv'
type FileYearCell = 'no-year' | 'choice-year' | 'earlier' | 'later-unowned' | 'homonym-year'

type MatrixCell = {
  choice: ChoiceKind
  homonym: HomonymCell
  fileYear: FileYearCell
  hasMarker: boolean
  filename: string
  expected: 'yes' | 'maybe'
}

const MATRIX_CHOSEN_YEAR = 2010
const MATRIX_EARLIER_HOM_YEAR = 2005
const MATRIX_LATER_HOM_YEAR = 2019
const MATRIX_EARLIER_OTHER_YEAR = 2008
const MATRIX_LATER_OTHER_YEAR = 2015

const MATRIX_HOMONYMS: Readonly<Record<HomonymCell, TmdbMatch | null>> = {
  none: null,
  'earlier-movie': makeMatch({ tmdbId: 201, title: 'Abbey', originalTitle: 'Abbey', year: MATRIX_EARLIER_HOM_YEAR, kind: 'movie' }),
  'later-movie': makeMatch({ tmdbId: 202, title: 'Abbey', originalTitle: 'Abbey', year: MATRIX_LATER_HOM_YEAR, kind: 'movie' }),
  'earlier-tv': makeMatch({ tmdbId: 203, title: 'Abbey', originalTitle: 'Abbey', year: MATRIX_EARLIER_HOM_YEAR, kind: 'tv' }),
  'later-tv': makeMatch({ tmdbId: 204, title: 'Abbey', originalTitle: 'Abbey', year: MATRIX_LATER_HOM_YEAR, kind: 'tv' }),
}

function expectedMovieCell(homonym: HomonymCell, fileYear: FileYearCell, hasMarker: boolean): 'yes' | 'maybe' {
  if (hasMarker) return 'maybe'
  if (fileYear === 'choice-year') return 'yes'
  return fileYear === 'no-year' && homonym === 'none' ? 'yes' : 'maybe'
}

function expectedSeriesCell(homonym: HomonymCell, fileYear: FileYearCell, hasMarker: boolean): 'yes' | 'maybe' {
  const hasTvHomonym = homonym === 'earlier-tv' || homonym === 'later-tv'
  if (fileYear === 'earlier') return 'maybe'
  if (fileYear === 'choice-year') return 'yes'
  if (hasTvHomonym) return 'maybe'
  if (fileYear === 'no-year') return homonym === 'none' || hasMarker ? 'yes' : 'maybe'
  // buildFullMatrixCells uses S01E01: season 1 with a later year may be an unlisted remake.
  return 'maybe'
}

function expectedFullCell(choice: ChoiceKind, homonym: HomonymCell, fileYear: FileYearCell, hasMarker: boolean): 'yes' | 'maybe' {
  if (choice === 'movie') return expectedMovieCell(homonym, fileYear, hasMarker)
  return expectedSeriesCell(homonym, fileYear, hasMarker)
}

function yearSuffixForCell(fileYear: FileYearCell, homMatch: TmdbMatch | null): string {
  const byCell: Record<FileYearCell, string> = {
    'no-year': '',
    'choice-year': `.${MATRIX_CHOSEN_YEAR}`,
    earlier: `.${MATRIX_EARLIER_OTHER_YEAR}`,
    'later-unowned': `.${MATRIX_LATER_OTHER_YEAR}`,
    'homonym-year': homMatch ? `.${homMatch.year}` : '',
  }
  return byCell[fileYear]
}

function buildFullMatrixCells(): MatrixCell[] {
  const choices: readonly ChoiceKind[] = ['movie', 'tv']
  const homonyms: readonly HomonymCell[] = ['none', 'earlier-movie', 'later-movie', 'earlier-tv', 'later-tv']
  const fileYears: readonly FileYearCell[] = ['no-year', 'choice-year', 'earlier', 'later-unowned', 'homonym-year']

  return choices.flatMap((choice) => (
    homonyms.flatMap((homonym) => {
      const homMatch = MATRIX_HOMONYMS[homonym]
      const validYears = fileYears.filter((fileYear) => fileYear !== 'homonym-year' || homMatch !== null)
      return validYears.flatMap((fileYear) => {
        const yearPart = yearSuffixForCell(fileYear, homMatch)
        return [false, true].map((hasMarker): MatrixCell => ({
          choice,
          homonym,
          fileYear,
          hasMarker,
          filename: `Abbey${hasMarker ? '.S01E01' : ''}${yearPart}.mkv`,
          expected: expectedFullCell(choice, homonym, fileYear, hasMarker),
        }))
      })
    })
  ))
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

    const withSeriesYear = applyChosenLibraryTitle(
      makeIntent({ action: 'library', title: 'Ruptura', aliases: [], year: 2022, kind: 'tv', season: 2, episode: 4 }),
      chosen,
    )
    expect(withSeriesYear.year).toBe(0)

    const withEpisodeYear = applyChosenLibraryTitle(
      makeIntent({ action: 'library', title: 'Ruptura', aliases: [], year: 2025, kind: 'tv', season: 2, episode: 4 }),
      chosen,
    )
    expect(withEpisodeYear.year).toBe(2025)

    const duna = makeMatch({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    const withMovieYear = applyChosenLibraryTitle(
      makeIntent({ action: 'library', title: 'Duna', aliases: [], year: 2021, kind: 'movie' }),
      duna,
    )
    expect(withMovieYear.year).toBe(2021)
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

  it.each([
    ['numeric -> spelled-out', 'Duna 2', 'Duna: Parte Dois', 'Dune: Part Two'],
    ['roman numeral -> spelled-out', 'Duna II', 'Duna: Parte Dois', 'Dune: Part Two'],
    ['part + roman -> spelled-out', 'Duna: Parte II', 'Duna: Parte Dois', 'Dune: Part Two'],
    ['spelled-out -> numeric', 'Duna: Parte Dois', 'Duna 2', 'Dune 2'],
    ['english numeric -> originalTitle', 'Dune 2', 'Duna: Parte Dois', 'Dune: Part Two'],
  ])('keeps suggestion with recognizable title variant as ambiguous (%s)', async (_label, suggested, title, originalTitle) => {
    const candidate = makeMatch({ tmdbId: 693134, title, originalTitle, year: 2024, kind: 'movie' })
    const list: ChatSuggestion[] = [{ title: suggested, year: 2024, kind: 'movie' }]
    const out = await enrichSuggestions(list, async () => [candidate])
    expect(out.suggestions).toEqual(list)
    expect(out.filteredEmpty).toBe(false)
    expect(out.matches[`${suggested} 2024`]).toBeUndefined()
    expect(out.unchecked).toBe(false)
  })

  it('drops suggestion when catalog only returns a sequel or unrelated title', async () => {
    const list: ChatSuggestion[] = [{ title: 'Duna', year: 2024, kind: 'movie' }]
    const sequel = makeMatch({ tmdbId: 693134, title: 'Duna: Parte Dois', originalTitle: 'Dune: Part Two', year: 2024, kind: 'movie' })
    const out = await enrichSuggestions(list, async () => [sequel])
    expect(out.suggestions).toEqual([])
    expect(out.filteredEmpty).toBe(true)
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
    expect(usOut.items.map((x) => x.name)).toEqual(['The.Office.2005.S01E01.mkv'])
    expect(usOut.maybe.map((x) => x.name)).toEqual(['The.Office.2001.S01E01.mkv', 'The.Office.2006.S02E01.mkv', 'The.Office.S01E01.mkv'])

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
    expect(ukOut.items.map((x) => x.name)).toEqual(['The.Office.2001.S01E01.mkv'])
    expect(ukOut.maybe.map((x) => x.name)).toEqual(['The.Office.2002.S02E01.mkv', 'The.Office.2005.S01E01.mkv', 'The.Office.S01E01.mkv'])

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
      ['series without homonyms | next year', seriesNoHom, 'Ruptura.2025.mkv', 'maybe'],
      ['series without homonyms | earlier year', seriesNoHom, 'Ruptura.2019.mkv', 'maybe'],
      ['series without homonyms | SxxEyy without year', seriesNoHom, 'Ruptura.S02E03.mkv', 'yes'],
      ['series without homonyms | SxxEyy with next year', seriesNoHom, 'Ruptura.S02E03.2025.mkv', 'yes'],

      // Série com homônimas conhecidas
      ['series with homonyms | no year', seriesWithHom, 'The.Office.mkv', 'maybe'],
      ['series with homonyms | choice year', seriesWithHom, 'The.Office.2005.mkv', 'yes'],
      ['series with homonyms | previous year', seriesWithHom, 'The.Office.2004.mkv', 'maybe'],
      ['series with homonyms | next year', seriesWithHom, 'The.Office.2006.mkv', 'maybe'],
      ['series with homonyms | other homonym year', seriesWithHom, 'The.Office.2001.mkv', 'maybe'],
      ['series with homonyms | SxxEyy without year', seriesWithHom, 'The.Office.S01E01.mkv', 'maybe'],
      ['series with homonyms | SxxEyy with choice year', seriesWithHom, 'The.Office.2005.S01E01.mkv', 'yes'],
      ['series with homonyms | SxxEyy with next year', seriesWithHom, 'The.Office.2006.S02E01.mkv', 'maybe'],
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
      ['series with later movie homonym | movie year without markers', { title: 'Foo', aliases: [], chosen: fooTv2009, candidates: [fooTv2009, fooMovie2015] }, 'Foo.2015.mkv', 'maybe'],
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

    const fullCells = buildFullMatrixCells()

    it('generates all 96 valid cells of choice × homonym × filename year × SxxEyy', () => {
      expect(fullCells).toHaveLength(96)
    })

    it.each(fullCells)(
      'full matrix: $choice | hom=$homonym | year=$fileYear | SxxEyy=$hasMarker ($filename) -> $expected',
      ({ choice, homonym, filename, expected }) => {
        const chosen = makeMatch({ tmdbId: 200, title: 'Abbey', originalTitle: 'Abbey', year: MATRIX_CHOSEN_YEAR, kind: choice })
        const homMatch = MATRIX_HOMONYMS[homonym]
        const candidates = homMatch ? [chosen, homMatch] : [chosen]
        const out = partitionByChosenMovieYear(
          [{ name: filename }],
          [],
          makeIntent({ action: 'library', title: 'Abbey', aliases: [], year: 0, kind: choice }),
          chosen,
          candidates,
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

  describe('explicit kind × filtered catalog matrix', () => {
    const abbeyTv = makeMatch({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
    const abbeyMovie = makeMatch({ tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie' })

    const cases: ReadonlyArray<{
      label: string
      userKind: ChatIntent['kind']
      userYear: number
      candidates: TmdbMatch[]
      chosen: TmdbMatch
      filename: string
      expected: 'yes' | 'maybe'
    }> = [
      { label: 'tv+year, filtered catalog | later movie year no marker', userKind: 'tv', userYear: 2010, candidates: [abbeyTv], chosen: abbeyTv, filename: 'Downton.Abbey.2019.mkv', expected: 'maybe' },
      { label: 'tv+year, filtered catalog | later year with S01E01 (possible remake)', userKind: 'tv', userYear: 2010, candidates: [abbeyTv], chosen: abbeyTv, filename: 'Downton.Abbey.S01E01.2019.mkv', expected: 'maybe' },
      { label: 'tv+year, filtered catalog | later year with S02E03', userKind: 'tv', userYear: 2010, candidates: [abbeyTv], chosen: abbeyTv, filename: 'Downton.Abbey.S02E03.2019.mkv', expected: 'yes' },
      { label: 'tv+year, filtered catalog | later year with Temporada 1 (possible remake)', userKind: 'tv', userYear: 2010, candidates: [abbeyTv], chosen: abbeyTv, filename: 'Downton.Abbey.Temporada.1.2019.mkv', expected: 'maybe' },
      { label: 'tv+year, filtered catalog | later year with 1ª temporada (possible remake)', userKind: 'tv', userYear: 2010, candidates: [abbeyTv], chosen: abbeyTv, filename: 'Downton.Abbey.1ª.temporada.2019.mkv', expected: 'maybe' },
      { label: 'tv+year, filtered catalog | later year with EP01 (no later season)', userKind: 'tv', userYear: 2010, candidates: [abbeyTv], chosen: abbeyTv, filename: 'Downton.Abbey.EP01.2019.mkv', expected: 'maybe' },
      { label: 'tv+year, filtered catalog | premiere year no marker', userKind: 'tv', userYear: 2010, candidates: [abbeyTv], chosen: abbeyTv, filename: 'Downton.Abbey.2010.mkv', expected: 'yes' },
      { label: 'tv+year, filtered catalog | no year no marker', userKind: 'tv', userYear: 2010, candidates: [abbeyTv], chosen: abbeyTv, filename: 'Downton.Abbey.mkv', expected: 'yes' },
      { label: 'tv no year, filtered catalog | later year no marker', userKind: 'tv', userYear: 0, candidates: [abbeyTv], chosen: abbeyTv, filename: 'Downton.Abbey.2019.mkv', expected: 'maybe' },
      { label: 'tv no year, filtered catalog | later year with S01E01 (possible remake)', userKind: 'tv', userYear: 0, candidates: [abbeyTv], chosen: abbeyTv, filename: 'Downton.Abbey.S01E01.2019.mkv', expected: 'maybe' },
      { label: 'tv no year, filtered catalog | later year with S02E03', userKind: 'tv', userYear: 0, candidates: [abbeyTv], chosen: abbeyTv, filename: 'Downton.Abbey.S02E03.2019.mkv', expected: 'yes' },
      { label: 'tv no year, filtered catalog | no year no marker', userKind: 'tv', userYear: 0, candidates: [abbeyTv], chosen: abbeyTv, filename: 'Downton.Abbey.mkv', expected: 'yes' },
      { label: 'unknown kind, unfiltered catalog | tv chosen | later movie year no marker', userKind: 'unknown', userYear: 0, candidates: [abbeyTv, abbeyMovie], chosen: abbeyTv, filename: 'Downton.Abbey.2019.mkv', expected: 'maybe' },
      { label: 'unknown kind, unfiltered catalog | tv chosen | later year with S01E01 (possible remake)', userKind: 'unknown', userYear: 0, candidates: [abbeyTv, abbeyMovie], chosen: abbeyTv, filename: 'Downton.Abbey.S01E01.2019.mkv', expected: 'maybe' },
      { label: 'unknown kind, unfiltered catalog | tv chosen | later year with S02E03', userKind: 'unknown', userYear: 0, candidates: [abbeyTv, abbeyMovie], chosen: abbeyTv, filename: 'Downton.Abbey.S02E03.2019.mkv', expected: 'yes' },
      { label: 'unknown kind, unfiltered catalog | tv chosen | no year no marker', userKind: 'unknown', userYear: 0, candidates: [abbeyTv, abbeyMovie], chosen: abbeyTv, filename: 'Downton.Abbey.mkv', expected: 'maybe' },
      { label: 'movie+year, filtered catalog | matching year', userKind: 'movie', userYear: 2019, candidates: [abbeyMovie], chosen: abbeyMovie, filename: 'Downton.Abbey.2019.mkv', expected: 'yes' },
      // Isolated stage-2 check: partitionByChosenMovieYear alone demotes 2010 to maybe if it receives it.
      // In the integrated flow (searchLibraryRoundRobin -> partitionByChosenMovieYear), libraryFit discards
      // Downton.Abbey.2010.mkv at stage 1 whenever the user explicitly asked for year 2019 (tested below).
      { label: 'movie+year, filtered catalog (stage 2 isolated) | other year', userKind: 'movie', userYear: 2019, candidates: [abbeyMovie], chosen: abbeyMovie, filename: 'Downton.Abbey.2010.mkv', expected: 'maybe' },
      { label: 'movie+year, filtered catalog | SxxEyy marker', userKind: 'movie', userYear: 2019, candidates: [abbeyMovie], chosen: abbeyMovie, filename: 'Downton.Abbey.S01E01.2019.mkv', expected: 'maybe' },
      { label: 'movie+year, filtered catalog | no year no marker', userKind: 'movie', userYear: 2019, candidates: [abbeyMovie], chosen: abbeyMovie, filename: 'Downton.Abbey.mkv', expected: 'yes' },
      { label: 'unknown kind, unfiltered catalog | movie chosen | no year no marker', userKind: 'unknown', userYear: 0, candidates: [abbeyTv, abbeyMovie], chosen: abbeyMovie, filename: 'Downton.Abbey.mkv', expected: 'maybe' },
      { label: 'unknown kind, unfiltered catalog | movie chosen | matching year', userKind: 'unknown', userYear: 0, candidates: [abbeyTv, abbeyMovie], chosen: abbeyMovie, filename: 'Downton.Abbey.2019.mkv', expected: 'yes' },
    ]

    it.each(cases)('$label: $filename -> $expected', ({ userKind, userYear, candidates, chosen, filename, expected }) => {
      const intent = makeIntent({ action: 'library', title: 'Downton Abbey', aliases: [], year: userYear, kind: userKind })
      const effective = applyChosenLibraryTitle(intent, chosen)
      const out = partitionByChosenMovieYear([{ name: filename }], [], effective, chosen, candidates)
      if (expected === 'yes') {
        expect(out.items.map((x) => x.name)).toEqual([filename])
        expect(out.maybe).toEqual([])
      } else {
        expect(out.items).toEqual([])
        expect(out.maybe.map((x) => x.name)).toEqual([filename])
      }
    })

    it('integrated two-stage flow: stage 1 (libraryFit) drops 2010 file when user asked movie 2019, while no-year pick reaches stage 2 as maybe', async () => {
      const fetchPage = vi.fn(async () => ({
        items: [{ id: 'da2010', kind: 'local' as const, infoHash: 'aaa', name: 'Downton.Abbey.2010.mkv', size: 1024, status: 'completed' }],
        total: 1,
      }))

      // Explicit year 2019: stage 1 (libraryFit) discards 2010 before stage 2 runs.
      const explicitEffective = applyChosenLibraryTitle(
        makeIntent({ action: 'library', title: 'Downton Abbey', aliases: [], year: 2019, kind: 'movie' }),
        abbeyMovie,
      )
      const explicitFound = await searchLibraryRoundRobin(explicitEffective, fetchPage)
      expect(explicitFound.items).toEqual([])
      expect(explicitFound.maybe).toEqual([])
      const explicitChecked = partitionByChosenMovieYear(
        explicitFound.items, explicitFound.maybe, explicitEffective, abbeyMovie, [abbeyMovie],
      )
      expect(explicitChecked.items).toEqual([])
      expect(explicitChecked.maybe).toEqual([])

      // No user year + movie pick: stage 1 lets 2010 through, stage 2 demotes it to maybe.
      const noYearEffective = applyChosenLibraryTitle(
        makeIntent({ action: 'library', title: 'Downton Abbey', aliases: [], year: 0, kind: 'unknown' }),
        abbeyMovie,
      )
      const noYearFound = await searchLibraryRoundRobin(noYearEffective, fetchPage)
      expect(noYearFound.items.map((x) => x.name)).toEqual(['Downton.Abbey.2010.mkv'])
      const noYearChecked = partitionByChosenMovieYear(
        noYearFound.items, noYearFound.maybe, noYearEffective, abbeyMovie, [abbeyTv, abbeyMovie],
      )
      expect(noYearChecked.items).toEqual([])
      expect(noYearChecked.maybe.map((x) => x.name)).toEqual(['Downton.Abbey.2010.mkv'])
    })
  })

  describe('chosen identity requirement for library confirmation', () => {
    const hp1 = makeMatch({
      tmdbId: 671,
      title: 'Harry Potter e a Pedra Filosofal',
      originalTitle: "Harry Potter and the Philosopher's Stone",
      year: 2001,
      kind: 'movie',
    })
    const hp2 = makeMatch({
      tmdbId: 672,
      title: 'Harry Potter e a Câmara Secreta',
      originalTitle: 'Harry Potter and the Chamber of Secrets',
      year: 2002,
      kind: 'movie',
    })
    const dunaPart2 = makeMatch({
      tmdbId: 693134,
      title: 'Duna: Parte Dois',
      originalTitle: 'Dune: Part Two',
      year: 2024,
      kind: 'movie',
    })
    const duna2021 = makeMatch({
      tmdbId: 438631,
      title: 'Duna',
      originalTitle: 'Dune',
      year: 2021,
      kind: 'movie',
    })

    it('demotes a file matching only the generic request when a specific franchise entry is chosen', () => {
      const intent = makeIntent({ action: 'library', title: 'Harry Potter', aliases: [], year: 0, kind: 'unknown' })
      for (const chosen of [hp1, hp2]) {
        const effective = applyChosenLibraryTitle(intent, chosen)
        const out = partitionByChosenMovieYear(
          [{ name: 'Harry.Potter.1.mkv' }],
          [],
          effective,
          chosen,
          [hp1, hp2],
        )
        expect(out.items).toEqual([])
        expect(out.maybe.map((x) => x.name)).toEqual(['Harry.Potter.1.mkv'])
      }

      const effectiveHp2 = applyChosenLibraryTitle(intent, hp2)
      const hp2Out = partitionByChosenMovieYear(
        [
          { name: 'Harry.Potter.e.a.Camara.Secreta.2002.mkv' },
          { name: 'Harry.Potter.and.the.Chamber.of.Secrets.2002.mkv' },
          { name: 'Harry.Potter.1.mkv' },
        ],
        [],
        effectiveHp2,
        hp2,
        [hp1, hp2],
      )
      expect(hp2Out.items.map((x) => x.name)).toEqual([
        'Harry.Potter.e.a.Camara.Secreta.2002.mkv',
        'Harry.Potter.and.the.Chamber.of.Secrets.2002.mkv',
      ])
      expect(hp2Out.maybe.map((x) => x.name)).toEqual(['Harry.Potter.1.mkv'])
    })

    it('keeps confirmations when chosen title equals request and when user aliases are recognized variants', () => {
      const exactRequest = applyChosenLibraryTitle(
        makeIntent({ action: 'library', title: 'Harry Potter e a Câmara Secreta', aliases: ['Harry Potter'], kind: 'movie' }),
        hp2,
      )
      const exactOut = partitionByChosenMovieYear(
        [
          { name: 'Harry.Potter.e.a.Camara.Secreta.2002.mkv' },
          { name: 'Harry.Potter.1.mkv' },
        ],
        [],
        exactRequest,
        hp2,
        [hp2],
      )
      expect(exactOut.items.map((x) => x.name)).toEqual(['Harry.Potter.e.a.Camara.Secreta.2002.mkv'])
      expect(exactOut.maybe.map((x) => x.name)).toEqual(['Harry.Potter.1.mkv'])

      const variantIntent = applyChosenLibraryTitle(
        makeIntent({ action: 'library', title: 'Duna 2', aliases: ['Dune 2'], kind: 'movie' }),
        dunaPart2,
      )
      const variantOut = partitionByChosenMovieYear(
        [
          { name: 'Duna.2.2024.mkv' },
          { name: 'Dune.2.2024.mkv' },
          { name: 'Duna.Parte.Dois.2024.mkv' },
          { name: 'Duna.2024.mkv' },
        ],
        [],
        variantIntent,
        dunaPart2,
        [dunaPart2],
      )
      expect(variantOut.items.map((x) => x.name)).toEqual([
        'Duna.2.2024.mkv',
        'Dune.2.2024.mkv',
        'Duna.Parte.Dois.2024.mkv',
      ])
      expect(variantOut.maybe.map((x) => x.name)).toEqual(['Duna.2024.mkv'])
    })

    it('demotes files matching only an unrecognized alias and still enforces identity when chosen year is 0', () => {
      const extraAliasIntent = applyChosenLibraryTitle(
        makeIntent({ action: 'library', title: 'Duna', aliases: ['Arrakis'], kind: 'movie' }),
        duna2021,
      )
      const aliasOut = partitionByChosenMovieYear(
        [{ name: 'Arrakis.2021.mkv' }, { name: 'Dune.2021.mkv' }],
        [],
        extraAliasIntent,
        duna2021,
        [duna2021],
      )
      expect(aliasOut.items.map((x) => x.name)).toEqual(['Dune.2021.mkv'])
      expect(aliasOut.maybe.map((x) => x.name)).toEqual(['Arrakis.2021.mkv'])

      const hp2NoYear = makeMatch({ ...hp2, year: 0 })
      const noYearOut = partitionByChosenMovieYear(
        [{ name: 'Harry.Potter.1.mkv' }, { name: 'Harry.Potter.e.a.Camara.Secreta.mkv' }],
        [],
        applyChosenLibraryTitle(makeIntent({ action: 'library', title: 'Harry Potter', aliases: [] }), hp2NoYear),
        hp2NoYear,
        [hp2NoYear],
      )
      expect(noYearOut.items.map((x) => x.name)).toEqual(['Harry.Potter.e.a.Camara.Secreta.mkv'])
      expect(noYearOut.maybe.map((x) => x.name)).toEqual(['Harry.Potter.1.mkv'])
    })
  })

  describe('queryIntentForSearch', () => {
    it('omits catalog year for series without user year while keeping it for movies and explicit-year series', () => {
      const bbChosen = makeMatch({ tmdbId: 1396, title: 'Breaking Bad', originalTitle: 'Breaking Bad', year: 2008, kind: 'tv' })
      const bbApplied = applyChosenTitle(makeIntent({ title: 'Breaking Bad', year: 0, kind: 'unknown' }), bbChosen).intent
      expect(queryIntentForSearch(bbApplied, 0).year).toBe(0)
      expect(queryIntentForSearch(bbApplied, 2008).year).toBe(2008)

      const dunaChosen = makeMatch({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
      const dunaApplied = applyChosenTitle(makeIntent({ title: 'Duna', year: 0, kind: 'unknown' }), dunaChosen).intent
      expect(queryIntentForSearch(dunaApplied, 0).year).toBe(2021)

      const rupturaChosen = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
      const rupturaApplied = applyChosenTitle(makeIntent({ title: 'Ruptura', year: 0, kind: 'tv' }), rupturaChosen).intent
      const queryIntent = queryIntentForSearch(rupturaApplied, 0)
      const emptyRanked = rankWithChosenIdentity([], rupturaApplied, [], toRankCandidates([rupturaChosen]))
      expect(needsOriginalTitleSearch(emptyRanked, queryIntent, 'Ruptura', 'Severance')).toBe('Severance')
    })
  })

  describe('homonymous series and country code guards', () => {
    const officeUk = makeMatch({ tmdbId: 2996, title: 'The Office', originalTitle: 'The Office', year: 2001, kind: 'tv' })
    const officeUs = makeMatch({ tmdbId: 2316, title: 'The Office', originalTitle: 'The Office', year: 2005, kind: 'tv' })

    it('requires the chosen premiere year (and no other homonym year) when another homonymous series is known', () => {
      const intent = makeIntent({ action: 'library', title: 'The Office', year: 2001, kind: 'tv' })
      const out = partitionByChosenMovieYear(
        [
          { name: 'The.Office.2001.S01E01.mkv' },
          { name: 'The.Office.2001.2005.S01E01.mkv' },
          { name: 'The.Office.2002.S02E01.mkv' },
          { name: 'The.Office.2006.S02E01.mkv' },
          { name: 'The.Office.US.S03E01.2006.mkv' },
          { name: 'The.Office.S01E01.mkv' },
        ],
        [],
        applyChosenLibraryTitle(intent, officeUk),
        officeUk,
        [officeUk, officeUs],
      )
      expect(out.items.map((x) => x.name)).toEqual(['The.Office.2001.S01E01.mkv'])
      expect(out.maybe.map((x) => x.name)).toEqual([
        'The.Office.2001.2005.S01E01.mkv',
        'The.Office.2002.S02E01.mkv',
        'The.Office.2006.S02E01.mkv',
        'The.Office.US.S03E01.2006.mkv',
        'The.Office.S01E01.mkv',
      ])
    })

    it.each([
      'The.Office.US.S01E01.2005.mkv',
      'The.Office.US.S01E01.2001.mkv',
      'The.Office.(UK)-S01E01.2001.mkv',
      'The.Office_[AU]_2001.S01E01.mkv',
      'The.Office/NZ/S01E01.2001.mkv',
      'The Office nz S01E01 2001.mkv',
      'The.Office.us.2001.mkv',
    ])('demotes %s to maybe even when catalog returns only one series version', (filename) => {
      const out = partitionByChosenMovieYear(
        [{ name: filename }],
        [],
        makeIntent({ action: 'library', title: 'The Office', year: 0, kind: 'tv' }),
        officeUk,
        [officeUk],
      )
      expect(out.items).toEqual([])
      expect(out.maybe.map((x) => x.name)).toEqual([filename])
    })

    it('allows country codes present in chosen, original, or requested title and ignores non-isolated or accented substrings', () => {
      const lastOfUs = makeMatch({ tmdbId: 100088, title: 'The Last of Us', originalTitle: 'The Last of Us', year: 2023, kind: 'tv' })
      const louOut = partitionByChosenMovieYear(
        [{ name: 'The.Last.of.Us.S01E01.2023.mkv' }, { name: 'The.Last.of.Us.UK.S01E01.2023.mkv' }],
        [],
        makeIntent({ action: 'library', title: 'The Last of Us', year: 0, kind: 'tv' }),
        lastOfUs,
        [lastOfUs],
      )
      expect(louOut.items.map((x) => x.name)).toEqual(['The.Last.of.Us.S01E01.2023.mkv'])
      expect(louOut.maybe.map((x) => x.name)).toEqual(['The.Last.of.Us.UK.S01E01.2023.mkv'])

      const askedWithUs = partitionByChosenMovieYear(
        [{ name: 'The.Office.US.S01E01.2005.mkv' }, { name: 'The.Office.US.UK.S01E01.2005.mkv' }],
        [],
        makeIntent({ action: 'library', title: 'The Office US', year: 0, kind: 'tv' }),
        officeUs,
        [officeUs],
      )
      expect(askedWithUs.items.map((x) => x.name)).toEqual(['The.Office.US.S01E01.2005.mkv'])
      expect(askedWithUs.maybe.map((x) => x.name)).toEqual(['The.Office.US.UK.S01E01.2005.mkv'])

      const officeWithOrigUs = makeMatch({ tmdbId: 2316, title: 'Escritorio', originalTitle: 'The Office (US)', year: 2005, kind: 'tv' })
      const origOut = partitionByChosenMovieYear(
        [{ name: 'The.Office.US.S01E01.2005.mkv' }],
        [],
        applyChosenLibraryTitle(makeIntent({ action: 'library', title: 'Escritorio', year: 0, kind: 'tv' }), officeWithOrigUs),
        officeWithOrigUs,
        [officeWithOrigUs],
      )
      expect(origOut.items.map((x) => x.name)).toEqual(['The.Office.US.S01E01.2005.mkv'])

      const augustShow = makeMatch({ tmdbId: 500, title: 'August', originalTitle: 'August', year: 2022, kind: 'tv' })
      const accentedOut = partitionByChosenMovieYear(
        [{ name: 'August.S01E01.2022.mkv' }],
        [],
        makeIntent({ action: 'library', title: 'August', year: 0, kind: 'tv' }),
        augustShow,
        [augustShow],
      )
      expect(accentedOut.items.map((x) => x.name)).toEqual(['August.S01E01.2022.mkv'])

      const portugueseWord = makeMatch({ tmdbId: 501, title: 'Éus', originalTitle: 'Éus', year: 2022, kind: 'tv' })
      const ptOut = partitionByChosenMovieYear(
        [{ name: 'Éus.S01E01.2022.mkv' }],
        [],
        makeIntent({ action: 'library', title: 'Éus', year: 0, kind: 'tv' }),
        portugueseWord,
        [portugueseWord],
      )
      expect(ptOut.items.map((x) => x.name)).toEqual(['Éus.S01E01.2022.mkv'])
    })

    it('demotes ambiguous homonymous series and unexpected country codes from serve in rankWithChosenIdentity', () => {
      const applied = applyChosenTitle(
        makeIntent({ action: 'search', title: 'The Office', year: 2001, kind: 'tv' }),
        officeUk,
      )
      const rankedBoth = rankWithChosenIdentity(
        [
          makeRelease('The.Office.2001.S01E01.1080p', { categoryId: 5000 }),
          makeRelease('The.Office.2006.S02E01.1080p', { categoryId: 5000 }),
          makeRelease('The.Office.US.S03E01.2006.1080p', { categoryId: 5000 }),
        ],
        applied.intent,
        applied.extraAliases,
        toRankCandidates([officeUk, officeUs]),
        'The Office',
      )
      expect(rankedBoth.serve.map((r) => r.title)).toEqual(['The.Office.2001.S01E01.1080p'])
      expect(rankedBoth.uncertain.map((r) => r.title).sort()).toEqual([
        'The.Office.2006.S02E01.1080p',
        'The.Office.US.S03E01.2006.1080p',
      ])

      const rankedSingle = rankWithChosenIdentity(
        [
          makeRelease('The.Office.2001.S01E01.1080p', { categoryId: 5000 }),
          makeRelease('The.Office.US.S01E01.2005.1080p', { categoryId: 5000 }),
          makeRelease('The.Office.UK.2001.1080p', { categoryId: 5000 }),
        ],
        applied.intent,
        applied.extraAliases,
        toRankCandidates([officeUk]),
        'The Office',
      )
      expect(rankedSingle.serve.map((r) => r.title)).toEqual(['The.Office.2001.S01E01.1080p'])
      expect(rankedSingle.uncertain.map((r) => r.title).sort()).toEqual([
        'The.Office.UK.2001.1080p',
        'The.Office.US.S01E01.2005.1080p',
      ])
    })

    it('demotes series results with a different year without a later season marker to uncertain even without categoryId', () => {
      const abbeyTv = makeMatch({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
      const abbeyMovie = makeMatch({ tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie' })
      const applied = applyChosenTitle(
        makeIntent({ action: 'search', title: 'Downton Abbey', year: 2010, kind: 'tv' }),
        abbeyTv,
      )
      const ranked = rankWithChosenIdentity(
        [
          makeRelease('Downton.Abbey.2019.1080p', { categoryId: 0, category: 'Movies' }),
          makeRelease('Downton.Abbey.2010.1080p', { categoryId: 0, category: '' }),
          makeRelease('Downton.Abbey.S01E01.2019.1080p', { categoryId: 0, category: '' }),
          makeRelease('Downton.Abbey.S02E03.2019.1080p', { categoryId: 0, category: '' }),
          makeRelease('Downton.Abbey.Temporada.1.2019.1080p', { categoryId: 0, category: '' }),
          makeRelease('Downton.Abbey.EP01.2019.1080p', { categoryId: 0, category: '' }),
          makeRelease('Downton.Abbey.1080p', { categoryId: 0, category: 'Movies', cached: true }),
        ],
        applied.intent,
        applied.extraAliases,
        toRankCandidates([abbeyTv, abbeyMovie]),
      )
      expect(ranked.serve.map((r) => r.title).sort()).toEqual([
        'Downton.Abbey.2010.1080p',
        'Downton.Abbey.S02E03.2019.1080p',
      ])
      expect(ranked.uncertain.map((r) => r.title).sort()).toEqual([
        'Downton.Abbey.1080p',
        'Downton.Abbey.2019.1080p',
        'Downton.Abbey.EP01.2019.1080p',
        'Downton.Abbey.S01E01.2019.1080p',
        'Downton.Abbey.Temporada.1.2019.1080p',
      ])
      expect(ranked.uncertain.find((r) => r.title === 'Downton.Abbey.2019.1080p')?.rank.reason).toBe('oddYear')
      expect(ranked.uncertain.find((r) => r.title === 'Downton.Abbey.S01E01.2019.1080p')?.rank.reason).toBe('oddYear')
      expect(ranked.uncertain.find((r) => r.title === 'Downton.Abbey.1080p')?.rank.reason).toBe('noYear')

      const rankedOnlyTv = rankWithChosenIdentity(
        [makeRelease('Downton.Abbey.2019.1080p', { categoryId: 0, category: '' })],
        applied.intent,
        applied.extraAliases,
        toRankCandidates([abbeyTv]),
      )
      expect(rankedOnlyTv.serve).toEqual([])
      expect(rankedOnlyTv.uncertain.map((r) => r.title)).toEqual(['Downton.Abbey.2019.1080p'])
    })

    it('keeps Downton Abbey 2019 in TV categoryId 5000 as serve when no other TV homonym exists', () => {
      const abbeyTv = makeMatch({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
      const applied = applyChosenTitle(
        makeIntent({ action: 'search', title: 'Downton Abbey', year: 2010, kind: 'tv' }),
        abbeyTv,
      )
      const ranked = rankWithChosenIdentity(
        [makeRelease('Downton.Abbey.2019.1080p', { categoryId: 5000, category: 'TV' })],
        applied.intent,
        applied.extraAliases,
        toRankCandidates([abbeyTv]),
      )
      expect(ranked.serve.map((r) => r.title)).toEqual(['Downton.Abbey.2019.1080p'])
    })
  })

  describe('unified identity matrix (library and search agree)', () => {
    const chosenYear = 2010
    const homYear = 2019
    const otherLaterYear = 2015
    type MarkerCell = 'none' | 'S01E01' | 'S02E03'
    type CatCell = 0 | 5000 | 2000
    type NameYearCell = 'none' | 'choice' | 'homonym' | 'other'
    type HomCell = 'none' | 'movie' | 'tv'

    const homMatches: Readonly<Record<HomCell, TmdbMatch | null>> = {
      none: null,
      movie: makeMatch({ tmdbId: 301, title: 'Abbey', originalTitle: 'Abbey', year: homYear, kind: 'movie' }),
      tv: makeMatch({ tmdbId: 302, title: 'Abbey', originalTitle: 'Abbey', year: homYear, kind: 'tv' }),
    }

    function expectedUnified(
      choice: ChoiceKind,
      homonym: HomCell,
      nameYear: NameYearCell,
      marker: MarkerCell,
      category: CatCell,
    ): boolean {
      if (choice === 'movie') {
        if (marker !== 'none' || category === 5000) return false
        if (nameYear === 'choice') return true
        return nameYear === 'none' && homonym === 'none'
      }
      if (marker === 'none' && category === 2000) return false
      if (homonym === 'tv') return nameYear === 'choice'
      if (nameYear === 'choice') return true
      if (nameYear === 'none') {
        return homonym !== 'movie' || marker !== 'none' || category === 5000
      }
      // Later year (homonym or other) with no other TV homonym:
      if (marker === 'S02E03') return true
      if (marker === 'S01E01') return false
      return category === 5000
    }

    const unifiedCells = (['movie', 'tv'] as const).flatMap((choice) => (
      (['none', 'movie', 'tv'] as const).flatMap((homonym) => {
        const nameYears: readonly NameYearCell[] = homonym === 'none'
          ? ['none', 'choice', 'other']
          : ['none', 'choice', 'homonym', 'other']
        return nameYears.flatMap((nameYear) => (
          (['none', 'S01E01', 'S02E03'] as const).flatMap((marker) => (
            ([0, 5000, 2000] as const).map((category) => {
              const yearMap: Record<NameYearCell, string> = {
                none: '',
                choice: `.${chosenYear}`,
                homonym: `.${homYear}`,
                other: `.${otherLaterYear}`,
              }
              const markPart = marker === 'none' ? '' : `.${marker}`
              const title = `Abbey${markPart}${yearMap[nameYear]}.1080p`
              return {
                choice,
                homonym,
                nameYear,
                marker,
                category,
                title,
                expected: expectedUnified(choice, homonym, nameYear, marker, category),
              }
            })
          ))
        ))
      })
    ))

    it('covers all 198 combinations of choice × homonym × year × marker × category', () => {
      expect(unifiedCells).toHaveLength(198)
    })

    it.each(unifiedCells)(
      'unified: $choice | hom=$homonym | year=$nameYear | mark=$marker | cat=$category -> $expected',
      ({ choice, homonym, nameYear, marker, category, title, expected }) => {
        const chosen = makeMatch({ tmdbId: 300, title: 'Abbey', originalTitle: 'Abbey', year: chosenYear, kind: choice })
        const homMatch = homMatches[homonym]
        const candidates = homMatch ? [chosen, homMatch] : [chosen]
        const request = makeIntent({ action: 'search', title: 'Abbey', aliases: [], year: 0, kind: choice })

        const libOut = partitionByChosenMovieYear(
          [{ name: `${title}.mkv`, categoryId: category } as { name: string }],
          [],
          applyChosenLibraryTitle({ ...request, action: 'library' }, chosen),
          chosen,
          candidates,
        )
        const libConfirmed = libOut.items.length === 1
        expect(libConfirmed).toBe(expected)

        const applied = applyChosenTitle(request, chosen)
        const searchOut = rankWithChosenIdentity(
          [makeRelease(title, { categoryId: category, category: '' })],
          applied.intent,
          applied.extraAliases,
          toRankCandidates(candidates),
          'Abbey',
        )
        const searchConfirmed = searchOut.serve.length === 1
        const searchVisible = searchOut.serve.length + searchOut.uncertain.length + searchOut.other.length === 1
        expect(searchVisible).toBe(true)

        // Pre-stage conservatism in rankSearchResults (chatRankAssess.ts): yearless movie with
        // chosen year > 0 is left uncertain ('noYear') and rankWithChosenIdentity never promotes it.
        const rankAlreadyUncertainYearlessMovie = (
          choice === 'movie'
          && homonym === 'none'
          && nameYear === 'none'
          && marker === 'none'
          && category !== 5000
        )
        if (rankAlreadyUncertainYearlessMovie) {
          expect(searchConfirmed).toBe(false)
          expect(searchOut.uncertain[0]?.rank.reason).toBe('noYear')
        } else {
          expect(searchConfirmed).toBe(expected)
          expect(searchConfirmed).toBe(libConfirmed)
        }
      },
    )
  })

  describe('year origin helpers and direct identifyChosenTitle checks', () => {
    it('distinguishes catalog-supplied year from user-supplied year on follow-ups', () => {
      const bb = makeMatch({ tmdbId: 1396, title: 'Breaking Bad', originalTitle: 'Breaking Bad', year: 2008, kind: 'tv' })
      const fromCatalog = makeYearOrigin(bb, 0)
      expect(resolveUserYear({ title: 'Breaking Bad', year: 2008, kind: 'tv' }, fromCatalog)).toBe(0)
      expect(resolveUserYear({ title: 'Breaking Bad', year: 2015, kind: 'tv' }, fromCatalog)).toBe(2015)
      expect(resolveUserYear({ title: 'Other Show', year: 2008, kind: 'tv' }, fromCatalog)).toBe(2008)
      expect(resolveUserYear({ title: 'Breaking Bad', year: 2008, kind: 'movie' }, fromCatalog)).toBe(2008)

      const fromUser = makeYearOrigin(bb, 2008)
      expect(resolveUserYear({ title: 'Breaking Bad', year: 2008, kind: 'tv' }, fromUser)).toBe(2008)
      expect(resolveUserYear({ title: 'Breaking Bad', year: 2008, kind: 'tv' }, null)).toBe(2008)

      const ruptura = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
      expect(resolveUserYear({ title: 'Severance', year: 2022, kind: 'tv' }, makeYearOrigin(ruptura, 0))).toBe(0)
      expect(resolveUserYear({ title: 'Breaking Bad', year: 2008, kind: 'tv' }, fromCatalog, 'procure Breaking Bad 2008')).toBe(2008)
      expect(resolveUserYear({ title: 'Breaking Bad', year: 2008, kind: 'tv' }, fromCatalog, 'e em 4K?')).toBe(0)
      expect(resolveUserYear({ title: 'Severance', year: 2022, kind: 'tv' }, makeYearOrigin(ruptura, 0), 'Severance 2022')).toBe(2022)
    })

    it('keeps season packs that include season 1 uncertain on another year while preserving later-season episodes', () => {
      const officeUk = makeMatch({ tmdbId: 2996, title: 'The Office', originalTitle: 'The Office', year: 2001, kind: 'tv' })
      const officeReq = { title: 'The Office', aliases: [] }
      expect(identifyChosenTitle({
        name: 'The.Office.2005.S01-S09', chosen: officeUk, candidates: [officeUk], request: officeReq, category: 'unknown',
      })).toEqual({ identified: false, reason: 'oddYear' })
      expect(identifyChosenTitle({
        name: 'The.Office.2005.S01E01', chosen: officeUk, candidates: [officeUk], request: officeReq, category: 'unknown',
      })).toEqual({ identified: false, reason: 'oddYear' })
      expect(identifyChosenTitle({
        name: 'The.Office.2005.S02E03', chosen: officeUk, candidates: [officeUk], request: officeReq, category: 'unknown',
      })).toEqual({ identified: true })

      const ruptura = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
      expect(identifyChosenTitle({
        name: 'Severance.S02E03.2025.1080p', chosen: ruptura, candidates: [ruptura], request: { title: 'Severance', aliases: [] }, category: 'unknown',
      })).toEqual({ identified: true })
    })

    it('maps category ids and enforces remake rule on S01 / 1ª temporada even with TV category', () => {
      expect(knownCategoryFromId(undefined)).toBe('unknown')
      expect(knownCategoryFromId(0)).toBe('unknown')
      expect(knownCategoryFromId(5000)).toBe('tv')
      expect(knownCategoryFromId(2000)).toBe('movie')

      const abbeyTv = makeMatch({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
      const request = { title: 'Downton Abbey', aliases: [] }
      expect(identifyChosenTitle({
        name: 'Downton.Abbey.S01.2019.mkv', chosen: abbeyTv, candidates: [abbeyTv], request, category: 'tv',
      })).toEqual({ identified: false, reason: 'oddYear' })
      expect(identifyChosenTitle({
        name: 'Downton.Abbey.1ª.temporada.2019.mkv', chosen: abbeyTv, candidates: [abbeyTv], request, category: 'unknown',
      })).toEqual({ identified: false, reason: 'oddYear' })
      expect(identifyChosenTitle({
        name: 'Downton.Abbey.S02E03.2019.mkv', chosen: abbeyTv, candidates: [abbeyTv], request, category: 'unknown',
      })).toEqual({ identified: true })
    })
  })
})
