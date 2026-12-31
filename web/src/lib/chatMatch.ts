import type { ChatIntent } from '../api/chat'
import { MARKER_RE, NUMBER_WORDS, STOP_WORDS, normalizeText, normalizeTokens, stripAccents } from './chatText'

export { normalizeText, normalizeTokens, stripAccents } from './chatText'

export type LibraryFit = 'yes' | 'maybe' | 'no'

const DIMENSION_RE = /(?:^|[^a-z0-9])\d{3,4}[x×]\d{3,4}p?(?=$|[^a-z0-9])/gi
// Separate integer units from decimal sizes so "2021.10bit" or "2021.5GB" never swallows the release year.
const INT_UNIT_RE = /(?:^|[^a-z0-9])\d+[._\s-]*(?:kbps|mbps|kbit|mbit|khz|hz|bit|fps|gib|mib|kib|tib|gb|mb|kb|tb|ch)(?=$|[^a-z0-9])/gi
const DEC_UNIT_RE = /(?:^|[^a-z0-9])\d{1,3}[.,]\d{1,3}[._\s-]*(?:fps|gib|mib|kib|tib|gb|mb|kb|tb)(?=$|[^a-z0-9])/gi
const RESOLUTION_RE = /(?:^|[^a-z0-9])(?:\d{3,4}[pi]|4k|8k|hdr10\+?)(?=$|[^a-z0-9])/gi
const CODEC_RE = /(?:^|[^a-z0-9])(?:[hx][._\s-]?26[45]|mpeg[._\s-]?[24]|(?:e[._\s-]?)?ac[._\s-]?3|dts[._\s-]?(?:x|hd(?:[._\s-]?ma)?)|av1|vp9|hevc|avc|xvid|divx)(?=$|[^a-z0-9])/gi
const AUDIO_CODEC_CH_RE = /(?:^|[^a-z0-9])(?:aac|ac3|eac3|ddp?|dd\+|dts|truehd|atmos|flac|opus|lpcm|pcm)[._\s-]*[1-9](?:[._\s-][0-9])?(?:[._\s-][0-9])?(?:ch)?(?=$|[^a-z0-9])/gi
// Runs before the integer units, which would eat the "0ch" and leave a title number.
const CH_LAYOUT_RE = /(?:^|[^a-z0-9])(?:[579][._\s]1[._\s][246]|[1-9][._\s]\d)[._\s-]*ch(?=$|[^a-z0-9])/gi
const AUDIO_CH_RE = /(?:^|[^a-z0-9])[1-9]\.[0-9](?:\.[0-9])?(?:ch)?(?=$|[^a-z0-9])/gi
const SE_TOKEN_RE = /(?:^|[^a-z0-9])(?:[st]\d{1,3}(?:[._\s-]*e\d{1,3})+(?:-\s*e?\d{1,3})?|s\d{1,3}|\d{1,2}x\d{1,3})(?=$|[^a-z0-9])/gi

const YEAR_RE = /(?:^|[^a-z0-9])(18[89]\d|19\d{2}|20\d{2})(?=$|[^a-z0-9])/g
const SE_CHAIN_RE = /(?:^|[^a-z0-9])[st](\d{1,3})[\s-]*(e\d{1,3}(?:\s*e\d{1,3})*)(?:-e?(\d{1,3})(?=$|[^a-z0-9]))?(?=$|[^a-z0-9])/gi
const CROSS_RE = /(?:^|[^a-z0-9])(\d{1,2})x(\d{1,3})(?=$|[^a-z0-9])/gi
// Episodes without SxxEyy, alone or as a range: "Episódio 5", "EP05", else "Naruto - 05".
const NAMED_EPISODE_RE = /\b(?:e|ep|episodios?|episodes?)\s?(\d{1,3})(?:\s*(?:-|a|to)\s*(\d{1,3}))?(?=$|[^a-z0-9])/i
const DASHED_EPISODE_RE = /\s-\s*(\d{1,3})(?:\s*-\s*(\d{1,3}))?(?=$|[^a-z0-9])/i
const SEASON_RE = /\bs(\d{1,3})\b|\b(?:season|temporada)(?:\s*|-)(\d{1,3})\b/gi
// "2nd season", "2ª temporada", "2ª temp"; "2 temporada" unless a number follows.
const ORDINAL_SEASON_RE = /\b(\d{1,2})(?:\s*(?:[aªº°]|st|nd|rd|th)(?:\s+|-)(?:season|temporada|temp)\b|(?:\s+|-)(?:season|temporada)\b(?!\s*\d))/gi
// "S01-S10", "season 1-5", "temporadas 1 a 5"
const SEASON_RANGE_RE = /\b(?:s|seasons?\s*|temporadas?\s*)(\d{1,2})(?:-|\s+(?:to|a|e)\s+|\s+-\s+(?=s))(?:s|seasons?\s*|temporadas?\s*)?(\d{1,2})\b/gi
// "1ª a 5ª temporada"
const ORDINAL_RANGE_RE = /\b(\d{1,2})\s*[aªº°]?(?:-|\s+(?:to|a|e)\s+)(\d{1,2})\s*[aªº°]?\s+(?:seasons?|temporadas?)\b/gi
// "10 temporadas"
const SEASON_COUNT_RE = /\b(\d{1,2})\s+(?:seasons|temporadas)\b(?!\s*\d)/gi
const MAX_EPISODE_RANGE = 100

