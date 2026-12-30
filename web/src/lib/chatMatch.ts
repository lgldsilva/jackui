import type { ChatIntent } from '../api/chat'

const NUMBER_WORDS: Readonly<Record<string, string>> = {
  i: '1', ii: '2', iii: '3', iv: '4', v: '5',
  vi: '6', vii: '7', viii: '8', ix: '9', x: '10',
  xi: '11', xii: '12', xiii: '13', xiv: '14', xv: '15',
  xvi: '16', xvii: '17', xviii: '18', xix: '19', xx: '20',
  um: '1', uma: '1', dois: '2', duas: '2', tres: '3', quatro: '4', cinco: '5',
  seis: '6', sete: '7', oito: '8', nove: '9', dez: '10',
  onze: '11', doze: '12', treze: '13', quatorze: '14', catorze: '14', quinze: '15',
  dezesseis: '16', dezessete: '17', dezoito: '18', dezenove: '19', vinte: '20',
  one: '1', two: '2', three: '3', four: '4', five: '5',
  six: '6', seven: '7', eight: '8', nine: '9', ten: '10',
  eleven: '11', twelve: '12', thirteen: '13', fourteen: '14', fifteen: '15',
  sixteen: '16', seventeen: '17', eighteen: '18', nineteen: '19', twenty: '20',
}

const STOP_WORDS: ReadonlySet<string> = new Set([
  'a', 'o', 'as', 'os', 'e', 'de', 'da', 'do', 'das', 'dos', 'em', 'no', 'na', 'nos', 'nas',
  'the', 'an', 'of', 'and', 'in', 'to', 'for', 'on', 'at', 'by', 'with',
  'la', 'le', 'les', 'el', 'los', 'las', 'un', 'una',
])

// Regex keeps both EN/PT release markers in one matcher and avoids literal UI-word false positives in check-i18n.
const MARKER_RE = /^(?:part[e]?|pt|temporada|season|temp|episodio|episode|ep|capitulo|chapter|volume|vol|filme|movie|serie|series|complete|completa|collection|trilogy)$/

const DIMENSION_RE = /(?:^|[^a-z0-9])\d{3,4}[x×]\d{3,4}p?(?=$|[^a-z0-9])/gi
// Separate integer units from decimal sizes so "2021.10bit" or "2021.5GB" never swallows the release year.
const INT_UNIT_RE = /(?:^|[^a-z0-9])\d+[._\s-]*(?:kbps|mbps|kbit|mbit|khz|hz|bit|fps|gib|mib|kib|tib|gb|mb|kb|tb|ch)(?=$|[^a-z0-9])/gi
const DEC_UNIT_RE = /(?:^|[^a-z0-9])\d{1,3}[.,]\d{1,3}[._\s-]*(?:fps|gib|mib|kib|tib|gb|mb|kb|tb)(?=$|[^a-z0-9])/gi
const RESOLUTION_RE = /(?:^|[^a-z0-9])(?:\d{3,4}[pi]|4k|8k|hdr10\+?)(?=$|[^a-z0-9])/gi
const CODEC_RE = /(?:^|[^a-z0-9])(?:[hx][._\s-]?26[45]|mpeg[._\s-]?[24]|e[._\s-]?ac[._\s-]?3|dts[._\s-]?(?:x|hd(?:[._\s-]?ma)?)|av1|vp9|hevc|avc|xvid|divx)(?=$|[^a-z0-9])/gi
const AUDIO_CODEC_CH_RE = /(?:^|[^a-z0-9])(?:aac|ac3|eac3|ddp?|dd\+|dts|truehd|atmos|flac|opus|lpcm|pcm)[._\s-]*[1-9](?:[._\s-][0-9])?(?:[._\s-][0-9])?(?:ch)?(?=$|[^a-z0-9])/gi
// Runs before the integer units, which would eat the "0ch" and leave a title number.
const CH_LAYOUT_RE = /(?:^|[^a-z0-9])(?:[579][._\s]1[._\s][246]|[1-9][._\s]\d)ch(?=$|[^a-z0-9])/gi
const AUDIO_CH_RE = /(?:^|[^a-z0-9])[1-9]\.[0-9](?:\.[0-9])?(?:ch)?(?=$|[^a-z0-9])/gi
const SE_TOKEN_RE = /(?:^|[^a-z0-9])(?:s\d{1,3}(?:[._\s-]*e\d{1,3})+(?:-\s*e?\d{1,3})?|s\d{1,3}|\d{1,2}x\d{1,3})(?=$|[^a-z0-9])/gi

const YEAR_RE = /(?:^|[^a-z0-9])(18[89]\d|19\d{2}|20\d{2})(?=$|[^a-z0-9])/g
const SE_CHAIN_RE = /(?:^|[^a-z0-9])s(\d{1,3})((?:\s*e\d{1,3})+)(?:-e?(\d{1,3})(?=$|[^a-z0-9]))?(?=$|[^a-z0-9])/gi
const CROSS_RE = /(?:^|[^a-z0-9])(\d{1,2})x(\d{1,3})(?=$|[^a-z0-9])/gi
const SEASON_RE = /\bs(\d{1,3})\b|\b(?:season|temporada)\s*(\d{1,3})\b/gi
// "2nd season", "2ª temporada"
const ORDINAL_SEASON_RE = /\b(\d{1,2})\s*(?:[aªº°]|st|nd|rd|th)?\s+(?:season|temporada)\b/gi
// "S01-S10", "season 1-5", "temporadas 1 a 5"
const SEASON_RANGE_RE = /\b(?:s|seasons?\s*|temporadas?\s*)(\d{1,2})\s*(?:-|to|a)\s*(?:s|seasons?\s*|temporadas?\s*)?(\d{1,2})\b/gi
const MAX_EPISODE_RANGE = 100

