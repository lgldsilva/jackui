import type { ChatResolution } from '../api/chat'
import type { AudioFlags, SearchResult } from '../api/client'
import { normalizeText } from './chatMatch'
import {
  SERVE, VERDICT_RANK, articleMatchOf, askContext, assessResult, audioAssessment,
  groupCategoryAssessment, hasArticleRival, worstOf, yearFitOf,
  type ArticleMatch, type AskContext, type Assessed, type Assessment,
  type ChatRankCandidate, type RankIntent, type RankReason, type RankVerdict, type YearFit,
} from './chatRankAssess'
import { groupByInfoHash } from './group'
import { effectiveSeason } from './chat'
import { canonicalInfoHash } from './magnet'

export type { ChatRankCandidate, RankIntent, RankReason, RankVerdict }

export type RankInfo = {
  readonly verdict: RankVerdict
  // Why it is not a match; absent when it serves.
  readonly reason?: RankReason
  // Only when the name says so.
  readonly complete: boolean
  // Of the live rows: history rows do not prove the torrent is available.
  readonly seeds: number
  // Every row of it came from the search history.
  readonly seenBefore: boolean
}

// What is missing is only which file or audio it has, never which title it is.
const SAME_TITLE = new Set<RankReason | undefined>([
  undefined, 'seasonPack', 'episodePack', 'episodeRange', 'episodeUnmarked', 'maybeEpisode', 'noEpisode', 'noSeason', 'dualDub',
])
export const sameTitle = ({ verdict, reason }: RankInfo) => verdict !== 'other' && SAME_TITLE.has(reason)

export type RankedResult = SearchResult & { readonly rank: RankInfo }

export type RankedSearch = {
  readonly serve: RankedResult[]
  readonly uncertain: RankedResult[]
  readonly other: RankedResult[]
  readonly total: Readonly<Record<RankVerdict, number>>
}

export const RANK_SECTION_LIMIT = 10

const THEATER_SOURCES: ReadonlySet<string> = new Set(['cam', 'ts'])
const PREFERRED_RESOLUTIONS: readonly ChatResolution[] = ['1080p', '2160p', '720p']
// Seed floors of each band, best first: 20+, 5-19, 1-4, 0.
const SEED_BAND_FLOORS: readonly number[] = [20, 5, 1]
const AUDIO_FLAG: Readonly<Partial<Record<RankIntent['audio'], 'dub' | 'dual'>>> = { dubbed: 'dub', dual: 'dual' }
// Same bucket as groupByInfoHash: a tracker may list a torrent twice, once without its hash.
const LISTING_SIZE_BUCKET = 10 * 1024 * 1024

// By code unit, so every browser orders the same.
const compareText = (a: string, b: string) => (a < b ? -1 : Number(a > b))
const clashes = (a: readonly number[], b: readonly number[]) =>
  a.length > 0 && b.length > 0 && !a.some(n => b.includes(n))
const listingKey = (r: SearchResult) =>
  (r.tracker ? `${r.tracker}|${normalizeText(r.title)}|${Math.floor(r.size / LISTING_SIZE_BUCKET)}` : '')

function normalizeResolution(value?: string): ChatResolution | '' {
  const low = (value ?? '').trim().toLowerCase()
  if (low === '4k' || low === 'uhd' || low === '2160p') return '2160p'
  if (low === '1080p' || low === '720p') return low
  return ''
}

// The hash, or (private tracker, link only) name, size, tracker and link.
export function resultIdentity(result: SearchResult): string {
  return canonicalInfoHash(result.infoHash, result.magnetUri)
    || [normalizeText(result.title), result.size, result.tracker, result.link].join('|')
}

export function rankSearchResults(
  results: readonly SearchResult[],
  intent: RankIntent,
  candidates: readonly ChatRankCandidate[] = [],
  limit = RANK_SECTION_LIMIT,
): RankedSearch {
  const ctx = askContext(intent, candidates)
  const rows = results.map(result => ({ result, hash: canonicalInfoHash(result.infoHash, result.magnetUri) }))
  const hashed = indexHashesByListing(rows)
  const groups = new Map<string, Assessed[]>()
  for (const { result, hash } of rows) {
    const key = hash || hashed.get(listingKey(result)) || resultIdentity(result)
    const arr = groups.get(key) ?? []
    arr.push(assessResult(result, intent, ctx))
    groups.set(key, arr)
  }
  const merged = [...groups.values()].map(members => mergeGroup(members, intent, ctx))
  const ranked = settleLaterYears(applyArticleConflicts(merged, intent.year))
    .sort((a, b) => compareEntries(a, b, intent))
    .map(entry => entry.item)
  return splitByVerdict(ranked, limit)
}

// "The Office US 2005 S02" may be the asked series in a later year, until a live
// name states the asked one.
function settleLaterYears(entries: readonly MergedEntry[]): MergedEntry[] {
  const hasExact = entries.some(e => e.year === 'exact' && e.item.rank.verdict === 'serve' && e.item.rank.seeds > 0)
  return entries.map(e => (e.year === 'later' && hasExact ? { ...e, year: 'missing' } : e))
}