function isIgnorableKeywordToken(raw: string): boolean {
  const norm = stripAccents(raw).toLowerCase()
  if (!norm || /^\d+$/.test(norm)) return true
  return norm in NUMBER_WORDS || STOP_WORDS.has(norm) || MARKER_RE.test(norm)
}

// The second longest word, for when the server's literal search misses the
// first ("Leao" in "O Rei Leão"). Empty when there is none.
function pickSpareWord(phrase: string): string {
  const first = pickSearchWord(phrase)
  const rest = phrase.split(/[^\p{L}\p{N}]+/u).filter(word => word.toLowerCase() !== first)
  const spare = rest.length > 0 ? pickSearchWord(rest.join(' ')) : ''
  return spare.includes(' ') || isIgnorableKeywordToken(spare) ? '' : spare
}

export function pickSearchWord(phrase: string): string {
  const trimmed = phrase.trim()
  if (!trimmed) return ''
  const rawWords = trimmed.split(/[^\p{L}\p{N}]+/u).filter(Boolean)
  const longest = (words: string[]) => words.reduce((best, word) => (word.length > best.length ? word : best), '')
  // "The 100" has no other word: the server compares literally, so the whole
  // phrase would miss "The.100".
  return (longest(rawWords.filter(word => !isIgnorableKeywordToken(word)))
    || longest(rawWords.filter(word => !STOP_WORDS.has(stripAccents(word).toLowerCase())))
    || trimmed).toLowerCase()
}

function addKeywordWithAscii(out: string[], seen: Set<string>, word: string): void {
  const lower = word.trim().toLowerCase()
  if (!lower) return
  for (const candidate of [lower, stripAccents(lower)]) {
    if (candidate && !seen.has(candidate)) {
      seen.add(candidate)
      out.push(candidate)
    }
  }
}

function collectKeywords(phrases: readonly string[], pick: (phrase: string) => string): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  for (const phrase of phrases) addKeywordWithAscii(out, seen, pick(phrase))
  return out
}

export function buildLibraryKeywords(title: string, aliases: readonly string[] = []): string[] {
  return collectKeywords([title, ...aliases], pickSearchWord)
}

export function buildSpareKeywords(title: string, aliases: readonly string[] = []): string[] {
  const used = new Set(buildLibraryKeywords(title, aliases))
  return collectKeywords([title, ...aliases], pickSpareWord).filter(word => !used.has(word))
}

function normalizeSeparators(value: string, keepHyphen = false): string {
  return value.replace(keepHyphen ? /[._]+/g : /[._-]+/g, ' ')
}

function stripNonYearNumbers(name: string): string {
  return normalizeSeparators(name)
    .replace(DIMENSION_RE, ' ')
    .replace(DEC_UNIT_RE, ' ')
    .replace(INT_UNIT_RE, ' ')
}

function subtractIgnoredYears(years: number[], ignoredYears: readonly number[]): number[] {
  if (ignoredYears.length === 0) return years
  const remaining = new Map<number, number>()
  for (const y of ignoredYears) remaining.set(y, (remaining.get(y) ?? 0) + 1)
  const out: number[] = []
  for (const y of years) {
    const left = remaining.get(y) ?? 0
    if (left > 0) {
      remaining.set(y, left - 1)
    } else {
      out.push(y)
    }
  }
  return out
}

export function extractYears(name: string, ignoredYears: readonly number[] = []): number[] {
  const cleaned = stripNonYearNumbers(name).toLowerCase()
  const years: number[] = []
  YEAR_RE.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = YEAR_RE.exec(cleaned)) !== null) {
    years.push(Number(match[1]))
  }
  return subtractIgnoredYears(years, ignoredYears)
}

function matchesYear(name: string, targetYear: number, titleYears: readonly number[]): boolean {
  if (targetYear <= 0) return true
  const years = extractYears(name, titleYears)
  return years.length === 0 || years.includes(targetYear)
}

