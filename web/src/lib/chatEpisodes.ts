import { stripAccents } from './chatText'

export type LibraryFit = 'yes' | 'maybe' | 'no'

export const DIMENSION_RE = /(?:^|[^a-z0-9])\d{3,4}[x×]\d{3,4}p?(?=$|[^a-z0-9])/gi
// Separate integer units from decimal sizes so "2021.10bit" or "2021.5GB" never swallows the release year.
export const INT_UNIT_RE = /(?:^|[^a-z0-9])\d+[._\s-]*(?:kbps|mbps|kbit|mbit|khz|hz|bits?|fps|gib|mib|kib|tib|gb|mb|kb|tb|ch)(?=$|[^a-z0-9])/gi
export const DEC_UNIT_RE = /(?:^|[^a-z0-9])\d{1,3}[.,]\d{1,3}[._\s-]*(?:fps|gib|mib|kib|tib|gb|mb|kb|tb)(?=$|[^a-z0-9])/gi
const RESOLUTION_RE = /(?:^|[^a-z0-9])(?:\d{3,4}[pi]|4k|8k|hdr10\+?)(?=$|[^a-z0-9])/gi
// "100%", "18+"
const SIGNED_NUMBER_RE = /(?:^|[^a-z0-9-])\d{1,3}(?:%|\+(?=$|[^a-z0-9]))/gi
// "05v2": the fifth, released again.
const REVISION_RE = /(\d)v\d(?![a-z0-9])/gi
const DISC_FORMAT_RE = /(?:^|[^a-z0-9])dvd-?[59](?=$|[^a-z0-9])/gi
const CODEC_RE = /(?:^|[^a-z0-9])(?:[hx][._\s-]?26[45]|mpeg[._\s-]?[24]|(?:e[._\s-]?)?ac[._\s-]?3|dts[._\s-]?(?:x|hd(?:[._\s-]?ma)?)|av1|vp9|hevc|avc|xvid|divx)(?=$|[^a-z0-9])/gi
const AUDIO_CODEC_CH_RE = /(?:^|[^a-z0-9])(?:aac|ac3|eac3|ddp?|dd\+|dts|truehd|atmos|flac|opus|lpcm|pcm)[._\s-]*[1-9](?:[._\s-]\d)?(?:[._\s-]\d)?(?:ch)?(?=$|[^a-z0-9])/gi
// Runs before the integer units, which would eat the "0ch" and leave a title number.
const CH_LAYOUT_RE = /(?:^|[^a-z0-9])(?:[579][._\s]1[._\s][246]|[1-9][._\s]\d)[._\s-]*ch(?=$|[^a-z0-9])/gi
const AUDIO_CH_RE = /(?:^|[^a-z0-9])[1-9]\.\d(?:\.\d)?(?:ch)?(?=$|[^a-z0-9])/gi
// The usual layouts written alone ("5.1", "2.0"), told apart from "Temporada.2.5.1".
const BARE_LAYOUT_RE = /(?:^|[^a-z0-9])[1-9]\.[01](?:\.[246])?(?=$|[^a-z0-9])/gi
// "6 episódios", "2 OVAs": how many, not which. A number after the word, as in
// "Temporada 2 Episódios 3 e 4", means the one before it is no count.
const COUNTED = 'epis[oó]dios|episodes|eps|especiais|specials|ovas|filmes|movies|discos|discs|cds|dvds|arquivos|files|[aá]udios|idiomas|legendas|canais|channels'
const COUNT_RE = new RegExp(String.raw`(?:^|[^a-z0-9])\d{1,3}[._\s]*(?:${COUNTED})(?=$|[^a-z0-9])(?![._\s-]*\d)`, 'gi')
// "10 de 10 episódios", "10/10": all of them. "05/12" is still the fifth, and
// "Episódio 10 de 10" the tenth.
const FULL_COUNT_RE = /(?:^|[^a-z0-9])((?:epis[oó]dio|episode|ep?)[._\s]*)?(\d{1,3})[._\s]?(?:de|of|\/)[._\s]?\2([._\s](?:epis[oó]dios|episodes|eps))?(?=$|[^a-z0-9])/gi
const COMPLETE_RE = /(?:^|[^a-z0-9])complet(?:[ao]s?|e)(?![a-z0-9])/i
// "Temporadas", "S01-S03": the name is of several, whatever its numbers seem to be.
const SEVERAL_SEASONS_RE = /(?:^|[^a-z0-9])(?:seasons|temporadas|s\d{1,2}[._\s]{0,2}-[._\s]{0,2}s\d{1,2}|(?:s|(?:season|temporada)[._\s]?)\d{1,2}-\d{1,2})(?![a-z0-9])/i
const VIDEO_FILE_RE = /\.(?:mkv|mp4|avi|m4v|ts|webm|mov|wmv)$/i
// Words that follow "10 de 10" in the name of a pack; any other may be the name
// of the tenth episode.
const PACK_WORDS = String.raw`complet(?:[ao]s?|e)|season|temporada|dual|dub(?:bed|lado|lada)?|leg(?:endado|endada|endas)?|nacional|multi|blu-?ray|b[dr]rip|web(?:-?dl|-?rip)?|hdtv|hdrip|dvd(?:rip)?|remux|remaster(?:ed|izado)?|extended|unrated|imax|full[._ ]hd|fhd|uhd|hdr|sdr|hd|[xh]\.?26[45]|hevc|avc|av1|aac|ac3|ddp?|dts|truehd|atmos|pt-?br|pt|br|en|portugu[eê]s|ingl[eê]s|english|[aá]udio|amzn|nf|netflix|atvp|dsnp|hmax|max|pack`
const EPISODE_NAME_RE = new RegExp(`^[^a-z0-9à-ÿ]{0,6}(?!(?:${PACK_WORDS})(?![a-zà-ÿ]))[a-zà-ÿ]`, 'i')
// "1 a 10 episódios": which ones, so they are rewritten the way ranges are read.
const COUNTED_RANGE_RE = /(^|[^a-z0-9])(\d{1,3})(?:[._\s]?-[._\s]?|[._\s](?:ao?|to|at[eé])[._\s])(\d{1,3})[._\s]*(?:epis[oó]dios|episodes|eps)(?=$|[^a-z0-9])/gi
// What comes before a number that is still a season: "Temporada |2", "S01-|10",
// "temporadas 1,|2". In "S02 - |1 - 10 episódios" the number is an episode.
const SEASON_BEFORE_RE = /(?:^|[^a-z0-9])(?:(?:season|temporada)s?[._\s]*(?:\d{1,2}[,-])*|s(?:\d{1,2}(?:-|[._\s]{0,3}[&+][._\s]{0,3}|[._\s](?:e|and|ao?|to|at[eé])[._\s]))*)$/i