function indexHashesByListing(rows: readonly { result: SearchResult; hash: string }[]): Map<string, string> {
  const hashed = new Map<string, string>()
  for (const { result, hash } of rows) {
    const key = listingKey(result)
    const known = hashed.get(key)
    // The smallest hash wins, so the result never depends on the input order.
    if (hash && key && (!known || hash < known)) hashed.set(key, hash)
  }
  return hashed
}

type MergedEntry = { readonly item: RankedResult; readonly article: ArticleMatch; readonly year: YearFit; readonly named: boolean }

function applyArticleConflicts(entries: readonly MergedEntry[], askedYear: number): MergedEntry[] {
  const validArticles = entries.filter(e => e.item.rank.verdict !== 'other').map(e => e.article)
  return entries.map(entry => {
    const { item, article } = entry
    if (item.rank.verdict !== 'serve' || !hasArticleRival(article, validArticles, askedYear)) return entry
    const rank: RankInfo = { ...item.rank, verdict: 'uncertain', reason: 'articleMismatch', complete: false }
    return { ...entry, item: { ...item, rank } }
  })
}

function mergeAudioFlags(members: readonly Assessed[]): AudioFlags | undefined {
  const all = members.map(m => m.result.audioFlags).filter((f): f is AudioFlags => f !== undefined)
  if (all.length === 0) return undefined
  return {
    dual: all.some(f => f.dual),
    dub: all.some(f => f.dub),
    ptbr: all.some(f => f.ptbr),
    multi: all.some(f => f.multi),
    legendado: all.some(f => f.legendado),
    latino: all.some(f => f.latino),
  }
}

const resolutionOrder = (value: string) => {
  const idx = PREFERRED_RESOLUTIONS.indexOf(normalizeResolution(value))
  return idx < 0 ? PREFERRED_RESOLUTIONS.length : idx
}

function pickResolution(members: readonly Assessed[]): string | undefined {
  const values = members.map(m => m.result.quality?.resolution?.trim()).filter((r): r is string => Boolean(r))
  if (values.length === 0) return undefined
  return [...values].sort((a, b) => resolutionOrder(a) - resolutionOrder(b) || compareText(a, b))[0]
}

function pickSource(members: readonly Assessed[]): string | undefined {
  const values = members.map(m => m.result.quality?.source?.trim()).filter((s): s is string => Boolean(s))
  if (values.length === 0) return undefined
  const theater = values.filter(s => THEATER_SOURCES.has(s.toLowerCase()))
  return [...(theater.length > 0 ? theater : values)].sort(compareText)[0]
}

function mergeQuality(members: readonly Assessed[], base: SearchResult['quality']): SearchResult['quality'] {
  const resolution = pickResolution(members)
  const source = pickSource(members)
  if (!base && resolution === undefined && source === undefined) return undefined
  return {
    ...base,
    ...(resolution !== undefined ? { resolution } : {}),
    ...(source !== undefined ? { source } : {}),
  }
}

function mergeGroup(members: readonly Assessed[], intent: RankIntent, ctx: AskContext): MergedEntry {
  const sorted = [...members].sort(compareMembers)
  const [best] = sorted
  const [merged] = groupByInfoHash(sorted.map(m => m.result))
  const live = sorted.filter(m => !m.result.cached)
  const audioFlags = mergeAudioFlags(sorted)
  const quality = mergeQuality(sorted, best.result.quality ?? merged.quality)
  const assessment = groupAssessment(sorted, intent, audioFlags)
  // groupByInfoHash keeps the primary's count; the magnet-bearing row is not always the most seeded.
  const seeders = Math.max(...(live.length > 0 ? live : sorted).map(m => m.result.seeders))
  const item: RankedResult = {
    ...merged,
    title: best.result.title,
    quality,
    audioFlags,
    infoHash: merged.infoHash || sorted.find(m => m.result.infoHash)?.result.infoHash || '',
    seeders,
    rank: {
      verdict: assessment.verdict,
      reason: assessment.reason,
      complete: Boolean(assessment.complete),
      seeds: live.length > 0 ? seeders : 0,
      seenBefore: live.length === 0,
    },
  }
  return {
    item,
    article: articleMatchOf(best.result.title, best.evidence.years, ctx),
    year: yearFitOf(groupYears(sorted), intent),
    named: sorted.every(m => m.evidence.named),
  }
}

// Any name of the torrent may be the one that states the year or the country.
function groupYears(members: readonly Assessed[]): Assessed['evidence'] {
  const same = members.filter(m => m.assessment.verdict !== 'other').map(m => m.evidence)
  const best = members[0].evidence
  return { ...best, years: [...new Set([...best.years, ...same.flatMap(e => e.years)])], country: best.country || same.some(e => e.country) }
}

