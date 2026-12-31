import { describe, expect, it, vi } from 'vitest'
import type { ChatIntent } from '../api/chat'
import type { SearchResult } from '../api/client'
import type { TmdbMatch } from '../api/tmdb'
import { applyChosenTitle, rankWithChosenIdentity, toRankCandidates } from './chatPick'
import {
  MAX_SEARCH_QUERIES,
  canReuseTurnContext,
  executeSearchQueries,
  hasKnownHomonym,
  makeSavedTurnContext,
  mergeSearchResults,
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

describe('chatQueries', () => {
  describe('mergeSearchResults', () => {
    it('deduplicates by infoHash preferring live results and backfilling missing metadata', () => {
      const hash = 'a'.repeat(40)
      const cached = makeRelease('Duna.2021.1080p', {
        infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}`, cached: true, seeders: 50,
        categoryId: 2000, category: 'Movies', tracker: 'History',
      })
      const live = makeRelease('Duna.2021.1080p', {
        infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}`, cached: false, seeders: 8,
        categoryId: 0, category: '', tracker: 'TrackerB',
      })
      const merged = mergeSearchResults([cached], [live])
      expect(merged).toHaveLength(1)
      expect(merged[0].cached).toBe(false)
      expect(merged[0].seeders).toBe(8)
      expect(merged[0].tracker).toBe('TrackerB')
      expect(merged[0].categoryId).toBe(2000)
      expect(merged[0].category).toBe('Movies')
    })

    it('falls back to normalized name + size when no infoHash exists and never drops distinct items', () => {
      const a = makeRelease('Duna.2021.1080p', { infoHash: '', magnetUri: '', size: 100, seeders: 3 })
      const b = makeRelease('duna 2021 1080p', { infoHash: '', magnetUri: '', size: 100, seeders: 12 })
      const c = makeRelease('Duna.2021.1080p', { infoHash: '', magnetUri: '', size: 200, seeders: 1 })
      const merged = mergeSearchResults([a], [b, c])
      expect(merged).toHaveLength(2)
      expect(merged[0].seeders).toBe(12)
      expect(merged[1].size).toBe(200)
    })

    it('keeps distinct infoHashes even with identical title and size', () => {
      const h1 = '1'.repeat(40)
      const h2 = '2'.repeat(40)
      const a = makeRelease('Duna.2021.1080p', { infoHash: h1, magnetUri: `magnet:?xt=urn:btih:${h1}` })
      const b = makeRelease('Duna.2021.1080p', { infoHash: h2, magnetUri: `magnet:?xt=urn:btih:${h2}` })
      expect(mergeSearchResults([a], [b])).toHaveLength(2)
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
  })
})
