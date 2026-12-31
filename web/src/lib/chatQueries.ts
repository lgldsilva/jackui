import type { ChatIntent } from '../api/chat'
import type { SearchResult } from '../api/client'
import type { TmdbMatch } from '../api/tmdb'
import { buildSearchQuery, classifyChatError, effectiveSeason, isAbortError } from './chat'
import { titleMatchesCandidate } from './chatIdentity'
import { normalizeText, extractYears } from './chatMatch'
import {
  isStrongLiveServe,
  makeYearOrigin,
  meetsSearchRequest,
  rankWithChosenIdentity,
  toRankCandidates,
  type YearOrigin,
} from './chatPick'
import type { RankedSearch } from './chatRank'

export const MAX_SEARCH_QUERIES = 3

export type SavedCatalogResolution = {
  readonly chosen?: TmdbMatch
  readonly candidates: readonly TmdbMatch[]
  readonly catalogUnchecked: boolean
}

export type SavedTurnContext = {
  readonly title: string
  readonly originalTitle?: string
  readonly requestTitle: string
  readonly kind: ChatIntent['kind']
  readonly catalogYear: number
  readonly userYear: number
  readonly resolved: SavedCatalogResolution
}

export type NextQueryInput = {
  readonly requestIntent: ChatIntent
  readonly appliedIntent: ChatIntent
  readonly chosen?: TmdbMatch
  readonly candidates: readonly TmdbMatch[]
  readonly ranked: RankedSearch
  readonly attempted: readonly string[]
}

export type ExecuteSearchQueriesInput = {
  readonly requestIntent: ChatIntent
  readonly appliedIntent: ChatIntent
  readonly extraAliases: readonly string[]
  readonly chosen?: TmdbMatch
  readonly candidates: readonly TmdbMatch[]
  readonly search: (query: string, signal: AbortSignal) => Promise<SearchResult[]>
  readonly signal: AbortSignal
  readonly stillValid?: () => boolean
}

export type ExecuteSearchQueriesOutput = {
  readonly primaryQuery: string
  readonly ranked: RankedSearch
  readonly raw: SearchResult[]
  readonly attemptedQueries: string[]
  readonly succeededQueries: string[]
  readonly resultQueries: string[]
  readonly failedQueries: string[]
  readonly secondQuery?: string
  readonly secondQueryFailed?: string
}

export function makeSavedTurnContext(
  intent: Pick<ChatIntent, 'title' | 'kind'>,
  resolved: SavedCatalogResolution,
  userYear: number,
): SavedTurnContext | null {
  if (!resolved.chosen && resolved.catalogUnchecked) return null
  if (resolved.chosen) {
    return {
      title: resolved.chosen.title,
      ...(resolved.chosen.originalTitle ? { originalTitle: resolved.chosen.originalTitle } : {}),
      requestTitle: intent.title,
      kind: resolved.chosen.kind,
      catalogYear: resolved.chosen.year,
      userYear,
      resolved: { chosen: resolved.chosen, candidates: resolved.candidates, catalogUnchecked: false },
    }
  }
  return {
    title: intent.title,
    requestTitle: intent.title,
    kind: intent.kind,
    catalogYear: 0,
    userYear,
    resolved: { chosen: undefined, candidates: resolved.candidates, catalogUnchecked: false },
  }
}

export function yearOriginFromContext(saved: SavedTurnContext | null): YearOrigin | null {
  if (!saved?.resolved.chosen) return null
  return makeYearOrigin(saved.resolved.chosen, saved.userYear)
}

function isCompatibleYear(userYear: number, saved: SavedTurnContext): boolean {
  if (userYear <= 0) return true
  if (saved.userYear > 0 && userYear === saved.userYear) return true
  return saved.catalogYear > 0 && userYear === saved.catalogYear
}

export function canReuseTurnContext(
  intent: Pick<ChatIntent, 'title' | 'kind'>,
  userYear: number,
  saved: SavedTurnContext | null,
): saved is SavedTurnContext {
  if (!saved) return false
  const sameRequest = Boolean(saved.requestTitle)
    && normalizeText(intent.title) === normalizeText(saved.requestTitle)
  if (!titleMatchesCandidate(intent.title, saved) && !sameRequest) return false
  const kindOk = intent.kind === 'unknown' || saved.kind === 'unknown' || intent.kind === saved.kind
  if (!kindOk) return false
  return isCompatibleYear(userYear, saved)
}

