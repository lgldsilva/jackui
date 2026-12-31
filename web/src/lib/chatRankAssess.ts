import type { ChatAudio, ChatIntent, ChatMediaKind } from '../api/chat'
import type { AudioFlags, SearchResult } from '../api/client'
import { effectiveSeason } from './chat'
import { extractSeasonEpisodes, extractSeasons, loneEpisodes, mayBeLastEpisode, readCountsAsNumbers, saysMoreThanSeason, type Seasons } from './chatEpisodes'
import {
  classifyExtra, extractTitlePart, extractYears, normalizeText, normalizeTokens, onlyTitleWords, stripAccents,
} from './chatMatch'
import { MARKER_RE, STOP_WORDS } from './chatText'

export type RankVerdict = 'serve' | 'uncertain' | 'other'

export type RankReason =
  | 'title' | 'titleWords' | 'articleMismatch'
  | 'year' | 'noYear' | 'oddYear' | 'otherSeries'
  | 'season' | 'noSeason' | 'seasonPack' | 'loneEpisode' | 'episodeRange'
  | 'episode' | 'noEpisode' | 'episodePack' | 'episodeUnmarked' | 'maybeEpisode'
  | 'tvContent' | 'tvCategory' | 'movieCategory'
  | 'extra' | 'audioOnly' | 'book' | 'game' | 'adult'
  | 'dualDub' | 'conflict'

export type RankIntent = Pick<ChatIntent,
  'title' | 'aliases' | 'year' | 'kind' | 'season' | 'episode' | 'resolution' | 'audio'>

// A title the catalog knows: its premiere years tell same-title series apart.
export type ChatRankCandidate = {
  readonly title: string
  readonly originalTitle?: string
  readonly year: number
  readonly kind: ChatMediaKind
}

export type Assessment = { readonly verdict: RankVerdict; readonly reason?: RankReason; readonly complete?: boolean }
// What a name states, to tell whether two rows of one torrent contradict each other.
export type Evidence = {
  readonly title: boolean
  readonly seasons: number[]
  readonly episodes: number[]
  readonly years: number[]
  readonly hasTvMarks: boolean
  readonly country: boolean
  readonly part: boolean
  readonly named: boolean
}
export type Assessed = { readonly result: SearchResult; readonly assessment: Assessment; readonly evidence: Evidence }
export type ArticleMatch = { readonly exact: number[]; readonly diff: number[]; readonly years: number[] }
export type AskContext = {
  readonly phrases: readonly string[]
  readonly phraseArticles: readonly ArticleTitle[]
  readonly titleYears: number[]
  readonly otherPremieres: number[]
}
type ArticleTitle = { readonly article: string; readonly core: string }
type Pair = { readonly season: number; readonly episode: number }
type Lone = { readonly first: number; readonly last: number; readonly sure: number[] } | null
type Leftover = '' | 'number' | 'part' | 'last'
type Marks = { readonly seasons: Seasons; readonly pairs: readonly Pair[]; readonly lone: Lone; readonly leftover: Leftover }

export const VERDICT_RANK: Readonly<Record<RankVerdict, number>> = { serve: 0, uncertain: 1, other: 2 }
export const SERVE: Assessment = { verdict: 'serve' }

const COMPLETE_RE = /\bcomplet(?:[ao]s?|e)\b/i
const SOUNDTRACK_RE = /\b(?:soundtracks?|ost|trilha\s+sonora|original\s+motion\s+picture\s+score)\b/i
// Technical counts like "2 Áudios" or "2 CDs" are metadata, never title numbers.
const TITLE_COUNT_RE = /(?:^|[^a-z0-9])(?:\d{1,3}\s*(?:cds?|dvds?|discos?|discs?|audios?|idiomas?|legendas?|eps?|episodios?|episodes?|ovas?|especiais?|specials?|faixas?|tracks?|filmes?|movies?|arqs?|arquivos?|files?)|(?:cds?|dvds?|discos?|discs?|audios?|idiomas?|legendas?)\s*\d{1,3})(?=$|[^a-z0-9])/gi
// Parenthesized sequel markers like "(Parte Dois)", "(Parte II)" or "(Episódio 4)" belong to the title.
const PAREN_SEQUEL_RE = /\([\s._]*(?:part(?:e)?|pt\.?|cap[ií]tulo|chapter|vol(?:ume)?\.?|epis[oó]dio|episode|ep\.?)[\s._-]+(?:\d{1,3}|[ivxlc]{1,6}|um|uma|dois|duas|tr[eê]s|quatro|cinco|seis|sete|oito|nove|dez|one|two|three|four|five|six|seven|eight|nine|ten)[\s._]*\)/gi
const TITLE_EP_RE = /\b(?:epis[oó]dio|episode|ep\.?)\s*(\d{1,3}|[ivxlc]{1,6})\b/gi
const BOOK_EXT_RE = /\.(?:epub|mobi|azw3|pdf|cbr|cbz)(?=$|[^a-z0-9])/i
const ISO_EXT_RE = /\.iso(?=$|[^a-z0-9])/i
// Bare scene "REPACK" is valid on video releases; only game repacker groups or ISO+game hints reject.
const GAME_GROUP_RE = /\b(?:fitgirl|dodi|elamigos|skidrow|tenoke|kaoskrew|empress)\b|\b(?:game|pc)\s+repack\b/gi
const GAME_ISO_HINT_RE = /\b(?:repack|dlc|dlcs|gog|plaza|codex|rune|crack|cracked|installer|setup)\b|\bv\d+\.\d+/i
const LEADING_ARTICLES: ReadonlySet<string> = new Set(['the', 'a', 'an', 'o', 'os', 'as', 'um', 'uma'])

