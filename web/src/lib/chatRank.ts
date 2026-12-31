import type { ChatAudio, ChatIntent, ChatMediaKind, ChatResolution } from '../api/chat'
import type { AudioFlags, SearchResult } from '../api/client'
import { effectiveSeason } from './chat'
import { extractSeasonEpisodes, extractSeasons, loneEpisodes, type Seasons } from './chatEpisodes'
import {
  classifyExtra, extractTitlePart, extractYears, normalizeText, normalizeTokens, onlyTitleWords, phraseMatches, stripAccents,
} from './chatMatch'
import { MARKER_RE, STOP_WORDS } from './chatText'
import { groupByInfoHash } from './group'
import { canonicalInfoHash } from './magnet'

export type RankVerdict = 'serve' | 'uncertain' | 'other'

export type RankReason =
  | 'title' | 'titleWords'
  | 'year' | 'noYear' | 'oddYear' | 'otherSeries'
  | 'season' | 'noSeason' | 'seasonPack' | 'loneEpisode'
  | 'episode' | 'noEpisode' | 'episodePack' | 'episodeUnmarked'
  | 'tvContent' | 'tvCategory' | 'extra' | 'audioOnly'
  | 'dualDub' | 'conflict'

export type RankIntent = Pick<ChatIntent,
  'title' | 'aliases' | 'year' | 'kind' | 'season' | 'episode' | 'resolution' | 'audio'>

// A title the catalog knows: its premiere years tell same-title series apart.
export type ChatRankCandidate = { readonly title: string; readonly year: number; readonly kind: ChatMediaKind }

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

export type RankedResult = SearchResult & { readonly rank: RankInfo }

export type RankedSearch = {
  readonly serve: RankedResult[]
  readonly uncertain: RankedResult[]
  readonly other: RankedResult[]
  readonly total: Readonly<Record<RankVerdict, number>>
}

export const RANK_SECTION_LIMIT = 10

type Assessment = { readonly verdict: RankVerdict; readonly reason?: RankReason; readonly complete?: boolean }
// What a name states, to tell whether two rows of one torrent contradict each other.
type Evidence = { readonly title: boolean; readonly seasons: number[]; readonly episodes: number[]; readonly years: number[] }
type Assessed = { readonly result: SearchResult; readonly assessment: Assessment; readonly evidence: Evidence }
type AskContext = { readonly phrases: readonly string[]; readonly titleYears: number[]; readonly otherPremieres: number[] }
type Pair = { readonly season: number; readonly episode: number }
type Lone = { readonly first: number; readonly last: number; readonly sure: number[] } | null
type Marks = { readonly seasons: Seasons; readonly pairs: readonly Pair[]; readonly lone: Lone }

const VERDICT_RANK: Readonly<Record<RankVerdict, number>> = { serve: 0, uncertain: 1, other: 2 }
const SERVE: Assessment = { verdict: 'serve' }
const COMPLETE_RE = /\bcomplet(?:[ao]s?|e)\b/i
const SOUNDTRACK_RE = /\b(?:soundtracks?|ost|trilha\s+sonora|original\s+motion\s+picture\s+score)\b/i
// Technical counts like "2 Áudios" or "2 CDs" are metadata, never title numbers.
const TITLE_COUNT_RE = /(?:^|[^a-z0-9])(?:\d{1,3}\s*(?:cds?|dvds?|discos?|discs?|audios?|idiomas?|legendas?|eps?|episodios?|episodes?|ovas?|especiais?|specials?|faixas?|tracks?|filmes?|movies?|arqs?|arquivos?|files?)|(?:cds?|dvds?|discos?|discs?|audios?|idiomas?|legendas?)\s*\d{1,3})(?=$|[^a-z0-9])/gi
const THEATER_SOURCES: ReadonlySet<string> = new Set(['cam', 'ts'])
const PREFERRED_RESOLUTIONS: readonly ChatResolution[] = ['1080p', '2160p', '720p']
// Seed floors of each band, best first: 20+, 5-19, 1-4, 0.
const SEED_BAND_FLOORS: readonly number[] = [20, 5, 1]
const AUDIO_FLAG: Readonly<Partial<Record<ChatAudio, 'dub' | 'dual'>>> = { dubbed: 'dub', dual: 'dual' }
// Same bucket as groupByInfoHash: a tracker may list a torrent twice, once without its hash.
const LISTING_SIZE_BUCKET = 10 * 1024 * 1024
const isTvCategory = (catId: number) => catId >= 5000 && catId < 6000
const isMovieCategory = (catId: number) => catId >= 2000 && catId < 3000
const isAudioCategory = (catId: number) => catId >= 3000 && catId < 4000

