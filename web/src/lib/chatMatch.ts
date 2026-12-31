import type { ChatIntent } from '../api/chat'
import { MARKER_RE, NUMBER_WORDS, STOP_WORDS, normalizeText, normalizeTokens, stripAccents } from './chatText'
import {
  PREFIX_RE,
  DEC_UNIT_RE, DIMENSION_RE, INT_UNIT_RE, normalizeSeparators, seasonEpisodeFit, stripTechMetadata, type LibraryFit,
} from './chatEpisodes'

export type { LibraryFit } from './chatEpisodes'
export { normalizeText, normalizeTokens, stripAccents } from './chatText'

const YEAR_RE = /(?:^|[^a-z0-9])(18[89]\d|19\d{2}|20\d{2})(?=$|[^a-z0-9])/g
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

function matchTargetTokens(phrase: string): string[] {
  const tokens = normalizeTokens(phrase)
  const core = tokens.filter(t => !MARKER_RE.test(t))
  return core.length > 0 ? core : tokens
}

const TITLE_END_RE = /[|[(]|(?:^|[^a-z0-9])(?:18[89]\d|19\d{2}|20\d{2}|(?:\d{1,2}(?:\s?[aªº°])?(?:\s?,\s?|\s(?:a|e|to)\s|-))*\d{1,2}\s?(?:[aªº°]|st|nd|rd|th)?\s(?:temporada|season|temp)s?|(?:temporada|season)s?\s?\d*|ep(?:is[oó]dio|isode)?\s?\d{1,3}|complet[ao]|dual|dub(?:lado|bed)?|leg(?:endado)?|nacional|multi|blu-?ray|b[dr]rip|web(?:-?dl|-?rip)?|hdtv|hdrip|dvd(?:rip)?|remux|remaster(?:ed|izado)?|extended|unrated|imax|uhd|hdr|mkv|mp4|avi|m4v|ts|webm)(?=$|[^a-z0-9])|\s-\s*\d{2,4}(?!\d)/i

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
const ARTICLES = new Set(['the', 'a', 'an', 'o', 'os', 'as', 'um', 'uma', 'la', 'le', 'les', 'el', 'los', 'las', 'un', 'una'])

export function onlyTitleWords(name: string, phrases: readonly string[]): boolean {
  const marked = normalizeSeparators(stripTechMetadata(withoutPrefix(name), '|'), true)
  const known = new Set(['1', 'us', 'uk', ...phrases.flatMap(normalizeTokens)])
  const words = normalizeTokens(marked.split(TITLE_END_RE)[0])
  // "In the Dark" is not "Dark": only an article may come before the title.
  if (words.length > 0 && STOP_WORDS.has(words[0]) && !ARTICLES.has(words[0]) && !known.has(words[0])) return false
  return words.every(tok => known.has(tok) || STOP_WORDS.has(tok) || MARKER_RE.test(tok))
}

export function phraseMatches(phrase: string, name: string): boolean {
  const target = matchTargetTokens(phrase)
  if (target.length === 0) return false
  const plain = stripTechMetadata(name)
  if (target.every(tok => /^\d+$/.test(tok))) return startsWithTokens(plain, target)
  const words = target.filter(tok => !STOP_WORDS.has(tok))
  const tokens = new Set(normalizeTokens(plain))
  return (words.length > 0 ? words : target).every(tok => tokens.has(tok))
}

// "Blade.Runner.2049.2017": a year still to come, or one of two, may be part of
// another film's title. "1994-2004" next to a season are the years of a series.
const SERIES_WORD_RE = /\b(?:s\d|season|temporada|complet)/i
function hasOddYear(name: string, phrases: readonly string[]): boolean {
  const plain = SERIES_WORD_RE.test(name) ? name.replace(/\d{4} ?[-–] ?\d{4}/g, ' ') : name
  return phrases.every((p) => {
    const extra = extractYears(plain, extractYears(p))
    return new Set(extra).size > 1 || extra.some(year => year > new Date().getFullYear() + 1)
  })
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

export type ExtraKind = 'none' | 'extra' | 'bonus' | 'audio'

export function classifyExtra(name: string, phrases: readonly string[]): ExtraKind {
  if (EXTRA_FILE_RE.test(name) || marks(EXTRA_WORD_RE, name, phrases)) return 'extra'
  if (AUDIO_ENDING_RE.test(name)) return 'audio'
  if (marks(BONUS_WORD_RE, name, phrases)) return 'bonus'
  return 'none'
}

// Slice the title portion before year/metadata boundaries while allowing 4-digit
// numbers that are part of the requested title itself (e.g. "Blade Runner 2049").
export function extractTitlePart(name: string, allowedYears: readonly string[] = []): string {
  let rest = normalizeSeparators(stripTechMetadata(withoutPrefix(name), '|'), true)
  const kept = new Set(allowedYears)
  const parts: string[] = []
  while (rest) {
    const match = TITLE_END_RE.exec(rest)
    if (!match) {
      parts.push(rest)
      break
    }
    const token = match[0].replace(/[^a-z0-9]/gi, '')
    const end = match.index + match[0].length
    if (kept.has(token)) {
      parts.push(rest.slice(0, end))
      rest = rest.slice(end)
      kept.delete(token)
      continue
    }
    parts.push(rest.slice(0, match.index))
    break
  }
  return parts.join(' ')
}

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
    || marks(BONUS_WORD_RE, name, phrases) || !onlyTitleWords(name, phrases) || hasOddYear(name, phrases)
  return uncertain ? 'maybe' : 'yes'
}
