import type { ChatIntent } from '../api/chat'
import type { SearchResult } from '../api/client'
import type { TmdbMatch } from '../api/tmdb'
import { buildSearchQuery, classifyChatError, effectiveSeason, isAbortError } from './chat'
import { titleMatchesCandidate } from './chatIdentity'
import { normalizeText } from './chatMatch'
import {
  isStrongLiveServe,
  makeYearOrigin,
  meetsSearchRequest,
  rankWithChosenIdentity,
  toRankCandidates,
  type YearOrigin,
} from './chatPick'
import type { RankedSearch } from './chatRank'
import { canonicalInfoHash } from './magnet'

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

function searchResultMergeKey(result: SearchResult): string {
  const hash = canonicalInfoHash(result.infoHash, result.magnetUri)
  if (hash) return `h:${hash}`
  return `n:${normalizeText(result.title)}|${result.size}`
}

function pickPreferredResult(a: SearchResult, b: SearchResult): SearchResult {
  const bLiveWins = !b.cached && Boolean(a.cached)
  const moreSeeds = Boolean(a.cached) === Boolean(b.cached) && b.seeders > a.seeders
  const winner = bLiveWins || moreSeeds ? b : a
  const fallback = winner === a ? b : a
  return {
    ...winner,
    categoryId: winner.categoryId || fallback.categoryId,
    category: winner.category || fallback.category,
    magnetUri: winner.magnetUri || fallback.magnetUri,
    link: winner.link || fallback.link,
    infoHash: winner.infoHash || fallback.infoHash,
    tracker: winner.tracker || fallback.tracker,
  }
}

export function mergeSearchResults(
  existing: readonly SearchResult[],
  incoming: readonly SearchResult[],
): SearchResult[] {
  const byKey = new Map<string, number>()
  const out: SearchResult[] = []
  for (const row of [...existing, ...incoming]) {
    const key = searchResultMergeKey(row)
    const idx = byKey.get(key)
    if (idx === undefined) {
      byKey.set(key, out.length)
      out.push(row)
    } else {
      out[idx] = pickPreferredResult(out[idx], row)
    }
  }
  return out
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
  readonly failed: string[]
  raw: SearchResult[]
  ranked: RankedSearch
  lastError: unknown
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
    state.raw = mergeSearchResults(state.raw, batch)
    state.ranked = rank(state.raw)
    return 'continue'
  } catch (err) {
    if (isAbortError(err)) throw err
    if (input.stillValid && !input.stillValid()) return 'canceled'
    if (!isRecoverableQueryError(err)) {
      if (state.succeeded.length === 0) throw err
      state.failed.push(query)
      return 'stop'
    }
    state.failed.push(query)
    state.lastError = err
    return 'continue'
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
  const state: QueryRunState = { succeeded: [], failed: [], raw: [], ranked: rank([]), lastError: undefined }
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
    attemptedQueries: attempted, succeededQueries: state.succeeded, failedQueries: state.failed,
    ...notices,
  }
}
