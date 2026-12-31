import type { ChatIntent, ChatSuggestion } from '../api/chat'
import type { SearchResult } from '../api/client'
import type { TmdbMatch, TmdbTitlesRequest } from '../api/tmdb'
import { buildSearchQuery, isAbortError } from './chat'
import { extractYears, normalizeText, phraseMatches } from './chatMatch'
import {
  RANK_SECTION_LIMIT,
  rankSearchResults,
  resultIdentity,
  type ChatRankCandidate,
  type RankIntent,
  type RankedResult,
  type RankedSearch,
} from './chatRank'

export const NOTICE_KEY = 'chat.noticeAccepted'
// Bumped when the privacy notice text grows (v2 discloses TMDB lookups and search history).
export const NOTICE_VERSION = 2
export const MAX_PICK_CARDS = 4
export const MAX_SUGGESTIONS = 6
export const SUGGEST_CONCURRENCY = 2

const IMDB_ID_RE = /^tt\d{5,12}$/
const THEATER_SOURCES: ReadonlySet<string> = new Set(['cam', 'ts'])
const PREFERRED_RESOLUTIONS: readonly string[] = ['1080p', '2160p', '720p']

export const suggestionKey = (s: Pick<ChatSuggestion, 'title' | 'year'>): string =>
  (s.year > 0 ? `${s.title} ${s.year}` : s.title)

export const candidateKey = (c: Pick<TmdbMatch, 'kind' | 'tmdbId'>): string =>
  `${c.kind}:${c.tmdbId}`

export function isNoticeAccepted(stored: unknown): boolean {
  return stored === NOTICE_VERSION
}

export function isValidImdbId(id: string | undefined): id is string {
  return typeof id === 'string' && IMDB_ID_RE.test(id)
}

export function toTitlesRequest(
  source: Pick<ChatIntent, 'title' | 'year' | 'kind'>,
): TmdbTitlesRequest {
  const body: TmdbTitlesRequest = { query: source.title.trim() }
  if (source.year > 0) body.year = source.year
  if (source.kind === 'movie' || source.kind === 'tv') body.kind = source.kind
  return body
}

function titleMatchesCandidate(query: string, candidate: TmdbMatch): boolean {
  const asked = normalizeText(query)
  if (!asked) return false
  const names = [candidate.title, candidate.originalTitle ?? ''].map(normalizeText).filter(Boolean)
  return names.includes(asked)
}

export function isExactCatalogMatch(
  intent: Pick<ChatIntent, 'title' | 'year' | 'kind'>,
  candidate: TmdbMatch,
): boolean {
  if (!titleMatchesCandidate(intent.title, candidate)) return false
  if (intent.year > 0 && candidate.year !== intent.year) return false
  if ((intent.kind === 'movie' || intent.kind === 'tv') && candidate.kind !== intent.kind) return false
  return true
}

export function pickExactCandidate(
  intent: Pick<ChatIntent, 'title' | 'year' | 'kind'>,
  candidates: readonly TmdbMatch[],
): TmdbMatch | null {
  const matches = candidates.filter((c) => isExactCatalogMatch(intent, c))
  return matches.length === 1 ? matches[0] : null
}

export function toRankCandidates(candidates: readonly TmdbMatch[]): ChatRankCandidate[] {
  return candidates.map((c) => ({
    title: c.title,
    ...(c.originalTitle ? { originalTitle: c.originalTitle } : {}),
    year: c.year,
    kind: c.kind,
  }))
}

function dedupeAliases(items: readonly string[], excludedNorm: ReadonlySet<string>): string[] {
  const seen = new Set<string>(excludedNorm)
  const out: string[] = []
  for (const raw of items) {
    const trimmed = raw.trim()
    const norm = normalizeText(trimmed)
    if (!trimmed || !norm || seen.has(norm)) continue
    seen.add(norm)
    out.push(trimmed)
  }
  return out
}

export type AppliedChoice = {
  readonly intent: ChatIntent
  readonly extraAliases: string[]
}

/** Applies a chosen catalog title for source search: catalog identity wins, and
 * AI-only aliases stay separate so alone they can yield at most "uncertain". */
