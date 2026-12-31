import type { ChatIntent } from '../api/chat'
import { extractSeasonEpisodes, extractSeasons, loneEpisodes } from './chatEpisodes'
import { extractYears, normalizeText, onlyTitleWords, phraseMatches, stripAccents } from './chatMatch'
import type { ChatRankCandidate, RankReason } from './chatRank'

export type KnownMediaCategory = 'tv' | 'movie' | 'unknown'

export type IdentityCandidate = ChatRankCandidate & {
  readonly tmdbId?: number
}

export type IdentifyInput = {
  readonly name: string
  readonly chosen: IdentityCandidate
  readonly candidates: readonly IdentityCandidate[]
  readonly request: Pick<ChatIntent, 'title' | 'aliases'>
  readonly category?: KnownMediaCategory
}

export type IdentityDecision =
  | { readonly identified: true }
  | { readonly identified: false; readonly reason: RankReason }

const IDENTIFIED: IdentityDecision = { identified: true }
const TITLE_EP_WORD_RE = /\b(?:epis[oó]dio|episode|ep\.?)\s*(\d{1,3})\b/gi
const COUNTRY_CODE_RE = /(?:^|[^a-z0-9])(us|uk|au|nz)(?=$|[^a-z0-9])/gi

const fail = (reason: RankReason): IdentityDecision => ({ identified: false, reason })

export function knownCategoryFromId(categoryId: number | undefined): KnownMediaCategory {
  if (categoryId === undefined) return 'unknown'
  if (categoryId >= 5000 && categoryId < 6000) return 'tv'
  if (categoryId >= 2000 && categoryId < 3000) return 'movie'
  return 'unknown'
}