const isGameCategory = (catId: number) => (catId >= 1000 && catId < 2000) || (catId >= 4000 && catId < 5000)
const isBookCategory = (catId: number) => catId >= 7000 && catId < 8000
const isTvCategory = (catId: number) => catId >= 5000 && catId < 6000
const isMovieCategory = (catId: number) => catId >= 2000 && catId < 3000
const isAdultCategory = (catId: number) => catId >= 6000 && catId < 7000
const isAudioCategory = (catId: number) => catId >= 3000 && catId < 4000
const wrongSeason = (season: number, seasons: Seasons) =>
  season > 0 && seasons.all.size > 0 && !seasons.all.has(season)
function marksOf(name: string, matched: readonly string[]): Marks {
  const seasons = extractSeasons(name)
  return { seasons, pairs: extractSeasonEpisodes(name), lone: loneEpisodes(name), leftover: leftoverOf(name, seasons.rest, matched) }
}

const NUMBER_RE = /(?:^|[^a-z0-9])(\d{1,3})(?![a-z0-9])/gi
// "Vol1", "Part 2 of 2", "Pt.II", "Volume Two"; the "5.1" of "PT 5.1" is
// audio, a "DVD9" is a kind of disc and "PT 10 bits" is Portuguese.
const PART_RE = /(?:^|[^a-z0-9])(?:(?:vol(?:ume)?|parte?|pt(?![ ._-]*\d+[ ._-]*(?:bits?|[aá]udios?|legendas?|idiomas?|ch|fps|[gm]i?b|eps?|epis[oó]dios?|episodes?)(?![a-z0-9]))|dis[ck]o?|cd|dvd(?=0?[1-4](?!\d)|[ ._-]+(?!0?[59](?!\d))))[ ._-]*\d{1,3}(?![a-z0-9]|[._][0-2](?![0-9]))|(?:vol(?:ume)?|parte?|pt|dis[ck]o?)[ ._-]+(?:i{1,3}|iv|vi{0,3}|one|two|three|four|um|uma|dois|duas|tr[eê]s|quatro|final)(?![a-z0-9]))/i
const ORDINAL_PART_RE = /(?:^|[^a-z0-9])(?:\d{1,2}(?:[aªº°]|st|nd|rd|th)|primeir[ao]|segund[ao]|terceir[ao]|[uú]ltim[ao]|first|second|third|final|last)[ ._-]+(?:parte?|volume|metade|half)(?![a-z0-9])/i
const namesPart = (text: string) => PART_RE.test(text) || ORDINAL_PART_RE.test(text)

// What is left once the season, the title and the format are taken out. A bare
// number may well be which episodes a pack holds, written in a way nobody
// taught us to read; a volume is never the whole season.
function leftoverOf(name: string, rest: string, matched: readonly string[]): Leftover {
  if (namesPart(name) && !matched.some(namesPart)) return 'part'
  if (mayBeLastEpisode(name)) return 'last'
  const inTitle = matched.map(p => [...p.matchAll(NUMBER_RE)].map(m => m[1]))
  const found = [...rest.matchAll(NUMBER_RE)].map(m => m[1])
  // Each number of the title excuses one of the name: "9-1-1 S02 [01-09]".
  const explained = inTitle.some(title => {
    const left = [...title]
    return found.every(n => left.includes(n) && left.splice(left.indexOf(n), 1).length > 0)
  })
  return found.length === 0 || explained ? '' : 'number'
}