// Several seasons, however they are listed: "1 a 3", "1ª - 3ª", "1, 2 & 3".
const SEASON_NUMBER = String.raw`\d{1,2}(?:[._\s]?(?:[aªº°]|st|nd|rd|th)(?![a-z0-9]))?`
const SEASON_JOIN = String.raw`(?:[._\s]{0,3}[-,&+][._\s]{0,3}|[._\s]{1,3}(?:e|and|ao?|à|to|at[eé])[._\s]{1,3})`
const RANGE_JOIN_RE = /(?:-)|(?:(?:ao?|à|to|at[eé])[._\s]+$)/i
const SEASON_NUMBERS = `(${SEASON_NUMBER}(?:${SEASON_JOIN}${SEASON_NUMBER}){1,30})`
const SEASONS_AFTER_WORD_RE = new RegExp(String.raw`(^|[^a-z0-9])((?:season|temporada)s?)[._\s]{0,3}${SEASON_NUMBERS}(?![a-z0-9ªº°]|[._\s]{0,3}(?:${COUNTED}))`, 'gi')
const SEASONS_BEFORE_WORD_RE = new RegExp(String.raw`(^|[^a-z0-9])${SEASON_NUMBERS}[._\s]{1,3}((?:season|temporada)s?|temps?)(?![a-z0-9])`, 'gi')
const SE_TOKEN_RE = /(?:^|[^a-z0-9])(?:[st]\d{1,3}(?:[._\s-]*e\d{1,3})+(?:-\s*e?\d{1,3})?|s\d{1,3}|\d{1,2}x\d{1,3})(?=$|[^a-z0-9])/gi

