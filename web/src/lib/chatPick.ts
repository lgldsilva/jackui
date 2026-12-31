import type { ChatIntent, ChatSuggestion } from '../api/chat'
import type { SearchResult } from '../api/client'
import type { TmdbMatch, TmdbTitlesRequest } from '../api/tmdb'
import { buildSearchQuery, isAbortError } from './chat'
import { extractSeasonEpisodes, extractSeasons, loneEpisodes } from './chatEpisodes'
import { extractYears, normalizeText, onlyTitleWords, phraseMatches, stripAccents } from './chatMatch'
import {
  RANK_SECTION_LIMIT,
  rankSearchResults,
  resultIdentity,
  type ChatRankCandidate,
  type RankIntent,
  type RankReason,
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
const TITLE_EP_WORD_RE = /\b(?:epis[oó]dio|episode|ep\.?)\s*(\d{1,3})\b/gi
const COUNTRY_CODE_RE = /(?:^|[^a-z0-9])(us|uk|au|nz)(?=$|[^a-z0-9])/gi
const THEATER_SOURCES: ReadonlySet<string> = new Set(['cam', 'ts'])
const PREFERRED_RESOLUTIONS: readonly string[] = ['1080p', '2160p', '720p']

const isTvCategoryId = (catId: number) => catId >= 5000 && catId < 6000

function extractCountryCodes(text: string): Set<string> {
  const out = new Set<string>()
  const plain = stripAccents(text)
  COUNTRY_CODE_RE.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = COUNTRY_CODE_RE.exec(plain)) !== null) {
    out.add(match[1].toLowerCase())
  }
  return out
}

function hasUnexpectedCountryCode(name: string, allowedSources: readonly string[]): boolean {
  const found = extractCountryCodes(name)
  if (found.size === 0) return false
  const allowed = new Set<string>()
  for (const src of allowedSources) {
    for (const code of extractCountryCodes(src)) allowed.add(code)
  }
  for (const code of found) {
    if (!allowed.has(code)) return true
  }
  return false
}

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