export function applyChosenTitle(intent: ChatIntent, chosen: TmdbMatch): AppliedChoice {
  const titleNorm = normalizeText(chosen.title)
  const catalogAliases = dedupeAliases([chosen.originalTitle ?? ''], new Set([titleNorm]))
  const identityNorm = new Set([titleNorm, ...catalogAliases.map(normalizeText)])
  const extraAliases = dedupeAliases(intent.aliases, identityNorm)
  return {
    intent: {
      ...intent,
      title: chosen.title,
      aliases: catalogAliases,
      year: chosen.year > 0 ? chosen.year : intent.year,
      kind: chosen.kind,
    },
    extraAliases,
  }
}

/** Applies a chosen catalog title for library lookup: keep the user's year so
 * e.g. a 2025 episode file still matches a show that premiered in 2022. */
export function applyChosenLibraryTitle(intent: ChatIntent, chosen: TmdbMatch): ChatIntent {
  const baseNorm = new Set([normalizeText(intent.title), ...intent.aliases.map(normalizeText)])
  const added = dedupeAliases([chosen.title, chosen.originalTitle ?? ''], baseNorm)
  return {
    ...intent,
    aliases: [...intent.aliases, ...added],
  }
}

function matchesChosenMovieYear(
  name: string,
  chosenYear: number,
  phrases: readonly string[],
): boolean {
  const matched = phrases.filter((p) => phraseMatches(p, name))
  const pool = matched.length > 0 ? matched : phrases
  return pool.some((p) => {
    const years = extractYears(name, extractYears(p))
    return years.length === 0 || years.includes(chosenYear)
  })
}

function sameTitleCandidate(candidate: TmdbMatch, chosen: TmdbMatch, phrases: readonly string[]): boolean {
  const known = new Set([chosen.title, chosen.originalTitle ?? '', ...phrases].map(normalizeText).filter(Boolean))
  return [candidate.title, candidate.originalTitle ?? ''].map(normalizeText).some((n) => n !== '' && known.has(n))
}

function otherSeriesPremieres(
  chosen: TmdbMatch,
  phrases: readonly string[],
  candidates: readonly TmdbMatch[],
): number[] {
  return candidates
    .filter((c) => (
      c.kind === 'tv'
      && c.tmdbId !== chosen.tmdbId
      && c.year > 0
      && c.year !== chosen.year
      && sameTitleCandidate(c, chosen, phrases)
    ))
    .map((c) => c.year)
}

function matchesChosenSeriesYear(
  name: string,
  chosenYear: number,
  phrases: readonly string[],
  otherPremieres: readonly number[],
): boolean {
  const matched = phrases.filter((p) => phraseMatches(p, name))
  const pool = matched.length > 0 ? matched : phrases
  return pool.some((p) => {
    const years = extractYears(name, extractYears(p))
    if (years.length === 0) return otherPremieres.length === 0
    return !years.some((y) => y < chosenYear || otherPremieres.includes(y))
  })
}

/** Demote library files whose filename contradicts the chosen release to "maybe":
 * for movies, any different year; for series, any year before the chosen premiere,
 * any other known homonym's premiere year, or no year when homonyms are known. */
export function partitionByChosenMovieYear<T extends { readonly name: string }>(
  items: readonly T[],
  maybe: readonly T[],
  intent: Pick<ChatIntent, 'title' | 'aliases'>,
  chosen?: TmdbMatch,
  candidates: readonly TmdbMatch[] = [],
): { items: T[]; maybe: T[] } {
  if (!chosen || chosen.year <= 0 || (chosen.kind !== 'movie' && chosen.kind !== 'tv')) {
    return { items: [...items], maybe: [...maybe] }
  }
  const phrases = [intent.title, ...intent.aliases]
  const otherPremieres = chosen.kind === 'tv' ? otherSeriesPremieres(chosen, phrases, candidates) : []
  const fits = (name: string) => (
    chosen.kind === 'tv'
      ? matchesChosenSeriesYear(name, chosen.year, phrases, otherPremieres)
      : matchesChosenMovieYear(name, chosen.year, phrases)
  )
  const confirmed: T[] = []
  const demoted: T[] = []
  for (const item of items) {
    if (fits(item.name)) confirmed.push(item)
    else demoted.push(item)
  }
  return { items: confirmed, maybe: [...maybe, ...demoted] }
}