// The expressions below read what plainNumbers() returns: single spaces, and a
// comma alone between the items of a list. Keep them free of optional spaces
// side by side: names come from strangers, and those freeze the page.
const SE_CHAIN_RE = /(?:^|[^a-z0-9])[st](\d{1,3})[ -]*(e\d{1,3}(?:[ ,]?e\d{1,3})*)(?:(?:-e?|- e| - ?e| (?:ao?|to|at[eé]) e)(\d{1,3})(?![a-z0-9]))?(?![a-z0-9])/gi
const CROSS_RE = /(?:^|[^a-z0-9])(\d{1,2})x(\d{1,3})(?:-(\d{1,3}))?(?=$|[^a-z0-9])/gi
// Episodes without SxxEyy, alone or as a range: "Episódio 5", "EP05", else "Naruto - 05".
const NAMED_EPISODE_RE = /\b(?:e|(?:eps?|episod(?:io|e)s?) ?)(\d{1,3})((?:,(?:e|(?:eps?|episod(?:io|e)s?) ?)?\d{1,3})*)(?: ?(?:-|ao?|to|ate) ?(?:e|(?:eps?|episod(?:io|e)s?) ?)?(\d{1,3}))?(?![a-z0-9])/i
const DASHED_EPISODE_RE = new RegExp(String.raw` - ?(\d{1,3})(?:(?: ?- ?| (?:ao?|to|ate) )(\d{1,3}))?(?![a-z0-9ªº°]| ?(?:${COUNTED})(?![a-z0-9]))`, 'i')
const SEASON_RE = /\bs(\d{1,3})\b|\b(?:season|temporada)[ -]?(\d{1,3})\b/gi
// "2nd season", "2ª temporada", "2ª temp"; "2 temporada" unless a number follows.
const ORDINAL_SEASON_RE = /\b(\d{1,2})(?: ?(?:[aªº°]|st|nd|rd|th)[ -](?:season|temporada|temp)\b|[ -](?:season|temporada)\b(?! ?\d))/gi
// "S01-S10", "season 1-5", "temporadas 1 a 5"
const SEASON_RANGE_RE = /\b(?:s|(?:season|temporada)s? ?)(\d{1,2})(?:-| (?:to|ao?|at[eé]) | - (?=s))(?:s|(?:season|temporada)s? ?)?(\d{1,2})\b/gi
// "1ª, 2ª e 5ª temporadas"
const ORDINAL_LIST_RE = /\b\d{1,2}(?: ?[aªº°])?(?:,\d{1,2}(?: ?[aªº°])?)+ (?:season|temporada)s?\b/gi
// "temporadas 1 e 3", "S01 e 03"
const SEASON_LIST_RE = /\b(?:s|(?:season|temporada)s? )\d{1,2}(?:,s?\d{1,2})+\b/gi
// "S02 E 03", "Temporada 2 E 03": an episode, unlike the "e" of a list.
const SPACED_EPISODE_RE = /\b([Ss]\d{1,3}|(?:Season|Temporada|SEASON|TEMPORADA) [1-9]\d?) E (?=0\d|\d{3})|\b([Ss]\d{1,3}) E (?=\d)/g
// "1ª a 5ª temporada"
const ORDINAL_RANGE_RE = /\b(\d{1,2})(?: ?[aªº°])?(?:-| (?:to|a) )(\d{1,2})(?: ?[aªº°])? (?:season|temporada)s?\b/gi
// "10 temporadas"
const SEASON_COUNT_RE = /\b(\d{1,2}) (?:seasons|temporadas)\b(?! ?\d)/gi
const MAX_EPISODE_RANGE = 100