// "[01-10]" beside a plain "S02" of the same torrent: it is the part.
function partOfSeason(sorted: readonly Assessed[], intent: RankIntent): Assessment {
  const asked = effectiveSeason(intent) > 0 && intent.episode <= 0
  if (!asked) return SERVE
  if (sorted.some(m => m.evidence.part)) return { verdict: 'uncertain', reason: 'episodeRange' }
  if (sorted.some(m => m.assessment.verdict === 'serve' && m.assessment.complete)) return SERVE
  return sorted.find(m => m.assessment.reason === 'episodeRange' || m.assessment.reason === 'episodeUnmarked' || m.assessment.reason === 'maybeEpisode')?.assessment ?? SERVE
}

const evidenceScore = (m: Assessed) =>
  Number(Boolean(m.result.quality?.resolution?.trim())) * 2
  + Number(Boolean(m.result.audioFlags?.dub))
  + Number(Boolean(m.result.audioFlags?.dual))

const compareMembers = (a: Assessed, b: Assessed) => VERDICT_RANK[a.assessment.verdict] - VERDICT_RANK[b.assessment.verdict]
  || evidenceScore(b) - evidenceScore(a)
  || compareText(a.result.title, b.result.title)
  || compareText(a.result.tracker, b.result.tracker)
  || compareText(a.result.link, b.result.link)

// Contradicting rows: one of them is wrong, and the name cannot say which.
function groupAssessment(
  sorted: readonly Assessed[],
  intent: RankIntent,
  audioFlags: AudioFlags | undefined,
): Assessment {
  // Few sources label it, so one that does is enough.
  const adult = sorted.find(m => m.assessment.reason === 'adult')
  if (adult) return adult.assessment
  const [best, ...rest] = sorted
  const verdict = best.assessment.verdict
  const contradicts = rest.some(m => (verdict !== 'other' && m.assessment.verdict === 'other')
    || m.evidence.title !== best.evidence.title
    || clashes(m.evidence.seasons, best.evidence.seasons)
    || clashes(m.evidence.episodes, best.evidence.episodes)
    || clashes(m.evidence.years, best.evidence.years))
  const base = contradicts ? { verdict: 'uncertain' as const, reason: 'conflict' as const } : best.assessment
  const final = worstOf([base, partOfSeason(sorted, intent), groupCategoryAssessment(sorted, intent), audioAssessment(audioFlags, intent.audio)])
  const complete = final.verdict === 'serve' && sorted.some(m => m.assessment.verdict === 'serve' && m.assessment.complete === true)
  return { ...final, complete }
}

function compareEntries(first: MergedEntry, second: MergedEntry, intent: RankIntent): number {
  const a = first.item
  const b = second.item
  return VERDICT_RANK[a.rank.verdict] - VERDICT_RANK[b.rank.verdict]
    || Number(first.year === 'remake') - Number(second.year === 'remake')
    || Number(!meetsRequest(a, intent)) - Number(!meetsRequest(b, intent))
    || Number(isTheaterRecording(a)) - Number(isTheaterRecording(b))
    || Number(first.named) - Number(second.named)
    || Number(a.rank.seeds <= 0) - Number(b.rank.seeds <= 0)
    || Number(first.year === 'missing') - Number(second.year === 'missing')
    || resolutionRank(a) - resolutionRank(b)
    || seedBand(a.rank.seeds) - seedBand(b.rank.seeds)
    || a.size - b.size
    || compareText(resultIdentity(a), resultIdentity(b))
}

function meetsRequest(item: RankedResult, intent: RankIntent): boolean {
  const resolution = intent.resolution ? normalizeResolution(item.quality?.resolution) === intent.resolution : true
  const flag = AUDIO_FLAG[intent.audio]
  const audio = !flag || item.audioFlags?.[flag] === true
  return resolution && audio
}

const isTheaterRecording = (item: RankedResult) => THEATER_SOURCES.has((item.quality?.source ?? '').toLowerCase())

function resolutionRank(item: RankedResult): number {
  const rank = PREFERRED_RESOLUTIONS.indexOf(normalizeResolution(item.quality?.resolution))
  return rank < 0 ? PREFERRED_RESOLUTIONS.length : rank
}

// 0 for the best band (20+ seeds), 3 for none.
const seedBand = (seeds: number) => SEED_BAND_FLOORS.length - SEED_BAND_FLOORS.filter(floor => seeds >= floor).length

function splitByVerdict(ranked: readonly RankedResult[], limit: number): RankedSearch {
  const of = (verdict: RankVerdict) => ranked.filter(r => r.rank.verdict === verdict)
  const serve = of('serve')
  const uncertain = of('uncertain')
  const other = of('other')
  return {
    serve: serve.slice(0, limit),
    uncertain: uncertain.slice(0, limit),
    other: other.slice(0, limit),
    total: { serve: serve.length, uncertain: uncertain.length, other: other.length },
  }
}