function normalizeResolution(value?: string): string {
  const low = (value ?? '').trim().toLowerCase()
  if (low === '4k' || low === 'uhd' || low === '2160p') return '2160p'
  if (low === '1080p' || low === '720p') return low
  return ''
}

export function meetsSearchRequest(item: RankedResult, intent: RankIntent): boolean {
  const resOk = intent.resolution ? normalizeResolution(item.quality?.resolution) === intent.resolution : true
  if (!resOk) return false
  if (intent.audio === 'dubbed') return item.audioFlags?.dub === true
  if (intent.audio === 'dual') return item.audioFlags?.dual === true
  return true
}

function isStrongLiveServe(item: RankedResult, intent: RankIntent): boolean {
  return item.rank.verdict === 'serve'
    && !item.rank.seenBefore
    && item.rank.seeds > 0
    && meetsSearchRequest(item, intent)
}

export function needsOriginalTitleSearch(
  ranked: RankedSearch,
  intent: RankIntent,
  firstQuery: string,
  originalTitle?: string,
): string | null {
  const alt = originalTitle?.trim() ?? ''
  if (!alt) return null
  if (ranked.serve.some((item) => isStrongLiveServe(item, intent))) return null
  const secondQuery = buildSearchQuery({ ...intent, title: alt })
  if (!secondQuery || normalizeText(secondQuery) === normalizeText(firstQuery)) return null
  return secondQuery
}

function assessWithExtraAliases(
  item: RankedResult,
  intent: RankIntent,
  extraAliases: readonly string[],
  candidates: readonly ChatRankCandidate[],
): RankedResult | null {
  for (const alias of extraAliases) {
    const trial = rankSearchResults([item], { ...intent, title: alias, aliases: [] }, candidates, 1)
    const hit = trial.serve[0] ?? trial.uncertain[0]
    if (!hit) continue
    return {
      ...item,
      rank: {
        ...item.rank,
        verdict: 'uncertain',
        reason: hit.rank.reason ?? 'titleWords',
        complete: false,
      },
    }
  }
  return null
}

function compareUncertain(a: RankedResult, b: RankedResult, intent: RankIntent): number {
  const resRank = (x: RankedResult) => {
    const idx = PREFERRED_RESOLUTIONS.indexOf(normalizeResolution(x.quality?.resolution))
    return idx < 0 ? PREFERRED_RESOLUTIONS.length : idx
  }
  const theater = (x: RankedResult) => Number(THEATER_SOURCES.has((x.quality?.source ?? '').toLowerCase()))
  const textCmp = (x: string, y: string) => (x < y ? -1 : Number(x > y))
  return Number(!meetsSearchRequest(a, intent)) - Number(!meetsSearchRequest(b, intent))
    || theater(a) - theater(b)
    || Number(a.rank.seeds <= 0) - Number(b.rank.seeds <= 0)
    || resRank(a) - resRank(b)
    || a.size - b.size
    || textCmp(resultIdentity(a), resultIdentity(b))
}