export function normalizeSeparators(value: string, keepHyphen = false): string {
  return value.replace(keepHyphen ? /[._]+/g : /[._-]+/g, ' ')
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

// Group tags and sites before the title.
export const PREFIX_RE = /^[\s._-]*(?:(?:\[[^\]]*\]|\([^)]*\)|www\.[\w-]+(?:\.[a-z]{2,4}){1,2}(?![a-z]))[\s._-]*)+/i

// Audio channels never open a name: "9.1.1.2018" is the series 9-1-1.
function spaceOpening(name: string): string {
  const start = PREFIX_RE.exec(name)?.[0].length ?? 0
  return name.slice(0, start) + name.slice(start).replace(/^\s*\d(?:\.\d)+(?!\d)/, m => m.replaceAll('.', ' '))
}

// Before the seasons are read: the count of "Temporadas 1 - 3 - 26 de 26" would
// pass for one more, but the one of "Temporadas 1 - 3 de 3" ends the list.
// The one of "Episódios 01 a 08 de 08" ends a range.
const OPEN_RANGE_RE = /(?:(?:^|[^a-z0-9])(?:(?:eps?|epis[oó]dios?|episodes?)[._\s]*\d{1,3})|(?:^|[^a-z0-9-])0\d{1,2}|(?:^|[^a-z])e\d{1,3})[._\s]{0,2}(?:-|ao?|to|at[eé])[._\s]{0,2}$/i
const SEASON_OPEN_RE = /(?:(?:season|temporada)s?[._\s]*|s\d{1,2}-)\d{1,2}[^a-z0-9]*$/i

function stripFullCounts(name: string): string {
  const isPack = COMPLETE_RE.test(name) || SEVERAL_SEASONS_RE.test(name) || !VIDEO_FILE_RE.test(name)
  return name.replace(FULL_COUNT_RE, (all: string, word: string | undefined, last: string, counted: string | undefined, at: number, text: string) => {
    const before = text.slice(Math.max(0, at - 40), at + 1)
    if (!word && OPEN_RANGE_RE.test(before) && !SEASON_OPEN_RE.test(before)) return `${all[0]}${last} `
    const endsList = /(?:seasons|temporadas)[._\s]{1,3}\d{1,2}(?:[._\s]{0,3}-|[._\s](?:ao?|to|at[eé]))?[._\s]{0,3}$/i.test(before)
    return word || endsList || !(counted || isPack) ? all : ' '
  })
}

// Sizes, codecs and audio channels, whose numbers are not seasons or episodes.
// Runs while the dots are there: "5.1" would become two numbers.
function stripMeasures(name: string): string {
  const plain = [
    DIMENSION_RE, CH_LAYOUT_RE, BARE_LAYOUT_RE, DEC_UNIT_RE, INT_UNIT_RE, RESOLUTION_RE,
    CODEC_RE, AUDIO_CODEC_CH_RE, DISC_FORMAT_RE, SIGNED_NUMBER_RE,
  ].reduce((rest, re) => rest.replace(re, ' '), spaceOpening(name).replace(REVISION_RE, '$1'))
  return spellSeasons(stripFullCounts(plain))
    // "Temporada 2 - 24 Episódios" is a season and how many it has.
    .replace(COUNTED_RANGE_RE, (all: string, before: string, first: string, last: string, at: number, text: string) => {
      // In "E01-08 - 10 episódios" the first number ends another range.
      const isTaken = before === '-' && /\d$/.test(text.slice(0, at))
      const ofSeason = SEASON_BEFORE_RE.test(text.slice(Math.max(0, at - 60), at) + before)
      return isTaken || ofSeason || Number(first) >= Number(last) ? all : `${before}eps ${first}-${last} `
    })
    // Twice: in "24 Episódios - 4 DVDs" the second count hides the first.
    .replace(COUNT_RE, ' ').replace(COUNT_RE, ' ')
}

