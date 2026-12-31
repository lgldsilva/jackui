import type { ChatIntent, ChatPrevious } from '../api/chat'
import type { ManagerFile, ManagerFilesResponse } from '../components/downloads/manager/filesApi'
import { buildLibraryKeywords, buildSpareKeywords, libraryFit } from './chatMatch'

export {
  buildLibraryKeywords,
  extractYears,
  libraryFit,
  normalizeText,
  normalizeTokens,
  pickSearchWord,
  stripAccents,
} from './chatMatch'

export const MAX_CHAT_TURNS = 50
export const MAX_CHAT_MESSAGE_LEN = 500
export const MAX_LIBRARY_PAGES = 8
export const LIBRARY_PAGE_SIZE = 200
export const LIBRARY_DISPLAY_STEP = 10

export type ChatStage = 'interpreting' | 'catalog' | 'library' | 'search'

export type LibrarySearchPageFetcher = (
  params: { limit: number; cursor?: string; search: string },
  signal?: AbortSignal,
) => Promise<ManagerFilesResponse>

export type LibrarySearchResult = {
  items: ManagerFile[]
  // Share the title's words but have others too: the person has to look.
  maybe: ManagerFile[]
  pagesFetched: number
  partial: boolean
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

function makeAbortError(): Error {
  const err = new Error('Aborted')
  err.name = 'AbortError'
  return err
}

function collectMatchedPage(
  items: readonly ManagerFile[],
  intent: ChatIntent,
  seen: Set<string>,
  out: Readonly<Record<'yes' | 'maybe', ManagerFile[]>>,
): void {
  for (const item of items) {
    const fit = libraryFit(item.name, intent)
    if (fit === 'no' || seen.has(item.id)) continue
    seen.add(item.id)
    out[fit].push(item)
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
  const found = { yes: [] as ManagerFile[], maybe: [] as ManagerFile[] }
  let pagesFetched = 0

  let spare = buildSpareKeywords(intent.title, intent.aliases)
  while (queue.length > 0 && pagesFetched < maxPages) {
    if (signal?.aborted) throw makeAbortError()
    const next = queue.shift()!
    const page = await fetchPage({ limit: LIBRARY_PAGE_SIZE, cursor: next.cursor, search: next.search }, signal)
    pagesFetched += 1
    collectMatchedPage(page.items, intent, seen, found)
    if (page.nextCursor && page.nextCursor !== next.cursor) {
      queue.push({ search: next.search, cursor: page.nextCursor })
    }
    if (queue.length === 0 && found.yes.length === 0) {
      queue.push(...spare.map(search => ({ search, cursor: undefined })))
      spare = []
    }
  }
  return { items: found.yes, maybe: found.maybe, pagesFetched, partial: queue.length > 0 }
}

function pad2(n: number): string {
  return String(n).padStart(2, '0')
}

export function formatSeasonEpisode(season: number, episode: number): string {
  if (season <= 0) return ''
  const s = `S${pad2(season)}`
  return episode > 0 ? `${s}E${pad2(episode)}` : s
}

// An episode asked without its season is most often of the first or only one;
// the card and the ranker share this effective season.
export function effectiveSeason(intent: Pick<ChatIntent, 'season' | 'episode'>): number {
  if (intent.season > 0) return intent.season
  return intent.episode > 0 ? 1 : 0
}

export function buildSearchQuery(
  intent: Pick<ChatIntent, 'title' | 'year' | 'season' | 'episode'>,
): string {
  const base = intent.title.trim()
  if (!base) return ''
  const tag = formatSeasonEpisode(effectiveSeason(intent), intent.episode)
  if (tag) return `${base} ${tag}`
  return intent.year > 0 ? `${base} ${intent.year}` : base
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
