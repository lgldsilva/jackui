import { describe, expect, it, vi } from 'vitest'
import type { ChatIntent } from '../api/chat'
import type { SearchResult } from '../api/client'
import type { TmdbMatch } from '../api/tmdb'
import { applyChosenTitle, rankWithChosenIdentity, toRankCandidates } from './chatPick'
import { rankSearchResults } from './chatRank'
import {
  MAX_SEARCH_QUERIES,
  applySavedTurnQuery,
  canReuseTurnContext,
  executeSearchQueries,
  hasKnownHomonym,
  makeSavedTurnContext,
  nextCatalogSearchQuery,
  yearOriginFromContext,
} from './chatQueries'

const NO_AUDIO = { dual: false, dub: false, ptbr: false, multi: false, legendado: false, latino: false }

function makeIntent(overrides: Partial<ChatIntent> = {}): ChatIntent {
  return {
    action: 'search', title: 'Duna', aliases: [], year: 0, kind: 'unknown',
    season: 0, episode: 0, resolution: '', audio: '', suggestions: [], ...overrides,
  }
}

function makeMatch(overrides: Partial<TmdbMatch> = {}): TmdbMatch {
  return {
    tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021,
    posterUrl: '', overview: '', voteAverage: 7.8, kind: 'movie', ...overrides,
  }
}

function makeRelease(title: string, overrides: Partial<SearchResult> = {}): SearchResult {
  const hash = '1'.repeat(40)
  return {
    title, tracker: 'TrackerA', categoryId: 2000, category: 'Movies',
    size: 2_000_000_000, seeders: 10, leechers: 1, age: '1d',
    magnetUri: `magnet:?xt=urn:btih:${hash}`, link: '', infoHash: hash,
    publishDate: '2026-01-01', quality: { resolution: '1080p' }, audioFlags: NO_AUDIO,
    ...overrides,
  }
}