// "1 a 3" to "1-3" and "1, 2 e 3" to "1,2,3"; null when they are not seasons,
// as the episode of "Temporada 2 - 03" and of "Temporada 2 E 03".
function listSeasons(text: string, many: boolean): string | null {
  const items = [...text.matchAll(/(\d{1,2})[._\s]?([ªº°]|(?:a|st|nd|rd|th)(?![a-z0-9]))?/gi)]
  const numbers = items.map(m => Number(m[1]))
  const joins = items.slice(1).map((m, i) => text.slice(items[i].index + items[i][1].length, m.index))
  if (numbers.some((n, i) => i > 0 && n <= numbers[i - 1])) return null
  if (!many && joins.some((join, i) => /^[._\s]+E[._\s]+$/i.test(join) && items[i + 1][1].startsWith('0') && !items[i][1].startsWith('0'))) return null
  if (joins.some(join => /[._\s]-|-[._\s]/.test(join)) && (items.length > 2 || !(many || items.every(m => m[2])))) return null
  const ranges = joins.map(join => RANGE_JOIN_RE.test(join))
  if (ranges.length === 1 && ranges[0]) return `${numbers[0]}-${numbers[1]}`
  return numbers.flatMap((n, i) => (ranges[i - 1]
    ? Array.from({ length: n - numbers[i - 1] }, (_, k) => String(numbers[i - 1] + k + 1))
    : [`${n}${items[i][2] ? 'ª' : ''}`])).join(',')
}

// The longest list a text opens with, and what is left: in "1 - 3 - 01 a 26" the
// numbers after the first two are not seasons.
function listFrom(text: string, many: boolean): [string | null, string] {
  const ends = [...text.matchAll(new RegExp(SEASON_NUMBER, 'gi'))].map(m => m.index + m[0].length)
  for (const end of ends.slice(1).reverse()) {
    const list = listSeasons(text.slice(0, end), many)
    if (list) return [list, text.slice(end)]
  }
  return [null, text]
}

// Seasons first and in a single form, before any number is read as an episode.
function spellSeasons(name: string): string {
  return name
    .replace(SEASONS_AFTER_WORD_RE, (all: string, before: string, word: string, text: string) => {
      const [list, rest] = listFrom(text, /s$/i.test(word))
      return list ? `${before}${word} ${list.replaceAll('ª', '')} ${rest}` : all
    })
    .replace(SEASONS_BEFORE_WORD_RE, (all: string, before: string, text: string, word: string) => {
      const list = listSeasons(text, false)
      return list ? `${before}${list} ${word}` : all
    })
}

const oneSpace = (text: string) => text.replace(/\s+/g, ' ')

// "03º Episódio" and "1º ao 5º Episódio": the number before its word.
const ORDINAL_EPISODE_RE = /(^|[^a-z0-9])(?:(\d{1,3})[._\s]?[ªº°](?:-|[._\s]{1,2}(?:ao?|e|at[eé])[._\s]{1,2}))?(\d{1,3})[._\s]?[ªº°][._\s]?epis[oó]dios?(?![a-z0-9]|[._\s]?\d{1,3}(?!\.\d|[a-z0-9]))/gi

function spellOrdinalEpisodes(name: string): string {
  return name.replace(ORDINAL_EPISODE_RE, (_, before: string, first: string | undefined, last: string) => (
    first ? `${before}Eps ${first}-${last}` : `${before}Ep ${last}`
  ))
}

function plainNumbers(name: string): string {
  return oneSpace(normalizeSeparators(stripMeasures(spellOrdinalEpisodes(name.replace(/[–—]/g, '-'))), true))
    .replace(SPACED_EPISODE_RE, (_, a, b) => `${a ?? b} E`)
    .replace(/ ?[,&+] ?/g, ',')
    // "S04 - 1ª Parte": the part is no episode.
    .replace(/(\d{1,2}) ?(?:[aªº°]|st|nd|rd|th) (parte?|volume|metade|half)(?![a-z0-9])/gi, '$2 $1')
    .replace(/ (?:e|and) (?=[se]?\d|ep)/gi, ',')
}