function titleVariantMatchesCandidate(query: string, candidate: TmdbMatch): boolean {
  const trimmed = query.trim()
  if (!normalizeText(trimmed)) return false
  if (titleMatchesCandidate(trimmed, candidate)) return true
  return [candidate.title, candidate.originalTitle ?? ''].some((raw) => {
    const name = raw.trim()
    return Boolean(name) && phraseMatches(trimmed, name) && onlyTitleWords(name, [trimmed])
  })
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

/** Keeps the catalog year out of source search queries for series when the user
 * did not supply a year (season/episode queries already omit it). Classification
 * still uses the full chosen intent with the catalog year. */
export function queryIntentForSearch(
  appliedIntent: ChatIntent,
  userYear: number,
): ChatIntent {
  if (appliedIntent.kind === 'tv' && userYear <= 0) {
    return { ...appliedIntent, year: 0 }
  }
  return appliedIntent
}

/** Applies a chosen catalog title for library lookup: keep the user's year except
 * when it equals the chosen series's premiere year, so e.g. a 2025 episode file
 * still matches a show that premiered in 2022. */
export function applyChosenLibraryTitle(intent: ChatIntent, chosen: TmdbMatch): ChatIntent {
  const baseNorm = new Set([normalizeText(intent.title), ...intent.aliases.map(normalizeText)])
  const added = dedupeAliases([chosen.title, chosen.originalTitle ?? ''], baseNorm)
  const isSeriesPremiereYear = chosen.kind === 'tv' && chosen.year > 0 && intent.year === chosen.year
  return {
    ...intent,
    aliases: [...intent.aliases, ...added],
    year: isSeriesPremiereYear ? 0 : intent.year,
  }
}

function titleEpisodeNumbers(phrases: readonly string[]): Set<number> {
  const nums = new Set<number>()
  for (const phrase of phrases) {
    TITLE_EP_WORD_RE.lastIndex = 0
    let match: RegExpExecArray | null
    while ((match = TITLE_EP_WORD_RE.exec(phrase)) !== null) {
      nums.add(Number(match[1]))
    }
  }
  return nums
}

function hasSeriesMarkers(name: string, phrases: readonly string[]): boolean {
  if (extractSeasonEpisodes(name).length > 0) return true
  if (extractSeasons(name).sure.size > 0) return true
  const lone = loneEpisodes(name)
  if (!lone || lone.sure.length === 0) return false
  const allowed = titleEpisodeNumbers(phrases)
  return lone.sure.some((n) => !allowed.has(n))
}

function matchesChosenMovieYear(
  name: string,
  chosenYear: number,
  phrases: readonly string[],
  hasHomonym: boolean,
): boolean {
  if (hasSeriesMarkers(name, phrases)) return false
  const matched = phrases.filter((p) => phraseMatches(p, name))
  const pool = matched.length > 0 ? matched : phrases
  return pool.some((p) => {
    const years = extractYears(name, extractYears(p))
    if (years.length === 0) return !hasHomonym
    return years.includes(chosenYear)
  })
}

function sameTitleCandidate(candidate: TmdbMatch, chosen: TmdbMatch, phrases: readonly string[]): boolean {
  const known = new Set([chosen.title, chosen.originalTitle ?? '', ...phrases].map(normalizeText).filter(Boolean))
  return [candidate.title, candidate.originalTitle ?? ''].map(normalizeText).some((n) => n !== '' && known.has(n))
}

function hasOtherHomonym(
  chosen: TmdbMatch,
  phrases: readonly string[],
  candidates: readonly TmdbMatch[],
  kind?: TmdbMatch['kind'],
): boolean {
  return candidates.some((c) => (
    c.tmdbId !== chosen.tmdbId
    && (!kind || c.kind === kind)
    && sameTitleCandidate(c, chosen, phrases)
  ))
}

function chosenIdentityPhrases(
  intent: Pick<ChatIntent, 'title' | 'aliases'>,
  chosen: TmdbMatch,
): string[] {
  const base = [chosen.title, chosen.originalTitle ?? '']
  const variants = [intent.title, ...intent.aliases]
    .filter((p) => titleVariantMatchesCandidate(p, chosen))
  return dedupeAliases([...base, ...variants], new Set())
}

function matchesChosenIdentity(name: string, identityPhrases: readonly string[]): boolean {
  if (identityPhrases.length === 0) return false
  return identityPhrases.some((p) => phraseMatches(p, name))
    && onlyTitleWords(name, identityPhrases)
}

type SeriesYearRules = {
  readonly chosenYear: number
  readonly otherPremieres: readonly number[]
  readonly hasMovieHomonym: boolean
}

function otherHomonymYears(
  chosen: TmdbMatch,
  phrases: readonly string[],
  candidates: readonly TmdbMatch[],
  kind: TmdbMatch['kind'],
): number[] {
  return candidates
    .filter((c) => (
      c.kind === kind
      && c.tmdbId !== chosen.tmdbId
      && c.year > 0
      && c.year !== chosen.year
      && sameTitleCandidate(c, chosen, phrases)
    ))
    .map((c) => c.year)
}

function matchesChosenSeriesYear(
  name: string,
  phrases: readonly string[],
  rules: SeriesYearRules,
): boolean {
  const matched = phrases.filter((p) => phraseMatches(p, name))
  const pool = matched.length > 0 ? matched : phrases
  const isSeriesFile = hasSeriesMarkers(name, phrases)
  return pool.some((p) => {
    const years = extractYears(name, extractYears(p))
    if (years.length === 0) {
      if (rules.otherPremieres.length > 0) return false
      return !rules.hasMovieHomonym || isSeriesFile
    }
    if (years.some((y) => y < rules.chosenYear || rules.otherPremieres.includes(y))) return false
    if (rules.otherPremieres.length > 0) return years.includes(rules.chosenYear)
    return isSeriesFile || years.every((y) => y === rules.chosenYear)
  })
}

/** Demote library files whose filename does not match the chosen title (original
 * or recognized variant) or contradicts/leaves ambiguous the chosen release:
 * for movies, series markers, any different year, or no year when homonyms are known;
 * for series, unexpected country codes (US/UK/AU/NZ), any year before the chosen premiere,
 * any other known series homonym's premiere year, missing premiere year when another
 * homonymous series is known, any year different from the premiere without series markers,
 * or no year when homonyms are known (unless it has series markers and no other series homonym). */
export function partitionByChosenMovieYear<T extends { readonly name: string }>(
  items: readonly T[],
  maybe: readonly T[],
  intent: Pick<ChatIntent, 'title' | 'aliases'>,
  chosen?: TmdbMatch,
  candidates: readonly TmdbMatch[] = [],
): { items: T[]; maybe: T[] } {
  if (!chosen || (chosen.kind !== 'movie' && chosen.kind !== 'tv')) {
    return { items: [...items], maybe: [...maybe] }
  }
  const allPhrases = [intent.title, ...intent.aliases]
  const identityPhrases = chosenIdentityPhrases(intent, chosen)
  const countryAllowed = [chosen.title, chosen.originalTitle ?? '', intent.title]
  const rules: SeriesYearRules = {
    chosenYear: chosen.year,
    otherPremieres: chosen.kind === 'tv' ? otherHomonymYears(chosen, allPhrases, candidates, 'tv') : [],
    hasMovieHomonym: chosen.kind === 'tv' && hasOtherHomonym(chosen, allPhrases, candidates, 'movie'),
  }
  const anyHomonymForMovie = chosen.kind === 'movie' && hasOtherHomonym(chosen, allPhrases, candidates)
  const fitsYear = (name: string) => {
    if (chosen.year <= 0) return true
    if (chosen.kind === 'tv') return matchesChosenSeriesYear(name, identityPhrases, rules)
    return matchesChosenMovieYear(name, chosen.year, identityPhrases, anyHomonymForMovie)
  }
  const hasBadCountry = (name: string) => (
    chosen.kind === 'tv' && hasUnexpectedCountryCode(name, countryAllowed)
  )
  const confirmed: T[] = []
  const demoted: T[] = []
  for (const item of items) {
    if (matchesChosenIdentity(item.name, identityPhrases) && !hasBadCountry(item.name) && fitsYear(item.name)) {
      confirmed.push(item)
    } else {
      demoted.push(item)
    }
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

const asUncertain = (item: RankedResult, reason: RankReason): RankedResult => ({
  ...item,
  rank: { ...item.rank, verdict: 'uncertain', reason, complete: false },
})

function rankOtherSeriesPremieres(
  chosenIntent: RankIntent,
  phrases: readonly string[],
  candidates: readonly ChatRankCandidate[],
): number[] {
  if (chosenIntent.year <= 0) return []
  const known = new Set(phrases.map(normalizeText).filter(Boolean))
  return candidates
    .filter((c) => (
      c.kind === 'tv'
      && c.year > 0
      && c.year !== chosenIntent.year
      && [c.title, c.originalTitle ?? ''].map(normalizeText).some((n) => n !== '' && known.has(n))
    ))
    .map((c) => c.year)
}

function demoteSeriesServeReason(
  item: RankedResult,
  chosenIntent: RankIntent,
  candidates: readonly ChatRankCandidate[],
  requestedTitle?: string,
): RankReason | null {
  if (chosenIntent.kind !== 'tv') return null
  const phrases = dedupeAliases([chosenIntent.title, ...chosenIntent.aliases], new Set())
  const countryAllowed = requestedTitle ? [...phrases, requestedTitle] : phrases
  if (hasUnexpectedCountryCode(item.title, countryAllowed)) return 'titleWords'
  if (chosenIntent.year <= 0) return null
  const titleYears = [...new Set(phrases.flatMap((p) => extractYears(p)))]
  const years = [...new Set(extractYears(item.title, titleYears))]
  const otherPremieres = rankOtherSeriesPremieres(chosenIntent, phrases, candidates)
  if (otherPremieres.length > 0) {
    const hasChosen = years.includes(chosenIntent.year)
    const hasOther = years.some((y) => otherPremieres.includes(y))
    return hasChosen && !hasOther ? null : 'otherSeries'
  }
  if (years.length === 0) return null
  const isTvMarked = hasSeriesMarkers(item.title, phrases) || isTvCategoryId(item.categoryId)
  return !isTvMarked && years.some((y) => y !== chosenIntent.year) ? 'oddYear' : null
}

function splitPromotedOther(
  other: readonly RankedResult[],
  chosenIntent: RankIntent,
  extraAliases: readonly string[],
  candidates: readonly ChatRankCandidate[],
): { promoted: RankedResult[]; keptOther: RankedResult[] } {
  if (extraAliases.length === 0) return { promoted: [], keptOther: [...other] }
  const promoted: RankedResult[] = []
  const keptOther: RankedResult[] = []
  for (const item of other) {
    const hit = item.rank.reason === 'title'
      ? assessWithExtraAliases(item, chosenIntent, extraAliases, candidates)
      : null
    if (hit) promoted.push(hit)
    else keptOther.push(item)
  }
  return { promoted, keptOther }
}

export function rankWithChosenIdentity(
  raw: readonly SearchResult[],
  chosenIntent: RankIntent,
  extraAliases: readonly string[],
  candidates: readonly ChatRankCandidate[],
  requestedTitle?: string,
): RankedSearch {
  const full = rankSearchResults(raw, chosenIntent, candidates, Math.max(raw.length, RANK_SECTION_LIMIT))
  const keptServe: RankedResult[] = []
  const demotedServe: RankedResult[] = []
  for (const item of full.serve) {
    const reason = demoteSeriesServeReason(item, chosenIntent, candidates, requestedTitle)
    if (reason) demotedServe.push(asUncertain(item, reason))
    else keptServe.push(item)
  }
  const { promoted, keptOther } = splitPromotedOther(full.other, chosenIntent, extraAliases, candidates)
  if (demotedServe.length === 0 && promoted.length === 0) {
    return {
      serve: full.serve.slice(0, RANK_SECTION_LIMIT),
      uncertain: full.uncertain.slice(0, RANK_SECTION_LIMIT),
      other: full.other.slice(0, RANK_SECTION_LIMIT),
      total: full.total,
    }
  }
  const uncertain = [...full.uncertain, ...demotedServe, ...promoted]
    .sort((a, b) => compareUncertain(a, b, chosenIntent))
  return {
    serve: keptServe.slice(0, RANK_SECTION_LIMIT),
    uncertain: uncertain.slice(0, RANK_SECTION_LIMIT),
    other: keptOther.slice(0, RANK_SECTION_LIMIT),
    total: {
      serve: keptServe.length,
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
  readonly originYears: Record<string, number>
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
  if (candidates.some((c) => titleVariantMatchesCandidate(suggestion.title, c))) {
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
  const originYears: Record<string, number> = {}
  const matches: Record<string, TmdbMatch | null> = {}
  let unchecked = false
  outcomes.forEach((out, idx) => {
    if (out.state === 'missing') return
    const key = keysIn[idx]
    suggestions.push(out.suggestion)
    keys.push(key)
    originYears[key] = list[idx].year
    if (out.state === 'ok') matches[suggestionKey(out.suggestion)] = out.match
    if (out.state === 'error') unchecked = true
  })
  return { suggestions, keys, originYears, matches, unchecked, filteredEmpty: list.length > 0 && suggestions.length === 0 }
}