export function rankWithChosenIdentity(
  raw: readonly SearchResult[],
  chosenIntent: RankIntent,
  extraAliases: readonly string[],
  candidates: readonly ChatRankCandidate[],
): RankedSearch {
  if (extraAliases.length === 0) {
    return rankSearchResults(raw, chosenIntent, candidates)
  }
  const full = rankSearchResults(raw, chosenIntent, candidates, Math.max(raw.length, RANK_SECTION_LIMIT))
  const promoted: RankedResult[] = []
  const keptOther: RankedResult[] = []
  for (const item of full.other) {
    const hit = item.rank.reason === 'title'
      ? assessWithExtraAliases(item, chosenIntent, extraAliases, candidates)
      : null
    if (hit) promoted.push(hit)
    else keptOther.push(item)
  }
  if (promoted.length === 0) {
    return {
      serve: full.serve.slice(0, RANK_SECTION_LIMIT),
      uncertain: full.uncertain.slice(0, RANK_SECTION_LIMIT),
      other: keptOther.slice(0, RANK_SECTION_LIMIT),
      total: full.total,
    }
  }
  const uncertain = [...full.uncertain, ...promoted].sort((a, b) => compareUncertain(a, b, chosenIntent))
  return {
    serve: full.serve.slice(0, RANK_SECTION_LIMIT),
    uncertain: uncertain.slice(0, RANK_SECTION_LIMIT),
    other: keptOther.slice(0, RANK_SECTION_LIMIT),
    total: {
      serve: full.serve.length,
      uncertain: uncertain.length,
      other: keptOther.length,
    },
  }
}

export async function mapWithConcurrency<T, R>(
  items: readonly T[],
  limit: number,
  worker: (item: T, index: number) => Promise<R>,
): Promise<R[]> {
  const results = new Array<R>(items.length)
  let nextIdx = 0
  const count = Math.min(Math.max(1, limit), items.length)
  const runners = Array.from({ length: count }, async () => {
    while (nextIdx < items.length) {
      const idx = nextIdx++
      results[idx] = await worker(items[idx], idx)
    }
  })
  await Promise.all(runners)
  return results
}

export type EnrichedSuggestions = {
  readonly suggestions: ChatSuggestion[]
  readonly keys: string[]
  readonly matches: Record<string, TmdbMatch | null>
  readonly unchecked: boolean
  readonly filteredEmpty: boolean
}

type SuggestOutcome =
  | { readonly state: 'ok'; readonly suggestion: ChatSuggestion; readonly match: TmdbMatch }
  | { readonly state: 'ambiguous'; readonly suggestion: ChatSuggestion }
  | { readonly state: 'missing' }
  | { readonly state: 'error'; readonly suggestion: ChatSuggestion }

function resolveSuggestionOutcome(
  suggestion: ChatSuggestion,
  candidates: readonly TmdbMatch[],
): SuggestOutcome {
  const exact = pickExactCandidate(suggestion, candidates)
  if (exact) {
    const next: ChatSuggestion = {
      title: suggestion.title,
      year: exact.year > 0 ? exact.year : suggestion.year,
      kind: exact.kind,
    }
    return { state: 'ok', suggestion: next, match: exact }
  }
  if (candidates.some((c) => titleMatchesCandidate(suggestion.title, c))) {
    return { state: 'ambiguous', suggestion }
  }
  return { state: 'missing' }
}

export async function enrichSuggestions(
  rawSuggestions: readonly ChatSuggestion[],
  fetchTitles: (req: TmdbTitlesRequest, signal?: AbortSignal) => Promise<TmdbMatch[]>,
  signal?: AbortSignal,
  initialKeys?: readonly string[],
): Promise<EnrichedSuggestions> {
  const list = rawSuggestions.slice(0, MAX_SUGGESTIONS)
  const keysIn = list.map((_, idx) => initialKeys?.[idx] ?? `${idx}`)
  const outcomes = await mapWithConcurrency(list, SUGGEST_CONCURRENCY, async (s): Promise<SuggestOutcome> => {
    try {
      const found = await fetchTitles(toTitlesRequest(s), signal)
      return resolveSuggestionOutcome(s, found)
    } catch (err) {
      if (isAbortError(err)) throw err
      return { state: 'error', suggestion: s }
    }
  })
  const suggestions: ChatSuggestion[] = []
  const keys: string[] = []
  const matches: Record<string, TmdbMatch | null> = {}
  let unchecked = false
  outcomes.forEach((out, idx) => {
    if (out.state === 'missing') return
    suggestions.push(out.suggestion)
    keys.push(keysIn[idx])
    if (out.state === 'ok') matches[suggestionKey(out.suggestion)] = out.match
    if (out.state === 'error') unchecked = true
  })
  return { suggestions, keys, matches, unchecked, filteredEmpty: list.length > 0 && suggestions.length === 0 }
}