function expandEpisodeList(epGroup: string, rangeEnd?: string): number[] {
  const episodes = [...epGroup.matchAll(/e(\d{1,3})/gi)].map(m => Number(m[1]))
  if (episodes.length === 0 || !rangeEnd) return episodes
  const last = episodes.at(-1)!
  const end = Number(rangeEnd)
  if (end <= last || end - last > MAX_EPISODE_RANGE) return episodes
  for (let ep = last + 1; ep <= end; ep++) episodes.push(ep)
  return episodes
}

function extractSeasonEpisodes(name: string): Array<{ season: number; episode: number }> {
  // Preserve hyphens so S02E03-04 keeps its range boundary while underscores/dots become spaces.
  const prepared = normalizeSeparators(name, true)
  const found: Array<{ season: number; episode: number }> = []
  SE_CHAIN_RE.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = SE_CHAIN_RE.exec(prepared)) !== null) {
    const season = Number(match[1])
    for (const episode of expandEpisodeList(match[2], match[3])) {
      found.push({ season, episode })
    }
  }
  CROSS_RE.lastIndex = 0
  while ((match = CROSS_RE.exec(prepared)) !== null) {
    found.push({ season: Number(match[1]), episode: Number(match[2]) })
  }
  return found
}

// The seasons a name states, and the name without them. Each number is read
// once, the longest form first, so none is left to pass for an episode.
function takeSeasons(name: string): { seasons: Set<number>; rest: string } {
  const seasons = new Set<number>()
  const add = (first: number, last: number) => {
    for (let n = first; n <= last; n++) seasons.add(n)
    return ' '
  }
  const rest = normalizeSeparators(name, true)
    .replace(SEASON_RANGE_RE, (_, a, b) => add(Number(a), Number(b)))
    .replace(ORDINAL_RANGE_RE, (_, a, b) => add(Number(a), Number(b)))
    .replace(SEASON_COUNT_RE, (_, n) => add(1, Number(n)))
    .replace(ORDINAL_SEASON_RE, (_, n) => add(Number(n), Number(n)))
    .replace(SEASON_RE, (_, a, b) => add(Number(a ?? b), Number(a ?? b)))
  return { seasons, rest }
}

function extractSeasons(name: string): number[] {
  const { seasons } = takeSeasons(name)
  for (const pair of extractSeasonEpisodes(name)) seasons.add(pair.season)
  return [...seasons]
}

function loneEpisodes(name: string): { first: number; last: number; named: boolean } | null {
  const plain = stripAccents(stripTechMetadata(takeSeasons(name).rest))
  const named = NAMED_EPISODE_RE.exec(plain)
  const m = named ?? DASHED_EPISODE_RE.exec(plain)
  return m && { first: Number(m[1]), last: Number(m[2] ?? m[1]), named: named !== null }
}

function packFit(name: string, season: number): LibraryFit {
  const seasons = extractSeasons(name)
  return season <= 0 || seasons.length === 0 || seasons.includes(season) ? 'maybe' : 'no'
}

function seasonFit(name: string, season: number): LibraryFit {
  if (season <= 0) return 'yes'
  const seasons = extractSeasons(name)
  if (seasons.length === 0) return 'maybe'
  return seasons.includes(season) ? 'yes' : 'no'
}

function seasonEpisodeFit(name: string, season: number, episode: number): LibraryFit {
  if (episode <= 0) return seasonFit(name, season)
  const pairs = extractSeasonEpisodes(name)
  if (pairs.length > 0) {
    return pairs.some(p => p.episode === episode && (season <= 0 || p.season === season)) ? 'yes' : 'no'
  }
  const lone = loneEpisodes(name)
  if (lone && (episode < lone.first || episode > lone.last)) return 'no'
  // A name that states no episode may be the pack it is in, and a bare number
  // after a dash is only likely to be the episode.
  return lone?.named ? seasonFit(name, season) : packFit(name, season)
}

// Everything that is not the title: replaced by a blank, or by a mark that
// tells where the title ended.
function stripTechMetadata(name: string, by = ' '): string {
  // Audio channels never open a name: "9.1.1.2018" is the series 9-1-1.
  const opening = name.replace(/^\d(?:\.\d)+(?!\d)/, m => m.replaceAll('.', ' '))
  return [
    DIMENSION_RE, CH_LAYOUT_RE, DEC_UNIT_RE, INT_UNIT_RE, RESOLUTION_RE,
    CODEC_RE, AUDIO_CODEC_CH_RE, AUDIO_CH_RE, SE_TOKEN_RE,
  ].reduce((rest, re) => rest.replace(re, by), opening)
}