export function stripAccents(value: string): string {
  return value.normalize('NFD').replace(/[\u0300-\u036f]/g, '')
}

function normalizeNumberToken(token: string): string {
  if (/^\d+$/.test(token)) {
    const n = Number(token)
    if (n >= 1 && n <= 20) return String(n)
    return token
  }
  return NUMBER_WORDS[token] ?? token
}

export function normalizeText(value: string): string {
  return stripAccents(value)
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, ' ')
    .trim()
}

export function normalizeTokens(value: string): string[] {
  const clean = normalizeText(value)
  if (!clean) return []
  return clean.split(/\s+/).map(normalizeNumberToken)
}

function isIgnorableKeywordToken(raw: string): boolean {
  const norm = stripAccents(raw).toLowerCase()
  if (!norm || /^\d+$/.test(norm)) return true
  return norm in NUMBER_WORDS || STOP_WORDS.has(norm) || MARKER_RE.test(norm)
}

export function pickSearchWord(phrase: string): string {
  const trimmed = phrase.trim()
  if (!trimmed) return ''
  const rawWords = trimmed.split(/[^\p{L}\p{N}]+/u).filter(Boolean)
  let best = ''
  for (const word of rawWords) {
    if (isIgnorableKeywordToken(word)) continue
    if (word.length > best.length) best = word
  }
  return (best || trimmed).toLowerCase()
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

export function buildLibraryKeywords(title: string, aliases: readonly string[] = []): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  for (const phrase of [title, ...aliases]) {
    addKeywordWithAscii(out, seen, pickSearchWord(phrase))
  }
  return out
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

function extractSeasons(name: string): number[] {
  const seasons = new Set<number>()
  for (const pair of extractSeasonEpisodes(name)) seasons.add(pair.season)
  const spaced = normalizeSeparators(name)
  SEASON_RE.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = SEASON_RE.exec(spaced)) !== null) {
    seasons.add(Number(match[1] ?? match[2]))
  }
  for (const m of spaced.matchAll(ORDINAL_SEASON_RE)) seasons.add(Number(m[1]))
  for (const m of normalizeSeparators(name, true).matchAll(SEASON_RANGE_RE)) {
    for (let n = Number(m[1]); n <= Number(m[2]); n++) seasons.add(n)
  }
  return [...seasons]
}

function matchesSeasonEpisode(name: string, season: number, episode: number): boolean {
  if (season <= 0) return true
  if (episode > 0) {
    return extractSeasonEpisodes(name).some(p => p.season === season && p.episode === episode)
  }
  return extractSeasons(name).includes(season)
}

function stripTechMetadata(name: string): string {
  return name
    .replace(DIMENSION_RE, ' ')
    .replace(CH_LAYOUT_RE, ' ')
    .replace(DEC_UNIT_RE, ' ')
    .replace(INT_UNIT_RE, ' ')
    .replace(RESOLUTION_RE, ' ')
    .replace(CODEC_RE, ' ')
    .replace(AUDIO_CODEC_CH_RE, ' ')
    .replace(AUDIO_CH_RE, ' ')
    .replace(SE_TOKEN_RE, ' ')
}

function matchTargetTokens(phrase: string): string[] {
  const tokens = normalizeTokens(phrase)
  const core = tokens.filter(t => !MARKER_RE.test(t))
  return core.length > 0 ? core : tokens
}

// "2012" is also the year of every film of 2012: a title made only of numbers
// has to come first in the name, after a group tag or a word like "Filme".
function startsWithTokens(name: string, target: readonly string[]): boolean {
  const tokens = normalizeTokens(name.replace(/^(?:\s*(?:\[[^\]]*\]|\([^)]*\))[\s._-]*)+/, ''))
  const start = tokens.findIndex(tok => !MARKER_RE.test(tok))
  return target.every((tok, i) => tokens[start + i] === tok)
}

function phraseMatchesCandidate(phrase: string, name: string, tokens: ReadonlySet<string>): boolean {
  const target = matchTargetTokens(phrase)
  if (target.length === 0) return false
  if (target.every(tok => /^\d+$/.test(tok))) return startsWithTokens(name, target)
  return target.every(tok => tokens.has(tok))
}

export function matchesLibraryFile(
  name: string,
  intent: Pick<ChatIntent, 'title' | 'year' | 'season' | 'episode'> & { readonly aliases?: readonly string[] },
): boolean {
  if (!matchesSeasonEpisode(name, intent.season, intent.episode)) return false
  const plain = stripTechMetadata(name)
  const candidateTokens = new Set(normalizeTokens(plain))
  const phrases = [intent.title, ...(intent.aliases ?? [])]
  return phrases.some((p) => (
    phraseMatchesCandidate(p, plain, candidateTokens)
    && matchesYear(name, intent.year, extractYears(p))
  ))
}