// By code unit, so every browser orders the same.
const compareText = (a: string, b: string) => (a < b ? -1 : Number(a > b))
const clashes = (a: readonly number[], b: readonly number[]) =>
  a.length > 0 && b.length > 0 && !a.some(n => b.includes(n))
const wrongSeason = (season: number, seasons: Seasons) =>
  season > 0 && seasons.all.size > 0 && !seasons.all.has(season)
const marksOf = (name: string): Marks => ({
  seasons: extractSeasons(name), pairs: extractSeasonEpisodes(name), lone: loneEpisodes(name),
})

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
  const hashed = new Map<string, string>()
  for (const { result, hash } of rows) {
    const key = listingKey(result)
    const known = hashed.get(key)
    // The smallest hash wins, so the result never depends on the input order.
    if (hash && key && (!known || hash < known)) hashed.set(key, hash)
  }
  const groups = new Map<string, Assessed[]>()
  for (const { result, hash } of rows) {
    const key = hash || hashed.get(listingKey(result)) || resultIdentity(result)
    const arr = groups.get(key) ?? []
    arr.push(assessResult(result, intent, ctx))
    groups.set(key, arr)
  }
  const ranked = [...groups.values()].map(members => mergeGroup(members, intent)).sort((a, b) => compareResults(a, b, intent))
  return splitByVerdict(ranked, limit)
}

const listingKey = (r: SearchResult) =>
  (r.tracker ? `${r.tracker}|${normalizeText(r.title)}|${Math.floor(r.size / LISTING_SIZE_BUCKET)}` : '')

function askContext(intent: RankIntent, candidates: readonly ChatRankCandidate[]): AskContext {
  const phrases = [intent.title, ...intent.aliases].filter(p => p.trim() !== '')
  const names = new Set(phrases.map(normalizeText))
  const otherPremieres = intent.year <= 0 ? [] : candidates
    .filter(c => c.kind === 'tv' && c.year > 0 && c.year !== intent.year && names.has(normalizeText(c.title)))
    .map(c => c.year)
  return { phrases, titleYears: phrases.flatMap(p => extractYears(p)), otherPremieres }
}

function rankPhraseMatches(phrase: string, name: string): boolean {
  if (!phraseMatches(phrase, name)) return false
  const numbers = normalizeTokens(phrase)
    .filter(tok => !MARKER_RE.test(tok) && !STOP_WORDS.has(tok) && /^\d+$/.test(tok))
  if (numbers.length === 0) return true
  const titleYears = extractYears(phrase).map(String)
  const titlePart = stripAccents(extractTitlePart(name, titleYears)).replace(TITLE_COUNT_RE, ' ')
  const titleTokens = new Set(normalizeTokens(titlePart))
  return numbers.every(n => titleTokens.has(n))
}

function extraAssessment(result: SearchResult, phrases: readonly string[]): Assessment {
  if (result.mediaKind === 'audio' || isAudioCategory(result.categoryId)) {
    return { verdict: 'other', reason: 'audioOnly' }
  }
  const extra = classifyExtra(result.title, phrases)
  if (extra === 'extra') return { verdict: 'other', reason: 'extra' }
  if (extra === 'audio') return { verdict: 'uncertain', reason: 'audioOnly' }
  if (extra === 'bonus') return { verdict: 'uncertain', reason: 'extra' }
  const normName = normalizeText(result.title)
  if (SOUNDTRACK_RE.test(normName) && !phrases.some(p => SOUNDTRACK_RE.test(normalizeText(p)))) {
    return { verdict: 'uncertain', reason: 'audioOnly' }
  }
  return SERVE
}

const hasUnambiguousTvMarks = (marks: Marks) =>
  marks.pairs.length > 0 || marks.seasons.sure.size > 0 || (marks.lone !== null && marks.lone.sure.length > 0)