function matchTargetTokens(phrase: string): string[] {
  const tokens = normalizeTokens(phrase)
  const core = tokens.filter(t => !MARKER_RE.test(t))
  return core.length > 0 ? core : tokens
}

const PREFIX_RE = /^(?:\s*(?:\[[^\]]*\]|\([^)]*\)|www\.[\w-]+(?:\.[a-z]{2,4}){1,2}(?![a-z]))[\s._-]*)+/i
const TITLE_END_RE = /[|[(]|(?:^|[^a-z0-9])(?:18[89]\d|19\d{2}|20\d{2}|\d{1,2}\s?(?:[aªº°]|st|nd|rd|th)?\s(?:temporada|season|temp)|(?:temporada|season)s?\s?\d*|ep(?:is[oó]dio|isode)?\s?\d{1,3}|complet[ao]|dual|dub(?:lado|bed)?|leg(?:endado)?|nacional|multi|blu-?ray|b[dr]rip|web(?:-?dl|-?rip)?|hdtv|hdrip|dvd(?:rip)?|remux|remaster(?:ed|izado)?|extended|unrated|imax|uhd|hdr|mkv|mp4|avi|m4v|ts|webm)(?=$|[^a-z0-9])|\s-\s*\d{2,4}(?!\d)/i

const withoutPrefix = (name: string) => name.replace(PREFIX_RE, '')

// "2012" is also the year of every film of 2012: a title made only of numbers
// has to come first in the name, after a group tag or a word like "Filme".
function startsWithTokens(name: string, target: readonly string[]): boolean {
  const tokens = normalizeTokens(withoutPrefix(name))
  const start = tokens.findIndex(tok => !MARKER_RE.test(tok))
  return target.every((tok, i) => tokens[start + i] === tok)
}

// "Up" is also a word of "Up in the Air". Words that belong neither to the title
// nor to its aliases may be a translated title or another film: only a person can tell.
function onlyTitleWords(name: string, phrases: readonly string[]): boolean {
  const marked = normalizeSeparators(stripTechMetadata(withoutPrefix(name), '|'), true)
  const known = new Set(['1', 'us', 'uk', ...phrases.flatMap(normalizeTokens)])
  return normalizeTokens(marked.split(TITLE_END_RE)[0])
    .every(tok => known.has(tok) || STOP_WORDS.has(tok) || MARKER_RE.test(tok))
}

function phraseMatches(phrase: string, name: string): boolean {
  const target = matchTargetTokens(phrase)
  if (target.length === 0) return false
  const plain = stripTechMetadata(name)
  if (target.every(tok => /^\d+$/.test(tok))) return startsWithTokens(plain, target)
  const words = target.filter(tok => !STOP_WORDS.has(tok))
  const tokens = new Set(normalizeTokens(plain))
  return (words.length > 0 ? words : target).every(tok => tokens.has(tok))
}

// Files that come with a film but are not the film.
const EXTRA_FILE_RE = /\.(?:srt|ass|ssa|vtt|sub|idx|sup|nfo|txt|jpe?g|png|webp|gif|bmp|url)$/i
// A lone track, or the folder of a film named after its audio.
const AUDIO_ENDING_RE = /\.(?:e?ac3|dts|aac|flac|opus|mp3|m4a|ogg|wav|wma|alac|mka)$/i
const EXTRA_WORD_RE = /\b(?:trailers?|teasers?|samples?|amostra|featurettes?)\b/i
const BONUS_WORD_RE = /\b(?:extras?|bonus|behind the scenes|deleted scenes|making of|interviews?|gag reel|outtakes?)\b/i

// Whether the name has a word that marks an extra and is not in the title.
const marks = (re: RegExp, name: string, phrases: readonly string[]) =>
  re.test(normalizeText(name)) && !phrases.some(p => re.test(normalizeText(p)))

export function libraryFit(
  name: string,
  intent: Pick<ChatIntent, 'title' | 'year' | 'season' | 'episode'> & { readonly aliases?: readonly string[] },
): LibraryFit {
  const phrases = [intent.title, ...(intent.aliases ?? [])]
  const episode = seasonEpisodeFit(name, intent.season, intent.episode)
  if (episode === 'no' || EXTRA_FILE_RE.test(name) || marks(EXTRA_WORD_RE, name, phrases)) return 'no'
  const matched = phrases.some((p) => phraseMatches(p, name) && matchesYear(name, intent.year, extractYears(p)))
  if (!matched) return 'no'
  const uncertain = episode === 'maybe' || AUDIO_ENDING_RE.test(name)
    || marks(BONUS_WORD_RE, name, phrases) || !onlyTitleWords(name, phrases)
  return uncertain ? 'maybe' : 'yes'
}