const YEAR_WORD_RE = /\b(?:ano|year)\b/
// "sem o ano", "tira o ano", "sem filtrar pelo ano"; not "não tira o ano".
const DROP_YEAR_RE = /(\b(?:nao|not|dont|don t) )?\b(?:sem|tir(?:a|e|ar)|remov(?:a|e|er)|ignor(?:a|e|ar)|esque(?:ca|ce|cer)|qualquer|without|any|drop|ignore)(?: (?:o|esse|este|de|do|pelo|por|filtr(?:o|ar)|restring(?:ir)?|restricao|the|that|this|by|filter(?:ing)?))* (?:ano|year)\b/

function asksToDropYear(message: string): boolean {
  const asked = DROP_YEAR_RE.exec(message)
  return asked !== null && !asked[1]
}

function mentionsNormalizedTitle(message: string | undefined, title: string): boolean {
  if (!message) return false
  const target = normalizeText(title)
  if (!target) return false
  return ` ${normalizeText(message)} `.includes(` ${target} `)
}

function mentionsAnyTitle(
  message: string | undefined,
  saved: SavedTurnContext,
  extraTitles: readonly string[],
): boolean {
  if (!message) return false
  const titles = [saved.requestTitle, saved.title, saved.originalTitle ?? '', ...extraTitles]
  return titles.some((title) => mentionsNormalizedTitle(message, title))
}

function resolveReusedYear(
  intentYear: number,
  userYear: number,
  saved: SavedTurnContext,
  userMessage?: string,
  extraTitles: readonly string[] = [],
): number {
  const writtenYears = userMessage ? extractYears(userMessage) : []
  if (intentYear > 0 && writtenYears.includes(intentYear)) return intentYear
  const isKnownOrEmpty = intentYear <= 0
    || (saved.userYear > 0 && intentYear === saved.userYear)
    || (saved.catalogYear > 0 && intentYear === saved.catalogYear)
  if (!isKnownOrEmpty) return userYear
  const message = normalizeText(userMessage ?? '')
  if (asksToDropYear(message)) return 0
  const aboutYear = YEAR_WORD_RE.test(message)
  // A year only repeated is the one asked for before, never the catalog's own.
  if (intentYear > 0) return saved.userYear || (aboutYear ? intentYear : 0)
  // No year: a decision when the message is about the title or the year, an
  // omission when it only filters ("e em 4K?").
  return aboutYear || mentionsAnyTitle(userMessage, saved, extraTitles) ? 0 : saved.userYear
}

/** Restores the original requestTitle and userYear for filter-only continuations,
 * while preserving a title or year explicitly typed in the current message. */
export function applySavedTurnQuery(
  intent: ChatIntent,
  userYear: number,
  saved: SavedTurnContext,
  userMessage?: string,
): { intent: ChatIntent; userYear: number } {
  const nextYear = resolveReusedYear(intent.year, userYear, saved, userMessage, [intent.title, ...intent.aliases])
  const keepTypedTitle = Boolean(saved.requestTitle) && mentionsNormalizedTitle(userMessage, intent.title)
  const nextTitle = saved.requestTitle && !keepTypedTitle ? saved.requestTitle : intent.title
  return {
    intent: { ...intent, title: nextTitle, year: nextYear },
    userYear: nextYear,
  }
}

export function hasKnownHomonym(
  chosen: TmdbMatch | undefined,
  candidates: readonly TmdbMatch[],
): boolean {
  if (!chosen) return false
  const chosenNames = new Set(
    [chosen.title, chosen.originalTitle ?? ''].map(normalizeText).filter(Boolean),
  )
  return candidates.some((c) => {
    if (c.tmdbId === chosen.tmdbId && c.kind === chosen.kind) return false
    return [c.title, c.originalTitle ?? ''].some((raw) => {
      const norm = normalizeText(raw)
      return Boolean(norm) && chosenNames.has(norm)
    })
  })
}

function hasUsefulResult(ranked: RankedSearch, intent: ChatIntent): boolean {
  return ranked.serve.some((item) => !item.rank.seenBefore && item.rank.seeds > 0 && meetsSearchRequest(item, intent))
}

function shouldAddCatalogYear(input: NextQueryInput): boolean {
  const { chosen, requestIntent, appliedIntent, ranked, candidates } = input
  if (!chosen || chosen.year <= 0) return false
  if (requestIntent.year > 0 || effectiveSeason(requestIntent) > 0) return false
  return !hasUsefulResult(ranked, appliedIntent) || hasKnownHomonym(chosen, candidates)
}