function assessResult(result: SearchResult, intent: RankIntent, ctx: AskContext): Assessed {
  const name = result.title
  const marks = marksOf(name)
  const title = ctx.phrases.some(p => rankPhraseMatches(p, name))
  const season = effectiveSeason(intent)
  const evidence: Evidence = {
    title,
    seasons: [...marks.seasons.all],
    episodes: episodeMarks(marks),
    years: [...new Set(extractYears(name, ctx.titleYears))],
  }
  // A series name may carry its season's year: only one before the premiere is another series.
  const series = intent.kind === 'tv' || season > 0 || intent.episode > 0
    || (intent.kind !== 'movie' && (marks.seasons.all.size > 0 || marks.pairs.length > 0 || marks.lone !== null))
  const movieTvClash = intent.kind === 'movie' && season <= 0 && intent.episode <= 0 && hasUnambiguousTvMarks(marks)
  const content = movieTvClash
    ? { verdict: 'other' as const, reason: 'tvContent' as const }
    : contentAssessment(name, season, intent.episode, marks)
  const assessment = worstOf([
    titleAssessment(title, name, ctx.phrases),
    extraAssessment(result, ctx.phrases),
    content,
    yearAssessment(evidence.years, intent.year, series, ctx.otherPremieres),
  ])
  // Audio and TV-only category verdicts are decided after merging group attributes.
  return { result, assessment: { ...assessment, complete: assessment.verdict === 'serve' && content.complete === true }, evidence }
}

function worstOf(list: readonly Assessment[]): Assessment {
  return list.reduce((worst, a) => (VERDICT_RANK[a.verdict] > VERDICT_RANK[worst.verdict] ? a : worst))
}

function episodeMarks(marks: Marks): number[] {
  const episodes = new Set(marks.pairs.map(p => p.episode))
  const { lone } = marks
  if (!lone) return [...episodes]
  for (let n = lone.first; n <= lone.last; n++) episodes.add(n)
  for (const n of lone.sure) episodes.add(n)
  return [...episodes]
}

function titleAssessment(matched: boolean, name: string, phrases: readonly string[]): Assessment {
  if (!matched) return { verdict: 'other', reason: 'title' }
  if (!onlyTitleWords(name, phrases)) return { verdict: 'uncertain', reason: 'titleWords' }
  return SERVE
}

function contentAssessment(name: string, season: number, episode: number, marks: Marks): Assessment {
  // Only the series was asked: anything of it serves.
  if (season <= 0 && episode <= 0) return SERVE
  if (episode > 0) return episodeContent(season, episode, marks)
  return seasonContent(name, season, marks)
}

function seasonContent(name: string, season: number, marks: Marks): Assessment {
  const { seasons, pairs, lone } = marks
  if (pairs.length > 0 || lone) return { verdict: 'other', reason: 'loneEpisode' }
  if (seasons.all.size === 0) return { verdict: 'uncertain', reason: 'noSeason' }
  if (!seasons.all.has(season)) return { verdict: 'other', reason: 'season' }
  if (seasons.all.size === 1) return { verdict: 'serve', complete: COMPLETE_RE.test(name) }
  return { verdict: 'uncertain', reason: 'seasonPack' }
}

function episodeContent(season: number, episode: number, marks: Marks): Assessment {
  const { seasons, pairs, lone } = marks
  if (pairs.length > 0) return pairContent(season, episode, pairs)
  if (!lone) {
    if (seasons.all.size === 0) return { verdict: 'uncertain', reason: 'noEpisode' }
    return wrongSeason(season, seasons) ? { verdict: 'other', reason: 'season' } : { verdict: 'uncertain', reason: 'episodePack' }
  }
  if (wrongSeason(season, seasons)) return { verdict: 'other', reason: 'season' }
  if (lone.sure.includes(episode)) {
    if (season > 0 && seasons.all.size === 0) return { verdict: 'uncertain', reason: 'noSeason' }
    if (season > 0 && seasons.all.size > 1) return { verdict: 'uncertain', reason: 'seasonPack' }
    return SERVE
  }
  // A bare number after a dash is likely the episode; only the word makes it sure.
  return episode < lone.first || episode > lone.last
    ? { verdict: 'other', reason: 'episode' }
    : { verdict: 'uncertain', reason: 'episodeUnmarked' }
}

function pairContent(season: number, episode: number, pairs: readonly Pair[]): Assessment {
  const same = pairs.filter(p => p.episode === episode)
  if (same.some(p => season <= 0 || p.season === season)) return SERVE
  return same.length > 0 ? { verdict: 'other', reason: 'season' } : { verdict: 'other', reason: 'episode' }
}