function seededRandom(seed: number): () => number {
  let state = seed >>> 0
  return () => {
    state = (state + 0x6d2b79f5) >>> 0
    let t = Math.imul(state ^ (state >>> 15), 1 | state)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

function makeGeneratedRow(rand: () => number, index: number): SearchResult {
  const names = [
    'Dune.2021.1080p.WEB-DL',
    'Dune.1984.1080p.WEB-DL',
    'Dune.2021.2160p.WEB-DL',
    'Duna.2021.1080p.DUB',
    'Dune.1080p.BluRay',
  ]
  const hashes = ['', 'a'.repeat(40), 'b'.repeat(40), 'c'.repeat(40)]
  const trackers = ['TrackerA', 'TrackerB', 'TrackerC']
  const hash = hashes[Math.floor(rand() * hashes.length)]
  const tracker = trackers[Math.floor(rand() * trackers.length)]
  const size = [1_000, 2_000][Math.floor(rand() * 2)]
  const cached = rand() < 0.4
  const seeders = cached ? 50 : Math.floor(rand() * 30)
  const link = hash ? '' : `https://priv.example/${tracker}/${Math.floor(rand() * 4)}`
  return makeRelease(names[Math.floor(rand() * names.length)], {
    tracker,
    size,
    seeders,
    cached,
    infoHash: hash,
    magnetUri: hash ? `magnet:?xt=urn:btih:${hash}` : '',
    link,
    categoryId: rand() < 0.7 ? 2000 : 0,
    category: index % 2 === 0 ? 'Movies' : '',
  })
}

function splitRowsAcrossQueries(rand: () => number, rows: readonly SearchResult[]): SearchResult[][] {
  const count = 1 + Math.floor(rand() * 3)
  const buckets: SearchResult[][] = Array.from({ length: count }, () => [])
  for (const row of rows) {
    buckets[Math.floor(rand() * count)].push(row)
  }
  return buckets
}

describe('chatQueries', () => {
  describe('raw result preservation and ranking', () => {
    it.each([
      {
        label: 'Dune 2021 vs 1984',
        intent: makeIntent({ title: 'Dune', year: 2021, kind: 'movie' }),
        first: makeRelease('Dune.2021.1080p', { tracker: 'TrackerA', seeders: 25 }),
        second: makeRelease('Dune.1984.1080p', { tracker: 'TrackerB', seeders: 5 }),
      },
      {
        label: 'Severance S02E03 vs S02E04',
        intent: makeIntent({ title: 'Severance', year: 2022, kind: 'tv', season: 2, episode: 3 }),
        first: makeRelease('Severance.S02E03', { tracker: 'TrackerA', categoryId: 5000, seeders: 25 }),
        second: makeRelease('Severance.S02E04', { tracker: 'TrackerB', categoryId: 5000, seeders: 5 }),
      },
      {
        label: 'Friends S02 vs S02 Vol1',
        intent: makeIntent({ title: 'Friends', year: 1994, kind: 'tv', season: 2 }),
        first: makeRelease('Friends S02', { tracker: 'TrackerA', categoryId: 5000, seeders: 25 }),
        second: makeRelease('Friends S02 Vol1', { tracker: 'TrackerB', categoryId: 5000, seeders: 5 }),
      },
    ])('preserves contradicting same-hash rows for $label across 1 or 2 queries and both orders', async ({ intent, first, second }) => {
      const chosen = makeMatch({
        tmdbId: 100, title: intent.title, originalTitle: `${intent.title} Alt`, year: intent.year, kind: intent.kind as 'movie' | 'tv',
      })
      const applied = applyChosenTitle(intent, chosen)
      const pairs: [SearchResult, SearchResult][] = [[first, second], [second, first]]

      for (const pair of pairs) {
        const expected = rankSearchResults(pair, applied.intent, toRankCandidates([chosen]))
        expect(expected.serve).toHaveLength(0)
        expect(expected.uncertain).toHaveLength(1)

        const singleOut = await executeSearchQueries({
          requestIntent: intent, appliedIntent: applied.intent, extraAliases: applied.extraAliases,
          chosen, candidates: [chosen],
          search: vi.fn(async (q: string) => (q === `${intent.title}${intent.season > 0 ? ` S0${intent.season}${intent.episode > 0 ? `E0${intent.episode}` : ''}` : ` ${intent.year}`}` ? pair : [])),
          signal: new AbortController().signal,
        })
        expect(singleOut?.ranked).toEqual(expected)

        let callIdx = 0
        const splitIntent = { ...intent, resolution: '2160p' as const }
        const splitApplied = applyChosenTitle(splitIntent, chosen)
        const splitExpected = rankSearchResults(pair, splitApplied.intent, toRankCandidates([chosen]))
        expect(splitExpected.serve).toHaveLength(0)
        expect(splitExpected.uncertain).toHaveLength(1)
        const splitSearch = vi.fn(async () => [pair[callIdx++]].filter(Boolean))
        const splitOut = await executeSearchQueries({
          requestIntent: splitIntent, appliedIntent: splitApplied.intent, extraAliases: splitApplied.extraAliases,
          chosen, candidates: [chosen],
          search: splitSearch,
          signal: new AbortController().signal,
        })
        expect(splitSearch).toHaveBeenCalledTimes(2)
        expect(splitOut?.ranked).toEqual(splitExpected)
      }
    })

    it('preserves both private tracker rows without hash when links differ, in both orders', async () => {
      const oppenheimer = makeMatch({ tmdbId: 872585, title: 'Oppenheimer', originalTitle: 'Oppenheimer', year: 2023, kind: 'movie' })
      const requestIntent = makeIntent({ title: 'Oppenheimer', year: 2023, kind: 'movie' })
      const applied = applyChosenTitle(requestIntent, oppenheimer)
      const a = makeRelease('Oppenheimer.2023.1080p.WEB-DL', {
        tracker: 'PrivateA', link: 'https://a.example/download/1.torrent', infoHash: '', magnetUri: '', size: 4_000_000_000, seeders: 10,
      })
      const b = makeRelease('Oppenheimer.2023.1080p.WEB-DL', {
        tracker: 'PrivateB', link: 'https://b.example/download/2.torrent', infoHash: '', magnetUri: '', size: 4_000_000_000, seeders: 8,
      })

      for (const order of [[a, b], [b, a]]) {
        const out = await executeSearchQueries({
          requestIntent, appliedIntent: applied.intent, extraAliases: [], chosen: oppenheimer, candidates: [oppenheimer],
          search: vi.fn(async () => order), signal: new AbortController().signal,
        })
        const expected = rankSearchResults(order, applied.intent, toRankCandidates([oppenheimer]))
        expect(out?.ranked).toEqual(expected)
        expect(out?.ranked.serve.map((r) => r.link).sort()).toEqual([a.link, b.link])
      }
    })

    it('counts and displays the same torrent only once when returned by two queries and prefers live data', async () => {
      const dune = makeMatch({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
      const requestIntent = makeIntent({ title: 'Duna', year: 0, kind: 'movie' })
      const applied = applyChosenTitle(requestIntent, dune)
      const hash = 'a'.repeat(40)
      const cached = makeRelease('Duna.2021.1080p', {
        infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}`, cached: true, seeders: 50, tracker: 'History',
      })
      const live = makeRelease('Duna.2021.1080p', {
        infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}`, cached: false, seeders: 8, tracker: 'TrackerB',
      })
      const out = await executeSearchQueries({
        requestIntent, appliedIntent: applied.intent, extraAliases: [], chosen: dune, candidates: [dune],
        search: vi.fn(async (q: string) => (q === 'Duna' ? [cached] : [live])),
        signal: new AbortController().signal,
      })
      expect(out?.attemptedQueries).toEqual(['Duna', 'Dune'])
      expect(out?.ranked.total.serve).toBe(1)
      expect(out?.ranked.serve).toHaveLength(1)
      expect(out?.ranked.serve[0].rank.seenBefore).toBe(false)
      expect(out?.ranked.serve[0].rank.seeds).toBe(8)

      const exactSameOut = await executeSearchQueries({
        requestIntent, appliedIntent: applied.intent, extraAliases: [], chosen: dune, candidates: [dune],
        search: vi.fn(async () => [cached]),
        signal: new AbortController().signal,
      })
      expect(exactSameOut?.ranked.total.serve).toBe(1)
      expect(exactSameOut?.ranked.serve).toHaveLength(1)
    })

    it('matches ranking the whole list for any list of rows split across queries (property test)', async () => {
      const rand = seededRandom(20261231)
      const dune = makeMatch({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
      const requestIntent = makeIntent({ title: 'Duna', year: 0, kind: 'movie' })
      const applied = applyChosenTitle(requestIntent, dune)
      const rankCandidates = toRankCandidates([dune])

      for (let trial = 0; trial < 150; trial++) {
        const len = Math.floor(rand() * 12)
        const rows = Array.from({ length: len }, (_, i) => makeGeneratedRow(rand, i))
        const splits = splitRowsAcrossQueries(rand, rows)
        const used: SearchResult[] = []
        let callIdx = 0
        const out = await executeSearchQueries({
          requestIntent, appliedIntent: applied.intent, extraAliases: applied.extraAliases,
          chosen: dune, candidates: [dune],
          search: vi.fn(async () => {
            const batch = splits[callIdx++] ?? []
            used.push(...batch)
            return batch
          }),
          signal: new AbortController().signal,
        })
        const expected = rankWithChosenIdentity(used, applied.intent, applied.extraAliases, rankCandidates, requestIntent.title)
        expect(out?.ranked).toEqual(expected)
      }
    })
  })

  describe('context reuse helpers', () => {
    const abbeyTv = makeMatch({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
    const abbeyMovie = makeMatch({ tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie' })

    it('reuses chosen title and candidates for filter-only follow-ups, matching localized or original titles', () => {
      const ruptura = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
      const saved = makeSavedTurnContext(
        { title: 'Ruptura', kind: 'unknown' },
        { chosen: ruptura, candidates: [ruptura], catalogUnchecked: false },
        0,
      )
      expect(canReuseTurnContext({ title: 'Ruptura', kind: 'tv' }, 0, saved)).toBe(true)
      expect(canReuseTurnContext({ title: 'Severance', kind: 'unknown' }, 0, saved)).toBe(true)
      expect(canReuseTurnContext({ title: 'Ruptura', kind: 'tv' }, 2022, saved)).toBe(true)
      expect(canReuseTurnContext({ title: 'Ruptura', kind: 'movie' }, 0, saved)).toBe(false)
      expect(canReuseTurnContext({ title: 'Ruptura', kind: 'tv' }, 2025, saved)).toBe(false)
      expect(canReuseTurnContext({ title: 'Other', kind: 'tv' }, 0, saved)).toBe(false)
      expect(yearOriginFromContext(saved)).toEqual({
        title: 'Ruptura', originalTitle: 'Severance', kind: 'tv', catalogYear: 2022, source: 'catalog',
      })
    })

    it('remembers none-of-these (chosen undefined) and returns null for unchecked lookups', () => {
      const unchecked = makeSavedTurnContext(
        { title: 'Downton Abbey', kind: 'unknown' },
        { candidates: [], catalogUnchecked: true },
        0,
      )
      expect(unchecked).toBeNull()

      const noneChosen = makeSavedTurnContext(
        { title: 'Downton Abbey', kind: 'unknown' },
        { chosen: undefined, candidates: [abbeyTv, abbeyMovie], catalogUnchecked: false },
        0,
      )
      expect(canReuseTurnContext({ title: 'Downton Abbey', kind: 'unknown' }, 0, noneChosen)).toBe(true)
      expect(canReuseTurnContext({ title: 'Downton Abbey', kind: 'tv' }, 0, noneChosen)).toBe(true)
      expect(canReuseTurnContext({ title: 'Downton Abbey', kind: 'movie' }, 2019, noneChosen)).toBe(false)
      expect(yearOriginFromContext(noneChosen)).toBeNull()
    })

    it('detects known homonyms sharing a normalized title', () => {
      expect(hasKnownHomonym(abbeyTv, [abbeyTv, abbeyMovie])).toBe(true)
      expect(hasKnownHomonym(abbeyTv, [abbeyTv])).toBe(false)
      expect(hasKnownHomonym(undefined, [abbeyTv, abbeyMovie])).toBe(false)
    })

    it('restores original requestTitle and userYear for filter-only continuations while keeping explicit overrides', () => {
      const dune2 = makeMatch({ tmdbId: 693134, title: 'Duna: Parte Dois', originalTitle: 'Dune: Part Two', year: 2024, kind: 'movie' })
      const duneSaved = makeSavedTurnContext(
        { title: 'Duna 2', kind: 'unknown' },
        { chosen: dune2, candidates: [dune2], catalogUnchecked: false },
        0,
      )!
      const duneFollow = makeIntent({ title: 'Duna: Parte Dois', year: 2024, kind: 'movie', resolution: '2160p' })
      expect(applySavedTurnQuery(duneFollow, 0, duneSaved, 'e em 4K?')).toEqual({
        intent: { ...duneFollow, title: 'Duna 2', year: 0 },
        userYear: 0,
      })
      const typedAlt = makeIntent({ title: 'Dune: Part Two', year: 2024, kind: 'movie', resolution: '2160p' })
      expect(applySavedTurnQuery(typedAlt, 0, duneSaved, 'Dune: Part Two em 4K?')).toEqual({
        intent: { ...typedAlt, title: 'Dune: Part Two', year: 0 },
        userYear: 0,
      })

      const ruptura = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
      const rupturaSaved = makeSavedTurnContext(
        { title: 'Ruptura', kind: 'tv' },
        { chosen: ruptura, candidates: [ruptura], catalogUnchecked: false },
        2025,
      )!
      const rupturaEcho = makeIntent({ title: 'Ruptura', year: 2022, kind: 'tv', resolution: '2160p' })
      expect(applySavedTurnQuery(rupturaEcho, 2022, rupturaSaved, 'e em 4K?')).toEqual({
        intent: { ...rupturaEcho, year: 2025 },
        userYear: 2025,
      })
      expect(applySavedTurnQuery({ ...rupturaEcho, year: 0 }, 0, rupturaSaved, 'e em 4K?')).toEqual({
        intent: { ...rupturaEcho, year: 0 },
        userYear: 0,
      })
      expect(applySavedTurnQuery(rupturaEcho, 2022, rupturaSaved, 'Ruptura 2022 em 4K?')).toEqual({
        intent: { ...rupturaEcho, year: 2022 },
        userYear: 2022,
      })
    })

    it.each([
      { msg: 'e em 4K?', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'e em 4K?', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'e em 4K?', requestTitle: 'Ruptura', chosenTitle: 'Ruptura', originalTitle: 'Severance', aliases: [], savedUserYear: 2025, catalogYear: 2022, returnedYear: 0, expectedYear: 0 },
      { msg: 'e em 4K?', requestTitle: 'Ruptura', chosenTitle: 'Ruptura', originalTitle: 'Severance', aliases: [], savedUserYear: 2025, catalogYear: 2022, returnedYear: 2025, expectedYear: 2025 },
      { msg: 'e em 4K?', requestTitle: 'Ruptura', chosenTitle: 'Ruptura', originalTitle: 'Severance', aliases: [], savedUserYear: 2025, catalogYear: 2022, returnedYear: 2022, expectedYear: 2025 },
      { msg: 'e em 4K?', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 0, catalogYear: 2021, returnedYear: 2021, expectedYear: 0 },
      { msg: 'e em 4K?', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 0, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'procura só Duna, sem ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'procura só Duna, sem ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'procure Dune sem o ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'procure Dune sem o ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'qualquer ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'sem ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'sem o ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'without the year', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'any year', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'procura só Duna', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'procura só Duna', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'Duna 2 em 4K?', requestTitle: 'Duna 2', chosenTitle: 'Duna: Parte Dois', originalTitle: 'Dune: Part Two', aliases: [], savedUserYear: 2024, catalogYear: 2024, returnedYear: 2024, expectedYear: 2024 },
      { msg: 'Duna: Parte Dois em 4K?', requestTitle: 'Duna 2', chosenTitle: 'Duna: Parte Dois', originalTitle: 'Dune: Part Two', aliases: [], savedUserYear: 2024, catalogYear: 2024, returnedYear: 2024, expectedYear: 2024 },
      { msg: 'Dune: Part Two em 4K?', requestTitle: 'Duna 2', chosenTitle: 'Duna: Parte Dois', originalTitle: 'Dune: Part Two', aliases: [], savedUserYear: 2024, catalogYear: 2024, returnedYear: 2024, expectedYear: 2024 },
      { msg: 'Arrakis em 4K?', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: ['Arrakis'], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'Ruptura em 4K?', requestTitle: 'Ruptura', chosenTitle: 'Ruptura', originalTitle: 'Severance', aliases: [], savedUserYear: 2025, catalogYear: 2022, returnedYear: 2025, expectedYear: 2025 },
      { msg: 'Ruptura em 4K?', requestTitle: 'Ruptura', chosenTitle: 'Ruptura', originalTitle: 'Severance', aliases: [], savedUserYear: 2025, catalogYear: 2022, returnedYear: 2022, expectedYear: 2025 },
      { msg: 'Ruptura 2022 em 4K?', requestTitle: 'Ruptura', chosenTitle: 'Ruptura', originalTitle: 'Severance', aliases: [], savedUserYear: 2025, catalogYear: 2022, returnedYear: 2022, expectedYear: 2022 },
      { msg: 'Duna 2021 em 4K?', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'Duna 1984', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 1984, expectedYear: 1984 },
      { msg: 'Duna 2021 sem ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'e em 4K?', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 1984, expectedYear: 1984 },
      // "Search for what I typed" (chosen undefined, catalogYear 0)
      { msg: 'e em 4K?', requestTitle: 'Duna', chosenTitle: undefined, originalTitle: undefined, aliases: [], savedUserYear: 2021, catalogYear: 0, returnedYear: 0, expectedYear: 0 },
      { msg: 'e em 4K?', requestTitle: 'Duna', chosenTitle: undefined, originalTitle: undefined, aliases: [], savedUserYear: 2021, catalogYear: 0, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'procura só Duna, sem ano', requestTitle: 'Duna', chosenTitle: undefined, originalTitle: undefined, aliases: [], savedUserYear: 2021, catalogYear: 0, returnedYear: 0, expectedYear: 0 },
      { msg: 'procura só Duna, sem ano', requestTitle: 'Duna', chosenTitle: undefined, originalTitle: undefined, aliases: [], savedUserYear: 2021, catalogYear: 0, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'procure Duna sem o ano', requestTitle: 'Duna', chosenTitle: undefined, originalTitle: undefined, aliases: [], savedUserYear: 2021, catalogYear: 0, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'Duna em 4K?', requestTitle: 'Duna', chosenTitle: undefined, originalTitle: undefined, aliases: [], savedUserYear: 2021, catalogYear: 0, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'Duna 1984 em 4K?', requestTitle: 'Duna', chosenTitle: undefined, originalTitle: undefined, aliases: [], savedUserYear: 2021, catalogYear: 0, returnedYear: 1984, expectedYear: 1984 },
      { msg: 'tira o ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'tenta sem 2021', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'sem a data', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'procura só pelo título', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'tira o ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'remove o ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'remove o ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'tenta de novo sem filtrar pelo ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'tenta de novo sem filtrar pelo ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'sem filtro de ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'sem filtro de ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'ignora esse ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'ignora esse ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'pode ser de qualquer ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'pode ser de qualquer ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'sem restringir o ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'sem restringir o ano', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'drop the year', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'drop the year', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'remove the year filter', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 0, expectedYear: 0 },
      { msg: 'remove the year filter', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'e Duna do mesmo ano em 4K?', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'mantém o ano e procura Dune em 4K', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'não tira o ano, só quero 4K', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'e em 4K sem tirar o ano?', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'não é pra tirar o ano, só quero 4K', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'Dune in 4K, same year', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 2021, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
      { msg: 'e Duna do mesmo ano em 4K?', requestTitle: 'Duna', chosenTitle: 'Duna', originalTitle: 'Dune', aliases: [], savedUserYear: 0, catalogYear: 2021, returnedYear: 2021, expectedYear: 2021 },
    ])(
      'resolves year for "$msg" (saved=$savedUserYear, catalog=$catalogYear, returned=$returnedYear -> $expectedYear)',
      ({ msg, requestTitle, chosenTitle, originalTitle, aliases, savedUserYear, catalogYear, returnedYear, expectedYear }) => {
        const chosen = chosenTitle
          ? makeMatch({ tmdbId: 1, title: chosenTitle, originalTitle: originalTitle ?? '', year: catalogYear, kind: 'movie' })
          : undefined
        const saved = makeSavedTurnContext(
          { title: requestTitle, kind: 'movie' },
          { chosen, candidates: chosen ? [chosen] : [], catalogUnchecked: false },
          savedUserYear,
        )!
        const follow = makeIntent({
          title: chosenTitle ?? requestTitle,
          aliases: [...aliases],
          year: returnedYear,
          kind: 'movie',
          resolution: '2160p',
        })
        const out = applySavedTurnQuery(follow, returnedYear, saved, msg)
        expect(out.userYear).toBe(expectedYear)
        expect(out.intent.year).toBe(expectedYear)
      },
    )
  })

  describe('nextCatalogSearchQuery', () => {
    it('adds localized, original, and catalog-year queries up to MAX_SEARCH_QUERIES when no live serve exists', () => {
      const dune = makeMatch({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
      const requestIntent = makeIntent({ title: 'Duna', year: 0, kind: 'unknown' })
      const applied = applyChosenTitle(requestIntent, dune)
      const empty = rankWithChosenIdentity([], applied.intent, [], toRankCandidates([dune]))

      expect(MAX_SEARCH_QUERIES).toBe(3)
      const q2 = nextCatalogSearchQuery({
        requestIntent, appliedIntent: applied.intent, chosen: dune, candidates: [dune], ranked: empty, attempted: ['Duna'],
      })
      expect(q2).toBe('Dune')
      const q3 = nextCatalogSearchQuery({
        requestIntent, appliedIntent: applied.intent, chosen: dune, candidates: [dune], ranked: empty, attempted: ['Duna', 'Dune'],
      })
      expect(q3).toBe('Duna 2021')
      const q4 = nextCatalogSearchQuery({
        requestIntent, appliedIntent: applied.intent, chosen: dune, candidates: [dune], ranked: empty, attempted: ['Duna', 'Dune', 'Duna 2021'],
      })
      expect(q4).toBeNull()
    })

    it('stops immediately when a strong live serve result already exists', () => {
      const dune = makeMatch({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
      const requestIntent = makeIntent({ title: 'Duna', year: 0, kind: 'unknown' })
      const applied = applyChosenTitle(requestIntent, dune)
      const live = rankWithChosenIdentity(
        [makeRelease('Duna.2021.1080p.WEB-DL', { seeders: 20 })],
        applied.intent, [], toRankCandidates([dune]),
      )
      expect(nextCatalogSearchQuery({
        requestIntent, appliedIntent: applied.intent, chosen: dune, candidates: [dune], ranked: live, attempted: ['Duna'],
      })).toBeNull()
    })

    it('omits catalog year when the request already specifies a year or season/episode', () => {
      const ruptura = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
      const requestIntent = makeIntent({ title: 'Severance', season: 2, episode: 3, kind: 'tv' })
      const applied = applyChosenTitle(requestIntent, ruptura)
      const empty = rankWithChosenIdentity([], applied.intent, [], toRankCandidates([ruptura]))

      expect(nextCatalogSearchQuery({
        requestIntent, appliedIntent: applied.intent, chosen: ruptura, candidates: [ruptura], ranked: empty, attempted: ['Severance S02E03'],
      })).toBe('Ruptura S02E03')
      expect(nextCatalogSearchQuery({
        requestIntent, appliedIntent: applied.intent, chosen: ruptura, candidates: [ruptura], ranked: empty, attempted: ['Severance S02E03', 'Ruptura S02E03'],
      })).toBeNull()
    })
  })

  describe('executeSearchQueries', () => {
    it('recovers when query 1 fails with 502 and merges partial-search metadata', async () => {
      const ruptura = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
      const requestIntent = makeIntent({ title: 'Severance', season: 2, episode: 3, kind: 'tv' })
      const applied = applyChosenTitle(requestIntent, ruptura)
      const search = vi.fn(async (q: string) => {
        if (q === 'Severance S02E03') throw { response: { status: 502 } }
        return [makeRelease('Ruptura.S02E03.2025.1080p', { categoryId: 5000, cached: true })]
      })

      const out = await executeSearchQueries({
        requestIntent,
        appliedIntent: applied.intent,
        extraAliases: applied.extraAliases,
        chosen: ruptura,
        candidates: [ruptura],
        search,
        signal: new AbortController().signal,
      })

      expect(out?.primaryQuery).toBe('Severance S02E03')
      expect(out?.attemptedQueries).toEqual(['Severance S02E03', 'Ruptura S02E03'])
      expect(out?.secondQuery).toBe('Ruptura S02E03')
      expect(out?.secondQueryFailed).toBe('Severance S02E03')
      expect(out?.ranked.serve).toHaveLength(1)
    })

    it('throws the error when every query fails and rethrows non-recoverable errors immediately on query 1', async () => {
      const dune = makeMatch()
      const requestIntent = makeIntent({ title: 'Duna' })
      const applied = applyChosenTitle(requestIntent, dune)
      const allFail = vi.fn().mockRejectedValue({ response: { status: 503 } })
      await expect(executeSearchQueries({
        requestIntent, appliedIntent: applied.intent, extraAliases: [], chosen: dune, candidates: [dune],
        search: allFail, signal: new AbortController().signal,
      })).rejects.toEqual({ response: { status: 503 } })
      expect(allFail).toHaveBeenCalledTimes(3)

      const forbidden = vi.fn().mockRejectedValue({ response: { status: 403 } })
      await expect(executeSearchQueries({
        requestIntent, appliedIntent: applied.intent, extraAliases: [], chosen: dune, candidates: [dune],
        search: forbidden, signal: new AbortController().signal,
      })).rejects.toEqual({ response: { status: 403 } })
      expect(forbidden).toHaveBeenCalledTimes(1)
    })

    it('stops immediately on AbortError or stale stillValid()', async () => {
      const dune = makeMatch()
      const requestIntent = makeIntent({ title: 'Duna' })
      const applied = applyChosenTitle(requestIntent, dune)
      const abortErr = Object.assign(new Error('Aborted'), { name: 'AbortError' })
      const searchAbort = vi.fn().mockRejectedValue(abortErr)
      await expect(executeSearchQueries({
        requestIntent, appliedIntent: applied.intent, extraAliases: [], chosen: dune, candidates: [dune],
        search: searchAbort, signal: new AbortController().signal,
      })).rejects.toThrow('Aborted')
      expect(searchAbort).toHaveBeenCalledTimes(1)

      let valid = true
      const searchStale = vi.fn(async () => {
        valid = false
        return []
      })
      const out = await executeSearchQueries({
        requestIntent, appliedIntent: applied.intent, extraAliases: [], chosen: dune, candidates: [dune],
        search: searchStale, signal: new AbortController().signal, stillValid: () => valid,
      })
      expect(out).toBeNull()
      expect(searchStale).toHaveBeenCalledTimes(1)
    })

    it('returns partial results when a non-recoverable error (e.g. 429) hits a follow-up query', async () => {
      const dune = makeMatch()
      const requestIntent = makeIntent({ title: 'Duna' })
      const applied = applyChosenTitle(requestIntent, dune)
      const search = vi.fn(async (q: string) => {
        if (q === 'Duna') return [makeRelease('Duna.2021.1080p', { cached: true })]
        throw { response: { status: 429 } }
      })
      const out = await executeSearchQueries({
        requestIntent, appliedIntent: applied.intent, extraAliases: [], chosen: dune, candidates: [dune],
        search, signal: new AbortController().signal,
      })
      expect(out?.ranked.serve).toHaveLength(1)
      expect(out?.secondQueryFailed).toBe('Dune')
      expect(search).toHaveBeenCalledTimes(2)
    })

    it('queries original title only when query differs and no live full serve hit exists', async () => {
      const ruptura = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
      const requestIntent = makeIntent({ title: 'Ruptura', year: 0, kind: 'tv', season: 2, episode: 3, resolution: '1080p' })
      const applied = applyChosenTitle(requestIntent, ruptura)

      const runWith = async (batch: SearchResult[], chosen = ruptura) => {
        const search = vi.fn(async (q: string) => (q === 'Ruptura S02E03' ? batch : []))
        const out = await executeSearchQueries({
          requestIntent, appliedIntent: applied.intent, extraAliases: applied.extraAliases,
          chosen, candidates: [chosen], search, signal: new AbortController().signal,
        })
        return out?.attemptedQueries
      }

      expect(await runWith([makeRelease('Ruptura.S02E03.2025.1080p', { categoryId: 5000, seeders: 10 })])).toEqual(['Ruptura S02E03'])
      expect(await runWith([makeRelease('Ruptura.S02E03.2025.1080p', { categoryId: 5000, cached: true, seeders: 50 })])).toEqual(['Ruptura S02E03', 'Severance S02E03'])
      expect(await runWith([makeRelease('Ruptura.S02E03.2025.720p', { categoryId: 5000, quality: { resolution: '720p' }, seeders: 10 })])).toEqual(['Ruptura S02E03', 'Severance S02E03'])
      expect(await runWith([makeRelease('Ruptura.S02E03.2025.720p', { categoryId: 5000, quality: { resolution: '720p' }, seeders: 10 })], { ...ruptura, originalTitle: 'Ruptura' })).toEqual(['Ruptura S02E03'])
    })

    it('omits catalog year on primary queries for series and movies without user year, keeping explicit user year', async () => {
      const bb = makeMatch({ tmdbId: 1396, title: 'Breaking Bad', originalTitle: 'Breaking Bad', year: 2008, kind: 'tv' })
      const bbNoYear = await executeSearchQueries({
        requestIntent: makeIntent({ title: 'Breaking Bad', year: 0, kind: 'unknown' }),
        appliedIntent: applyChosenTitle(makeIntent({ title: 'Breaking Bad', year: 0, kind: 'unknown' }), bb).intent,
        extraAliases: [], chosen: bb, candidates: [bb], search: vi.fn(async () => []), signal: new AbortController().signal,
      })
      expect(bbNoYear?.attemptedQueries[0]).toBe('Breaking Bad')

      const bbWithYear = await executeSearchQueries({
        requestIntent: makeIntent({ title: 'Breaking Bad', year: 2008, kind: 'tv' }),
        appliedIntent: applyChosenTitle(makeIntent({ title: 'Breaking Bad', year: 2008, kind: 'tv' }), bb).intent,
        extraAliases: [], chosen: bb, candidates: [bb], search: vi.fn(async () => []), signal: new AbortController().signal,
      })
      expect(bbWithYear?.attemptedQueries).toEqual(['Breaking Bad 2008'])

      const duna = makeMatch({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
      const dunaNoYear = await executeSearchQueries({
        requestIntent: makeIntent({ title: 'Duna', year: 0, kind: 'unknown' }),
        appliedIntent: applyChosenTitle(makeIntent({ title: 'Duna', year: 0, kind: 'unknown' }), duna).intent,
        extraAliases: [], chosen: duna, candidates: [duna], search: vi.fn(async () => []), signal: new AbortController().signal,
      })
      expect(dunaNoYear?.attemptedQueries).toEqual(['Duna', 'Dune', 'Duna 2021'])

      const ruptura = makeMatch({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
      const rupturaNoYear = await executeSearchQueries({
        requestIntent: makeIntent({ title: 'Ruptura', year: 0, kind: 'tv' }),
        appliedIntent: applyChosenTitle(makeIntent({ title: 'Ruptura', year: 0, kind: 'tv' }), ruptura).intent,
        extraAliases: [], chosen: ruptura, candidates: [ruptura], search: vi.fn(async () => []), signal: new AbortController().signal,
      })
      expect(rupturaNoYear?.attemptedQueries).toEqual(['Ruptura', 'Severance', 'Ruptura 2022'])
    })
  })
})