const unwrapParenSequel = (name: string) => name.replace(PAREN_SEQUEL_RE, m => ` ${m.slice(1, -1)} `)

function phraseEpisodeNumbers(phrase: string): string[] {
  TITLE_EP_RE.lastIndex = 0
  const out: string[] = []
  let match: RegExpExecArray | null
  while ((match = TITLE_EP_RE.exec(phrase)) !== null) {
    out.push(...normalizeTokens(match[1]))
  }
  return out
}

function isMovieTitleEpisode(name: string, phrases: readonly string[]): boolean {
  const nameEps = phraseEpisodeNumbers(name)
  if (nameEps.length === 0) return false
  return phrases.some(p => {
    const asked = phraseEpisodeNumbers(p)
    return asked.length > 0 && asked.some(n => nameEps.includes(n))
  })
}

function extractRankTitlePart(name: string, allowedYears: readonly string[], keepEpisodeWord: boolean): string {
  const unwrapped = unwrapParenSequel(name)
  const prepared = keepEpisodeWord
    ? unwrapped.replace(TITLE_EP_RE, (_, num: string) => `titleref ${num}`)
    : unwrapped
  return extractTitlePart(prepared, allowedYears)
}

function splitArticleTitle(raw: string): ArticleTitle {
  const words = normalizeText(raw).split(/\s+/).filter(Boolean)
  const start = words.findIndex(tok => !MARKER_RE.test(tok))
  if (start < 0) return { article: '', core: '' }
  const first = words[start]
  const hasArticle = LEADING_ARTICLES.has(first) && start + 1 < words.length
  const rest = words.slice(hasArticle ? start + 1 : start)
  return { article: hasArticle ? first : '', core: normalizeTokens(rest.join(' ')).join(' ') }
}

export function askContext(intent: RankIntent, candidates: readonly ChatRankCandidate[]): AskContext {
  const phrases = [intent.title, ...intent.aliases].filter(p => p.trim() !== '')
  const phraseArticles = phrases.map(splitArticleTitle)
  const names = new Set(phrases.map(normalizeText))
  const sameName = (c: ChatRankCandidate) =>
    [c.title, c.originalTitle ?? ''].map(normalizeText).some(n => n !== '' && names.has(n))
  const otherPremieres = intent.year <= 0 ? [] : candidates
    .filter(c => c.kind === 'tv' && c.year > 0 && c.year !== intent.year && sameName(c))
    .map(c => c.year)
  return { phrases, phraseArticles, titleYears: phrases.flatMap(p => extractYears(p)), otherPremieres }
}

function matchesPhraseCore(phrase: string, name: string, titleYears: readonly number[]): boolean {
  const corePhrase = splitArticleTitle(phrase).core || phrase
  const coreTokens = normalizeTokens(corePhrase)
  const target = coreTokens.filter(t => !MARKER_RE.test(t))
  const baseTarget = target.length > 0 ? target : coreTokens
  if (baseTarget.length === 0) return false
  const keepEp = phraseEpisodeNumbers(phrase).length > 0
  const titlePart = stripAccents(extractRankTitlePart(name, titleYears.map(String), keepEp)).replace(TITLE_COUNT_RE, ' ')
  const titleTokens = normalizeTokens(titlePart)
  if (baseTarget.every(tok => /^\d+$/.test(tok))) {
    const first = titleTokens.findIndex(tok => !MARKER_RE.test(tok))
    // The article left the phrase above, so it leaves the name too: "The 100".
    const start = LEADING_ARTICLES.has(titleTokens[first]) ? first + 1 : first
    return baseTarget.every((tok, i) => titleTokens[start + i] === tok)
  }
  const fullTokens = new Set(normalizeTokens(unwrapParenSequel(name)))
  const words = baseTarget.filter(tok => !STOP_WORDS.has(tok))
  const wordMatch = (words.length > 0 ? words : baseTarget).every(tok => fullTokens.has(tok))
  if (!wordMatch) return false
  const numbers = coreTokens.filter(tok => !MARKER_RE.test(tok) && !STOP_WORDS.has(tok) && /^\d+$/.test(tok))
  if (numbers.length === 0) return true
  const titleSet = new Set(titleTokens)
  return numbers.every(n => titleSet.has(n))
}

// "The Empress" is a series: a group's name inside the asked title proves nothing.
function namesGameGroup(title: string, phrases: readonly string[]): boolean {
  const groups = title.match(GAME_GROUP_RE) ?? []
  return groups.some(group => !phrases.some(p => normalizeText(p).includes(normalizeText(group))))
}