export function nextCatalogSearchQuery(input: NextQueryInput): string | null {
  const { chosen, attempted, ranked, appliedIntent, requestIntent } = input
  if (!chosen || attempted.length >= MAX_SEARCH_QUERIES) return null
  if (ranked.serve.some((item) => isStrongLiveServe(item, appliedIntent))) return null
  const seen = new Set(attempted.map(normalizeText))
  const candidates: string[] = [
    buildSearchQuery({ ...requestIntent, title: chosen.title }),
  ]
  const original = chosen.originalTitle?.trim() ?? ''
  if (original) {
    candidates.push(buildSearchQuery({ ...requestIntent, title: original }))
  }
  if (shouldAddCatalogYear(input)) {
    candidates.push(buildSearchQuery({ ...requestIntent, title: chosen.title, year: chosen.year }))
  }
  return candidates.find((q) => q && !seen.has(normalizeText(q))) ?? null
}

function isRecoverableQueryError(err: unknown): boolean {
  const kind = classifyChatError(err).kind
  return kind === 'unavailable' || kind === 'network'
}

function buildPartialNotices(
  primaryQuery: string,
  succeeded: readonly string[],
  failed: readonly string[],
): { secondQuery?: string; secondQueryFailed?: string } {
  const primaryNorm = normalizeText(primaryQuery)
  const extraSucceeded = succeeded.filter((q) => normalizeText(q) !== primaryNorm)
  return {
    secondQuery: extraSucceeded.length > 0 ? extraSucceeded.join(' / ') : undefined,
    secondQueryFailed: failed.length > 0 ? failed.join(' / ') : undefined,
  }
}

type QueryRunState = {
  readonly succeeded: string[]
  readonly resultQueries: string[]
  readonly failed: string[]
  raw: SearchResult[]
  ranked: RankedSearch
  lastError: unknown
}

function handleQueryError(
  err: unknown,
  query: string,
  state: QueryRunState,
  stillValid?: () => boolean,
): 'continue' | 'stop' | 'canceled' {
  if (isAbortError(err)) throw err
  if (stillValid && !stillValid()) return 'canceled'
  if (!isRecoverableQueryError(err)) {
    if (state.succeeded.length === 0) throw err
    state.failed.push(query)
    return 'stop'
  }
  state.failed.push(query)
  state.lastError = err
  return 'continue'
}

async function runSingleQuery(
  query: string,
  state: QueryRunState,
  input: ExecuteSearchQueriesInput,
  rank: (raw: readonly SearchResult[]) => RankedSearch,
): Promise<'continue' | 'stop' | 'canceled'> {
  if (input.signal.aborted || (input.stillValid && !input.stillValid())) return 'canceled'
  try {
    const batch = await input.search(query, input.signal)
    if (input.stillValid && !input.stillValid()) return 'canceled'
    state.succeeded.push(query)
    if (batch.length > 0) state.resultQueries.push(query)
    state.raw = [...state.raw, ...batch]
    state.ranked = rank(state.raw)
    return 'continue'
  } catch (err) {
    return handleQueryError(err, query, state, input.stillValid)
  }
}

export async function executeSearchQueries(
  input: ExecuteSearchQueriesInput,
): Promise<ExecuteSearchQueriesOutput | null> {
  const primaryQuery = buildSearchQuery(input.requestIntent)
  if (!primaryQuery) return null
  const rankCandidates = toRankCandidates(input.candidates)
  const rank = (raw: readonly SearchResult[]) => rankWithChosenIdentity(
    raw, input.appliedIntent, input.extraAliases, rankCandidates, input.requestIntent.title,
  )
  const attempted: string[] = []
  const state: QueryRunState = {
    succeeded: [], resultQueries: [], failed: [], raw: [], ranked: rank([]), lastError: undefined,
  }
  let query: string | null = primaryQuery

  while (query) {
    attempted.push(query)
    const outcome = await runSingleQuery(query, state, input, rank)
    if (outcome === 'canceled') return null
    if (outcome === 'stop') break
    query = nextCatalogSearchQuery({
      requestIntent: input.requestIntent,
      appliedIntent: input.appliedIntent,
      chosen: input.chosen,
      candidates: input.candidates,
      ranked: state.ranked,
      attempted,
    })
  }

  if (state.succeeded.length === 0) throw state.lastError
  const notices = buildPartialNotices(primaryQuery, state.succeeded, state.failed)
  return {
    primaryQuery, ranked: state.ranked, raw: state.raw,
    attemptedQueries: attempted, succeededQueries: state.succeeded,
    resultQueries: state.resultQueries, failedQueries: state.failed,
    ...notices,
  }
}
