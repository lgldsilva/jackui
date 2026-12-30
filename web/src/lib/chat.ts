import type { ChatAudio, ChatIntent, ChatPrevious, ChatResolution } from '../api/chat'
import type { SearchResult } from '../api/client'
import type { ManagerFile, ManagerFilesResponse } from '../components/downloads/manager/filesApi'
import { groupByInfoHash } from './group'

export const MAX_CHAT_TURNS = 50
export const MAX_CHAT_MESSAGE_LEN = 500
export const MAX_LIBRARY_PAGES = 8
export const LIBRARY_PAGE_SIZE = 200
export const LIBRARY_DISPLAY_STEP = 10
export const SEARCH_DISPLAY_LIMIT = 10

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

const YEAR_RE = /(?:^|[^0-9])(18[89]\d|19\d{2}|20\d{2})(?![0-9pPiI])/g
const SE_RE = /\bs(\d{1,3})\s*e(\d{1,3})\b|\b(\d{1,2})x(\d{1,3})\b/gi
const SEASON_RE = /\bs(\d{1,3})\b|\b(?:season|temporada)\s*(\d{1,3})\b/gi

export type LibrarySearchPageFetcher = (
  params: { limit: number; cursor?: string; search: string },
  signal?: AbortSignal,
) => Promise<ManagerFilesResponse>

export type LibrarySearchResult = {
  items: ManagerFile[]
  pagesFetched: number
  partial: boolean
}

export type FilteredSearchResult = {
  items: SearchResult[]
  totalGroups: number
  filterRelaxed: boolean
}

export type ChatErrorKind =
  | 'canceled'
  | 'not_found'
  | 'forbidden'
  | 'rate_limited'
  | 'unavailable'
  | 'network'

export type ChatErrorInfo = {
  kind: ChatErrorKind
  retryAfterSec?: number
}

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

export function extractYears(name: string): number[] {
  const years: number[] = []
  YEAR_RE.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = YEAR_RE.exec(name)) !== null) {
    years.push(Number(match[1]))
  }
  return years
}

function matchesYear(name: string, targetYear: number): boolean {
  if (targetYear <= 0) return true
  const years = extractYears(name)
  return years.length === 0 || years.includes(targetYear)
}

function extractSeasonEpisodes(name: string): Array<{ season: number; episode: number }> {
  const found: Array<{ season: number; episode: number }> = []
  SE_RE.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = SE_RE.exec(name)) !== null) {
    const s = Number(match[1] ?? match[3])
    const e = Number(match[2] ?? match[4])
    found.push({ season: s, episode: e })
  }
  return found
}