function mediaTypeAssessment(result: SearchResult, phrases: readonly string[]): Assessment {
  const { title, categoryId, mediaKind } = result
  if (isAdultCategory(categoryId)) return { verdict: 'other', reason: 'adult' }
  if (BOOK_EXT_RE.test(title) || isBookCategory(categoryId)) return { verdict: 'other', reason: 'book' }
  if (isGameCategory(categoryId) || namesGameGroup(title, phrases) || (ISO_EXT_RE.test(title) && GAME_ISO_HINT_RE.test(title))) {
    return { verdict: 'other', reason: 'game' }
  }
  if (mediaKind === 'audio' || isAudioCategory(categoryId)) return { verdict: 'other', reason: 'audioOnly' }
  return extraAssessment(title, phrases)
}

function extraAssessment(title: string, phrases: readonly string[]): Assessment {
  const extra = classifyExtra(title, phrases)
  if (extra === 'extra') return { verdict: 'other', reason: 'extra' }
  if (extra === 'audio') return { verdict: 'uncertain', reason: 'audioOnly' }
  if (extra === 'bonus') return { verdict: 'uncertain', reason: 'extra' }
  const normName = normalizeText(title)
  if (SOUNDTRACK_RE.test(normName) && !phrases.some(p => SOUNDTRACK_RE.test(normalizeText(p)))) {
    return { verdict: 'uncertain', reason: 'audioOnly' }
  }
  return SERVE
}

const hasUnambiguousTvMarks = (marks: Marks, ignoreLoneEpisode = false) =>
  marks.pairs.length > 0 || marks.seasons.sure.size > 0
  || (!ignoreLoneEpisode && marks.lone !== null && marks.lone.sure.length > 0)

export function assessResult(result: SearchResult, intent: RankIntent, ctx: AskContext): Assessed {
  const name = result.title
  const matched = ctx.phrases.filter(p => matchesPhraseCore(p, name, ctx.titleYears))
  const marks = marksOf(name, matched)
  const title = matched.length > 0
  const season = effectiveSeason(intent)
  const ignoreLone = intent.kind === 'movie' && season <= 0 && intent.episode <= 0 && isMovieTitleEpisode(name, ctx.phrases)
  const hasTvMarks = hasUnambiguousTvMarks(marks, ignoreLone)
  const evidence: Evidence = {
    title,
    seasons: [...marks.seasons.all],
    episodes: episodeMarks(marks),
    years: [...new Set(extractYears(name, ctx.titleYears))],
    hasTvMarks,
    country: namesCountry(name, matched),
    part: marks.leftover === 'part',
    named: season > 0 && intent.episode <= 0 && saysMoreThanSeason(name),
  }
  const series = intent.kind === 'tv' || season > 0 || intent.episode > 0
    || (intent.kind !== 'movie' && (marks.seasons.all.size > 0 || marks.pairs.length > 0 || marks.lone !== null))
  const movieTvClash = intent.kind === 'movie' && season <= 0 && intent.episode <= 0 && hasTvMarks
  const content = movieTvClash
    ? { verdict: 'other' as const, reason: 'tvContent' as const }
    : contentAssessment(name, season, intent.episode, marks)
  const assessment = worstOf([
    mediaTypeAssessment(result, ctx.phrases),
    titleAssessment(title, name, ctx.phrases),
    // Of equal doubts the first is shown: which title it is matters more than what the pack holds.
    yearAssessment(evidence.years, intent.year, series, ctx.otherPremieres),
    content,
  ])
  return { result, assessment: { ...assessment, complete: assessment.verdict === 'serve' && content.complete === true }, evidence }
}

export function worstOf(list: readonly Assessment[]): Assessment {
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
  if (!onlyTitleWords(unwrapParenSequel(name), phrases)) return { verdict: 'uncertain', reason: 'titleWords' }
  return SERVE
}

function contentAssessment(name: string, season: number, episode: number, marks: Marks): Assessment {
  if (season <= 0 && episode <= 0) return SERVE
  const read = (as: Marks) => (episode > 0 ? episodeContent(season, episode, as) : seasonContent(name, season, as))
  const first = read(marks)
  return first.verdict === 'other' ? read(marksOf(readCountsAsNumbers(name), [])) : first
}

function hasEpisodeRange(season: number, marks: Marks): boolean {
  const seasonEps = marks.pairs.filter(p => p.season === season).map(p => p.episode)
  if (new Set(seasonEps).size > 1) return true
  return marks.pairs.length === 0 && marks.lone !== null && marks.lone.last > marks.lone.first
}