function yearAssessment(years: readonly number[], asked: number, series: boolean, otherPremieres: readonly number[]): Assessment {
  return series ? seriesYear(years, asked, otherPremieres) : movieYear(years, asked)
}

function seriesYear(years: readonly number[], asked: number, otherPremieres: readonly number[]): Assessment {
  if (years.some(y => asked > 0 && y < asked)) return { verdict: 'other', reason: 'year' }
  const otherSeries = years.length === 0 ? otherPremieres.length > 0 : years.some(y => otherPremieres.includes(y))
  return otherSeries ? { verdict: 'uncertain', reason: 'otherSeries' } : SERVE
}

function movieYear(years: readonly number[], asked: number): Assessment {
  if (years.length === 0) return asked > 0 ? { verdict: 'uncertain', reason: 'noYear' } : SERVE
  if (asked > 0 && !years.includes(asked)) return { verdict: 'other', reason: 'year' }
  // "Blade.Runner.2049.2017": a number that looks like a year may belong to another title.
  const odd = asked > 0 ? years.length > 1 : years.some(y => y > new Date().getFullYear() + 1) || years.length > 1
  return odd ? { verdict: 'uncertain', reason: 'oddYear' } : SERVE
}

function audioAssessment(flags: AudioFlags | undefined, audio: ChatAudio): Assessment {
  // DUAL RU-EN exists: only DUB proves Portuguese.
  if (audio !== 'dubbed' || flags?.dub || !flags?.dual) return SERVE
  return { verdict: 'uncertain', reason: 'dualDub' }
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

function mergeGroup(members: readonly Assessed[], intent: RankIntent): RankedResult {
  const sorted = [...members].sort(compareMembers)
  const [best] = sorted
  const [merged] = groupByInfoHash(sorted.map(m => m.result))
  const live = sorted.filter(m => !m.result.cached)
  const audioFlags = mergeAudioFlags(sorted)
  const quality = mergeQuality(sorted, best.result.quality ?? merged.quality)
  const assessment = groupAssessment(sorted, intent, audioFlags)
  // groupByInfoHash keeps the primary's count; the magnet-bearing row is not always the most seeded.
  const seeders = Math.max(...(live.length > 0 ? live : sorted).map(m => m.result.seeders))
  return {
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

function groupCategoryAssessment(members: readonly Assessed[], intent: RankIntent): Assessment {
  if (intent.kind !== 'movie' || effectiveSeason(intent) > 0 || intent.episode > 0) return SERVE
  const hasTv = members.some(m => isTvCategory(m.result.categoryId))
  const hasMovie = members.some(m => isMovieCategory(m.result.categoryId))
  return hasTv && !hasMovie ? { verdict: 'uncertain', reason: 'tvCategory' } : SERVE
}

// Contradicting rows: one of them is wrong, and the name cannot say which.
function groupAssessment(
  sorted: readonly Assessed[],
  intent: RankIntent,
  audioFlags: AudioFlags | undefined,
): Assessment {
  const [best, ...rest] = sorted
  const verdict = best.assessment.verdict
  const contradicts = rest.some(m => (verdict !== 'other' && m.assessment.verdict === 'other')
    || m.evidence.title !== best.evidence.title
    || clashes(m.evidence.seasons, best.evidence.seasons)
    || clashes(m.evidence.episodes, best.evidence.episodes)
    || clashes(m.evidence.years, best.evidence.years))
  const base = contradicts ? { verdict: 'uncertain' as const, reason: 'conflict' as const } : best.assessment
  const final = worstOf([base, groupCategoryAssessment(sorted, intent), audioAssessment(audioFlags, intent.audio)])
  const complete = final.verdict === 'serve' && sorted.some(m => m.assessment.verdict === 'serve' && m.assessment.complete === true)
  return { ...final, complete }
}

function compareResults(a: RankedResult, b: RankedResult, intent: RankIntent): number {
  return VERDICT_RANK[a.rank.verdict] - VERDICT_RANK[b.rank.verdict]
    || Number(!meetsRequest(a, intent)) - Number(!meetsRequest(b, intent))
    || Number(isTheaterRecording(a)) - Number(isTheaterRecording(b))
    || Number(a.rank.seeds <= 0) - Number(b.rank.seeds <= 0)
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