const LAST_EPISODE_RE = /(?:^|[^a-z0-9])(?:(?:epis[oó]dio|episode|ep)[._\s-]+final|(?:[uú]ltimo|final|last)[._\s-]+(?:epis[oó]dio|episode|ep)|(?:season|series)[._\s-]+finale|final[._\s-]+d[ae][._\s-]+(?:temporada|s[eé]rie))(?![a-z0-9])/i
const SEASON_MARK_RE = /(?:^|[^a-z0-9])(?:s\d{1,2}|(?:season|temporada)[._\s-]*\d{1,2}|\d{1,2}[._\s]?(?:[aªº°]|st|nd|rd|th)?[._\s-]?(?:temporada|temp|season))(?![a-z0-9])/i

// "S02 - Cold Harbor": words nobody knows after the season may name an episode.
export function saysMoreThanSeason(name: string): boolean {
  const plain = name.replace(/[–—]/g, '-')
  const mark = SEASON_MARK_RE.exec(plain)
  return mark !== null && EPISODE_NAME_RE.test(plain.slice(mark.index + mark[0].length))
}

// "10 de 10 - Cold Harbor" is the last episode and "10 de 10 - Netflix" all of
// them: whether what a name says leaves that in doubt.
export function mayBeLastEpisode(name: string): boolean {
  const final = LAST_EPISODE_RE.exec(name)
  // "Completa com Episódio Final" is a pack, "Episódio Final Completo" is not.
  if (final) return !COMPLETE_RE.test(name.slice(0, final.index))
  if (COMPLETE_RE.test(name)) return false
  const plain = name.replace(/[–—]/g, '-')
  const isNamed = saysMoreThanSeason(name)
  return [...plain.matchAll(FULL_COUNT_RE)].some(m => (
    !m[1] && !m[3] && (isNamed || EPISODE_NAME_RE.test(plain.slice(m.index + m[0].length)))
  ))
}

export function extractSeasonEpisodes(name: string): Array<{ season: number; episode: number }> {
  // Preserve hyphens so S02E03-04 keeps its range boundary while underscores/dots become spaces.
  const prepared = plainNumbers(name)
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
    const season = Number(match[1])
    const episode = Number(match[2])
    found.push({ season, episode })
    // "2x03-04" is a double: the next number, written like the first. "2x04-5.1" is not.
    const alike = match[2].length > 1 && match[3]?.length === match[2].length
    if (alike && Number(match[3]) === episode + 1) found.push({ season, episode: episode + 1 })
  }
  return found
}

function numbersIn(list: string): number[] {
  return (list.match(/\d+/g) ?? []).map(Number)
}

export type Seasons = { all: Set<number>; sure: Set<number>; rest: string }

// The seasons a name states, and the name without them. Each number is read
// once, the longest form first, so none is left to pass for an episode. `sure`
// are those marked as a season: "S03", "3ª", or next to the word.
function takeSeasons(name: string): Seasons {
  const all = new Set<number>()
  const sure = new Set<number>()
  const add = (n: number, marked = true) => {
    all.add(n)
    if (marked) sure.add(n)
    return ' '
  }
  const addRange = (first: number, last: number, marked = true) => {
    for (let n = first; n <= last; n++) add(n, marked || n === first)
    return ' '
  }
  // `beside` is the position of the number next to the word (-1: the last).
  const addList = (list: string, beside: number) => {
    const items = [...list.matchAll(/(s?)(\d{1,2})([aªº°]?)(?![a-z0-9])/gi)]
    items.forEach((m, i) => add(Number(m[2]), Boolean(m[1] || m[3]) || i === (beside + items.length) % items.length))
    return ' '
  }
  const rest = plainNumbers(name)
    .replace(ORDINAL_LIST_RE, m => addList(m, -1))
    .replace(SEASON_LIST_RE, m => addList(m, 0))
    .replace(SEASON_RANGE_RE, (m, a, b) => addRange(Number(a), Number(b), !/^s\d+-\d+$/i.test(m)))
    .replace(ORDINAL_RANGE_RE, (_, a, b) => addRange(Number(a), Number(b)))
    .replace(SEASON_COUNT_RE, (_, n) => addRange(1, Number(n)))
    .replace(ORDINAL_SEASON_RE, (_, n) => add(Number(n)))
    .replace(SEASON_RE, (_, a, b) => add(Number(a ?? b)))
  return { all, sure, rest }
}