export function dedupeAliases(items: readonly string[], excludedNorm: ReadonlySet<string>): string[] {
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

export function titleMatchesCandidate(
  query: string,
  candidate: Pick<ChatRankCandidate, 'title' | 'originalTitle'>,
): boolean {
  const asked = normalizeText(query)
  if (!asked) return false
  const names = [candidate.title, candidate.originalTitle ?? ''].map(normalizeText).filter(Boolean)
  return names.includes(asked)
}

export function titleVariantMatchesCandidate(
  query: string,
  candidate: Pick<ChatRankCandidate, 'title' | 'originalTitle'>,
): boolean {
  const trimmed = query.trim()
  if (!normalizeText(trimmed)) return false
  if (titleMatchesCandidate(trimmed, candidate)) return true
  return [candidate.title, candidate.originalTitle ?? ''].some((raw) => {
    const name = raw.trim()
    return Boolean(name) && phraseMatches(trimmed, name) && onlyTitleWords(name, [trimmed])
  })
}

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

function hasLaterSeasonMarker(name: string): boolean {
  const { all } = extractSeasons(name)
  if (all.size === 0 || all.has(1)) return false
  for (const season of all) {
    if (season > 1) return true
  }
  return false
}

function chosenIdentityPhrases(
  request: Pick<ChatIntent, 'title' | 'aliases'>,
  chosen: IdentityCandidate,
): string[] {
  const base = [chosen.title, chosen.originalTitle ?? '']
  const variants = [request.title, ...request.aliases]
    .filter((p) => titleVariantMatchesCandidate(p, chosen))
  return dedupeAliases([...base, ...variants], new Set())
}

function matchesChosenIdentity(name: string, identityPhrases: readonly string[]): boolean {
  if (identityPhrases.length === 0) return false
  return identityPhrases.some((p) => phraseMatches(p, name))
    && onlyTitleWords(name, identityPhrases)
}

function candidateNames(c: Pick<ChatRankCandidate, 'title' | 'originalTitle'>): string[] {
  return [c.title, c.originalTitle ?? ''].map(normalizeText).filter(Boolean)
}

function sameTitleCandidate(
  candidate: IdentityCandidate,
  chosen: IdentityCandidate,
  phrases: readonly string[],
): boolean {
  const known = new Set([chosen.title, chosen.originalTitle ?? '', ...phrases].map(normalizeText).filter(Boolean))
  return candidateNames(candidate).some((n) => known.has(n))
}

function isOtherCandidate(candidate: IdentityCandidate, chosen: IdentityCandidate): boolean {
  if (chosen.tmdbId !== undefined && candidate.tmdbId !== undefined) {
    return candidate.tmdbId !== chosen.tmdbId
  }
  const chosenNames = new Set(candidateNames(chosen))
  const sameName = candidateNames(candidate).some((n) => chosenNames.has(n))
  return candidate.kind !== chosen.kind || candidate.year !== chosen.year || !sameName
}

function otherHomonyms(
  chosen: IdentityCandidate,
  phrases: readonly string[],
  candidates: readonly IdentityCandidate[],
  kind?: IdentityCandidate['kind'],
): IdentityCandidate[] {
  return candidates.filter((c) => (
    isOtherCandidate(c, chosen)
    && (!kind || c.kind === kind)
    && sameTitleCandidate(c, chosen, phrases)
  ))
}

type EvalContext = {
  readonly name: string
  readonly category: KnownMediaCategory
  readonly chosenYear: number
  readonly pool: readonly string[]
  readonly isSeriesFile: boolean
  readonly hasLaterSeason: boolean
  readonly countryAllowed: readonly string[]
  readonly otherPremieres: readonly number[]
  readonly hasMovieHomonym: boolean
  readonly hasAnyHomonym: boolean
}

function evaluatePool(
  ctx: EvalContext,
  checkYears: (years: readonly number[], c: EvalContext) => IdentityDecision,
): IdentityDecision {
  let firstFailure: IdentityDecision | null = null
  for (const phrase of ctx.pool) {
    const decision = checkYears(extractYears(ctx.name, extractYears(phrase)), ctx)
    if (decision.identified) return IDENTIFIED
    if (!firstFailure) firstFailure = decision
  }
  return firstFailure ?? IDENTIFIED
}

function checkMovieYears(years: readonly number[], ctx: EvalContext): IdentityDecision {
  if (years.length === 0) return ctx.hasAnyHomonym ? fail('noYear') : IDENTIFIED
  return years.includes(ctx.chosenYear) ? IDENTIFIED : fail('year')
}

function checkMovieIdentity(ctx: EvalContext): IdentityDecision {
  if (ctx.isSeriesFile) return fail('tvContent')
  if (ctx.category === 'tv') return fail('tvCategory')
  if (ctx.chosenYear <= 0) return IDENTIFIED
  return evaluatePool(ctx, checkMovieYears)
}

function checkYearlessSeries(ctx: EvalContext): IdentityDecision {
  if (ctx.otherPremieres.length > 0) return fail('otherSeries')
  if (ctx.hasMovieHomonym && !ctx.isSeriesFile && ctx.category !== 'tv') return fail('noYear')
  return IDENTIFIED
}

function checkLaterSeriesYear(ctx: EvalContext): IdentityDecision {
  if (ctx.isSeriesFile) return ctx.hasLaterSeason ? IDENTIFIED : fail('oddYear')
  return ctx.category === 'tv' ? IDENTIFIED : fail('oddYear')
}

function checkSeriesYears(years: readonly number[], ctx: EvalContext): IdentityDecision {
  if (years.length === 0) return checkYearlessSeries(ctx)
  if (years.some((y) => y < ctx.chosenYear)) return fail('year')
  if (years.some((y) => ctx.otherPremieres.includes(y))) return fail('otherSeries')
  if (ctx.otherPremieres.length > 0) {
    return years.includes(ctx.chosenYear) ? IDENTIFIED : fail('otherSeries')
  }
  if (years.every((y) => y === ctx.chosenYear)) return IDENTIFIED
  return checkLaterSeriesYear(ctx)
}

function checkSeriesIdentity(ctx: EvalContext): IdentityDecision {
  if (hasUnexpectedCountryCode(ctx.name, ctx.countryAllowed)) return fail('titleWords')
  if (!ctx.isSeriesFile && ctx.category === 'movie') return fail('movieCategory')
  if (ctx.chosenYear <= 0) return IDENTIFIED
  return evaluatePool(ctx, checkSeriesYears)
}

function buildEvalContext(input: IdentifyInput, identityPhrases: readonly string[]): EvalContext {
  const { name, chosen, candidates, request } = input
  const allPhrases = [request.title, ...request.aliases]
  const matched = identityPhrases.filter((p) => phraseMatches(p, name))
  const otherTv = chosen.kind === 'tv' ? otherHomonyms(chosen, allPhrases, candidates, 'tv') : []
  return {
    name,
    category: input.category ?? 'unknown',
    chosenYear: chosen.year,
    pool: matched.length > 0 ? matched : identityPhrases,
    isSeriesFile: hasSeriesMarkers(name, identityPhrases),
    hasLaterSeason: hasLaterSeasonMarker(name),
    countryAllowed: [chosen.title, chosen.originalTitle ?? '', request.title],
    otherPremieres: otherTv.filter((c) => c.year > 0 && c.year !== chosen.year).map((c) => c.year),
    hasMovieHomonym: chosen.kind === 'tv' && otherHomonyms(chosen, allPhrases, candidates, 'movie').length > 0,
    hasAnyHomonym: chosen.kind === 'movie' && otherHomonyms(chosen, allPhrases, candidates).length > 0,
  }
}

/** Single source of truth deciding whether a library filename or search result
 * title positively identifies the chosen catalog work (movie or series).
 * Anything not positively identified is kept as "maybe" in the library and
 * "uncertain" in search — never dropped and never promoted. */
export function identifyChosenTitle(input: IdentifyInput): IdentityDecision {
  const { name, chosen, request } = input
  if (chosen.kind !== 'movie' && chosen.kind !== 'tv') return IDENTIFIED
  const identityPhrases = chosenIdentityPhrases(request, chosen)
  if (!matchesChosenIdentity(name, identityPhrases)) return fail('titleWords')
  const ctx = buildEvalContext(input, identityPhrases)
  return chosen.kind === 'tv' ? checkSeriesIdentity(ctx) : checkMovieIdentity(ctx)
}