function seasonContent(name: string, season: number, marks: Marks): Assessment {
  const { seasons, pairs, lone } = marks
  const hasEps = pairs.length > 0 || lone !== null
  if (seasons.all.size === 0) {
    return hasEps ? { verdict: 'other', reason: 'loneEpisode' } : { verdict: 'uncertain', reason: 'noSeason' }
  }
  if (!seasons.all.has(season)) return { verdict: 'other', reason: 'season' }
  if (seasons.all.size > 1) return { verdict: 'uncertain', reason: 'seasonPack' }
  const complete = COMPLETE_RE.test(name)
  if (marks.leftover === 'part') return { verdict: 'uncertain', reason: 'episodeRange' }
  if (marks.leftover === 'last' && !hasEps) return { verdict: 'uncertain', reason: 'maybeEpisode' }
  if (!hasEps) return marks.leftover && !complete ? { verdict: 'uncertain', reason: 'episodeUnmarked' } : { verdict: 'serve', complete }
  if (!hasEpisodeRange(season, marks)) return { verdict: 'other', reason: 'loneEpisode' }
  return complete ? { verdict: 'serve', complete: true } : { verdict: 'uncertain', reason: 'episodeRange' }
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
  const odd = asked > 0 ? years.length > 1 : years.some(y => y > new Date().getFullYear() + 1) || years.length > 1
  return odd ? { verdict: 'uncertain', reason: 'oddYear' } : SERVE
}

export function audioAssessment(flags: AudioFlags | undefined, audio: ChatAudio): Assessment {
  // DUAL RU-EN exists: only DUB proves Portuguese.
  if (audio !== 'dubbed' || flags?.dub || !flags?.dual) return SERVE
  return { verdict: 'uncertain', reason: 'dualDub' }
}

// "The Office US": which of the series with that name.
const COUNTRY_RE = /(?:^|[^a-z0-9])(?:us|uk|au|nz)(?![a-z0-9])/i
const namesCountry = (name: string, matched: readonly string[]) =>
  COUNTRY_RE.test(name) && !matched.some(p => COUNTRY_RE.test(p))

export type YearFit = 'exact' | 'fine' | 'later' | 'missing' | 'remake'

// Another year on a first season is likely a remake. Later seasons carry their
// own year, so there it only yields to a name that states the asked one ('later').
export function yearFitOf({ years, seasons, country }: Evidence, intent: RankIntent): YearFit {
  if (intent.year <= 0) return 'fine'
  if (years.includes(intent.year)) return 'exact'
  if (effectiveSeason(intent) > 1) return years.length > 0 || country ? 'later' : 'fine'
  return years.length > 0 && seasons.every(n => n <= 1) ? 'remake' : 'missing'
}

export function groupCategoryAssessment(members: readonly Assessed[], intent: RankIntent): Assessment {
  const hasTv = members.some(m => isTvCategory(m.result.categoryId))
  const hasMovie = members.some(m => isMovieCategory(m.result.categoryId))
  const isSeriesAsk = intent.kind === 'tv' || effectiveSeason(intent) > 0 || intent.episode > 0
  if (isSeriesAsk) {
    const hasTvEvidence = hasTv || members.some(m => m.evidence.hasTvMarks)
    return hasMovie && !hasTvEvidence ? { verdict: 'uncertain', reason: 'movieCategory' } : SERVE
  }
  if (intent.kind !== 'movie') return SERVE
  return hasTv && !hasMovie ? { verdict: 'uncertain', reason: 'tvCategory' } : SERVE
}

export function articleMatchOf(title: string, years: number[], ctx: AskContext): ArticleMatch {
  const titlePart = extractRankTitlePart(title, ctx.titleYears.map(String), false)
  const nameArt = splitArticleTitle(titlePart)
  const exact: number[] = []
  const diff: number[] = []
  if (!nameArt.core) return { exact, diff, years }
  ctx.phraseArticles.forEach((phraseArt, idx) => {
    if (phraseArt.core !== nameArt.core) return
    if (phraseArt.article === nameArt.article) exact.push(idx)
    else diff.push(idx)
  })
  return { exact, diff, years }
}

export function hasArticleRival(
  item: ArticleMatch,
  others: readonly ArticleMatch[],
  askedYear: number,
): boolean {
  if (askedYear > 0 && item.years.includes(askedYear)) return false
  // The asked title is the first phrase: a name that is only an alias yields to it.
  const rivals = item.exact.length > 0 ? item.diff.filter(idx => idx === 0) : item.diff
  if (rivals.length === 0 || item.years.length === 0) return false
  return others.some(other =>
    other.exact.some(idx => rivals.includes(idx))
    && other.years.some(y => !item.years.includes(y)))
}