export function extractSeasons(name: string): Seasons {
  const found = takeSeasons(name)
  for (const { season } of extractSeasonEpisodes(name)) {
    found.all.add(season)
    found.sure.add(season)
  }
  return found
}

// `sure` are the numbers called episodes; the rest up to `last` is only likely.
export function loneEpisodes(name: string): { first: number; last: number; sure: number[] } | null {
  const plain = oneSpace(stripAccents(takeSeasons(name).rest))
  const named = NAMED_EPISODE_RE.exec(plain)
  if (named) {
    const sure = [Number(named[1]), ...numbersIn(named[2] ?? '')]
    return { first: sure[0], last: Number(named[3] ?? sure[0]), sure }
  }
  const dashed = DASHED_EPISODE_RE.exec(plain)
  if (!dashed || Number(dashed[2] ?? dashed[1]) < Number(dashed[1])) return null
  // In a pack a number is no proof of being an episode, unless written as one:
  // "04", or "1 a 10".
  const isPack = SEVERAL_SEASONS_RE.test(name) || COMPLETE_RE.test(plain.slice(0, dashed.index))
  if (isPack && !dashed[2] && !dashed[1].startsWith('0')) return null
  return { first: Number(dashed[1]), last: Number(dashed[2] ?? dashed[1]), sure: [] }
}

function packFit(name: string, season: number): LibraryFit {
  const { all } = extractSeasons(name)
  // "Temporadas" beside a single number is a list nobody taught us to read.
  const unread = all.size === 1 && SEVERAL_SEASONS_RE.test(name)
  return season <= 0 || all.size === 0 || all.has(season) || unread ? 'maybe' : 'no'
}

function seasonFit(name: string, season: number): LibraryFit {
  if (season <= 0 || extractSeasons(name).sure.has(season)) return 'yes'
  return packFit(name, season)
}

// The same name with "8 de 8" and "08+" read as the number they start with, which
// may be the end of a range: "S02 - 1-8 de 8". A name is only refused when both
// readings refuse it.
export function readCountsAsNumbers(name: string): string {
  return name.replace(/[–—]/g, '-')
    .replace(/(\d)\+/g, '$1 ')
    .replace(FULL_COUNT_RE, (all: string, _word, count: string) => `${all.slice(0, all.search(/\d/))}${count} `)
}

export function seasonEpisodeFit(name: string, season: number, episode: number): LibraryFit {
  const fit = readEpisodeFit(name, season, episode)
  return fit === 'no' && episode > 0 ? readEpisodeFit(readCountsAsNumbers(name), season, episode) : fit
}

function readEpisodeFit(name: string, season: number, episode: number): LibraryFit {
  if (episode <= 0) return seasonFit(name, season)
  const pairs = extractSeasonEpisodes(name)
  if (pairs.length > 0) {
    return pairs.some(p => p.episode === episode && (season <= 0 || p.season === season)) ? 'yes' : 'no'
  }
  const lone = loneEpisodes(name)
  if (lone?.sure.includes(episode)) return seasonFit(name, season)
  if (lone && (episode < lone.first || episode > lone.last)) return 'no'
  // Only a number called an episode is one for sure: a bare number after a dash
  // is likely to be, and a name that states none may be the pack it is in.
  return packFit(name, season)
}

// Everything that is not the title: replaced by a blank, or by a mark that
// tells where the title ended.
export function stripTechMetadata(name: string, by = ' '): string {
  return [
    DIMENSION_RE, CH_LAYOUT_RE, DEC_UNIT_RE, INT_UNIT_RE, RESOLUTION_RE,
    CODEC_RE, AUDIO_CODEC_CH_RE, AUDIO_CH_RE, SE_TOKEN_RE,
  ].reduce((rest, re) => rest.replace(re, by), spaceOpening(name))
}