function extractSeasons(name: string): number[] {
  const seasons = new Set<number>()
  for (const pair of extractSeasonEpisodes(name)) seasons.add(pair.season)
  SEASON_RE.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = SEASON_RE.exec(name)) !== null) {
    seasons.add(Number(match[1] ?? match[2]))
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

function matchTargetTokens(phrase: string): string[] {
  const tokens = normalizeTokens(phrase)
  const core = tokens.filter(t => !MARKER_RE.test(t))
  return core.length > 0 ? core : tokens
}

function phraseMatchesCandidate(phrase: string, candidateTokens: ReadonlySet<string>): boolean {
  const target = matchTargetTokens(phrase)
  return target.length > 0 && target.every(tok => candidateTokens.has(tok))
}

export function matchesLibraryFile(
  name: string,
  intent: Pick<ChatIntent, 'title' | 'aliases' | 'year' | 'season' | 'episode'>,
): boolean {
  if (!matchesYear(name, intent.year)) return false
  if (!matchesSeasonEpisode(name, intent.season, intent.episode)) return false
  const candidateTokens = new Set(normalizeTokens(name))
  const phrases = [intent.title, ...(intent.aliases ?? [])]
  return phrases.some(p => phraseMatchesCandidate(p, candidateTokens))
}

export function dedupeManagerFiles(items: readonly ManagerFile[]): ManagerFile[] {
  const seen = new Set<string>()
  const out: ManagerFile[] = []
  for (const item of items) {
    if (seen.has(item.id)) continue
    seen.add(item.id)
    out.push(item)
  }
  return out
}

function makeAbortError(): Error {
  const err = new Error('Aborted')
  err.name = 'AbortError'
  return err
}

function collectMatchedPage(
  items: readonly ManagerFile[],
  intent: ChatIntent,
  seen: Set<string>,
  out: ManagerFile[],
): void {
  for (const item of items) {
    if (seen.has(item.id) || !matchesLibraryFile(item.name, intent)) continue
    seen.add(item.id)
    out.push(item)
  }
}

export async function searchLibraryRoundRobin(
  intent: ChatIntent,
  fetchPage: LibrarySearchPageFetcher,
  signal?: AbortSignal,
  maxPages = MAX_LIBRARY_PAGES,
): Promise<LibrarySearchResult> {
  const queue = buildLibraryKeywords(intent.title, intent.aliases)
    .map(search => ({ search, cursor: undefined as string | undefined }))
  const seen = new Set<string>()
  const items: ManagerFile[] = []
  let pagesFetched = 0

  while (queue.length > 0 && pagesFetched < maxPages) {
    if (signal?.aborted) throw makeAbortError()
    const next = queue.shift()!
    const page = await fetchPage({ limit: LIBRARY_PAGE_SIZE, cursor: next.cursor, search: next.search }, signal)
    pagesFetched += 1
    collectMatchedPage(page.items, intent, seen, items)
    if (page.nextCursor && page.nextCursor !== next.cursor) {
      queue.push({ search: next.search, cursor: page.nextCursor })
    }
  }
  return { items, pagesFetched, partial: queue.length > 0 }
}

function pad2(n: number): string {
  return String(n).padStart(2, '0')
}

export function formatSeasonEpisode(season: number, episode: number): string {
  if (season <= 0) return ''
  const s = `S${pad2(season)}`
  return episode > 0 ? `${s}E${pad2(episode)}` : s
}

export function buildSearchQuery(
  intent: Pick<ChatIntent, 'title' | 'year' | 'season' | 'episode'>,
): string {
  const base = intent.title.trim()
  if (!base) return ''
  const tag = formatSeasonEpisode(intent.season, intent.episode)
  if (tag) return `${base} ${tag}`
  return intent.year > 0 ? `${base} ${intent.year}` : base
}

function normalizeResolution(value?: string): ChatResolution | '' {
  const low = (value ?? '').trim().toLowerCase()
  if (low === '4k' || low === 'uhd' || low === '2160p') return '2160p'
  if (low === '1080p' || low === '720p') return low
  return ''
}

function matchesAudioFlag(result: SearchResult, audio: ChatAudio): boolean {
  if (!audio) return true
  if (audio === 'dual') return result.audioFlags?.dual === true
  return result.audioFlags?.dub === true || result.audioFlags?.dual === true
}

export function filterSearchResults(
  results: readonly SearchResult[],
  intent: Pick<ChatIntent, 'resolution' | 'audio'>,
): FilteredSearchResult {
  const grouped = groupByInfoHash([...results])
  const hasFilter = Boolean(intent.resolution || intent.audio)
  if (!hasFilter) {
    return { items: grouped.slice(0, SEARCH_DISPLAY_LIMIT), totalGroups: grouped.length, filterRelaxed: false }
  }
  const filtered = grouped.filter(r => {
    const resOk = !intent.resolution || normalizeResolution(r.quality?.resolution) === intent.resolution
    return resOk && matchesAudioFlag(r, intent.audio)
  })
  if (filtered.length === 0 && grouped.length > 0) {
    return { items: grouped.slice(0, SEARCH_DISPLAY_LIMIT), totalGroups: grouped.length, filterRelaxed: true }
  }
  return { items: filtered.slice(0, SEARCH_DISPLAY_LIMIT), totalGroups: filtered.length, filterRelaxed: false }
}

export function toPreviousIntent(intent: ChatIntent): ChatPrevious {
  return {
    action: intent.action,
    title: intent.title,
    year: intent.year,
    kind: intent.kind,
    season: intent.season,
    episode: intent.episode,
    resolution: intent.resolution,
    audio: intent.audio,
  }
}

export function appendTurn<T>(turns: readonly T[], turn: T, max = MAX_CHAT_TURNS): T[] {
  const next = [...turns, turn]
  return next.length > max ? next.slice(next.length - max) : next
}

export function isAbortError(err: unknown): boolean {
  if (!err || typeof err !== 'object') return false
  const rec = err as { name?: string; code?: string }
  return rec.name === 'AbortError' || rec.name === 'CanceledError' || rec.code === 'ERR_CANCELED'
}

function parseRetryAfter(headers: Record<string, unknown> | undefined): number | undefined {
  if (!headers) return undefined
  const raw = headers['retry-after'] ?? headers['Retry-After']
  const secs = Number(raw)
  return Number.isFinite(secs) && secs > 0 ? Math.ceil(secs) : undefined
}

export function classifyChatError(err: unknown): ChatErrorInfo {
  if (isAbortError(err)) return { kind: 'canceled' }
  const res = (err as { response?: { status?: number; headers?: Record<string, unknown> } })?.response
  const status = res?.status
  if (status === 404) return { kind: 'not_found' }
  if (status === 401 || status === 403) return { kind: 'forbidden' }
  if (status === 429) return { kind: 'rate_limited', retryAfterSec: parseRetryAfter(res?.headers) }
  if (status === 503 || status === 502 || status === 504) return { kind: 'unavailable' }
  return { kind: 'network' }
}
