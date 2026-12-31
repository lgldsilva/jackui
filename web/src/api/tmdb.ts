import { api } from './http'
import { getSWRSessionGeneration, invalidateSWR, swrFetch } from '../lib/swrCache'
import { isRevealHidden } from '../lib/reveal'

// ─── TMDB enrichment ──────────────────────────────────────────────────────

export type TmdbMatch = {
  tmdbId: number
  imdbId?: string
  title: string
  originalTitle?: string // original (untranslated) title — used to seed the search
  year: number
  posterUrl: string
  overview: string
  voteAverage: number
  imdbRating?: number
  kind: 'movie' | 'tv'
  popularity?: number
  direction?: 'up' | 'down' | 'new' | 'same' // movimento no ranking vs semana passada
  rankDelta?: number
}

// Soft session cache. Server already caches 30d but this keeps repeated titles
// (same card re-mounting) free within a session.
const tmdbSessionCache = new Map<string, TmdbMatch | null>()

// COALESCING: instead of N visible cards each firing a GET /tmdb/match, calls
// within a short window (~40ms) become ONE POST /tmdb/match/batch. Preserves the
// lazy-load (the IntersectionObserver decides WHEN each card asks; only the burst
// is grouped) — no change needed in the 5 list pages that call tmdbMatch.
const tmdbQueue: { title: string; resolve: (m: TmdbMatch | null) => void }[] = []
let tmdbFlushTimer: ReturnType<typeof setTimeout> | null = null

function flushTmdbQueue() {
  if (tmdbFlushTimer) { clearTimeout(tmdbFlushTimer); tmdbFlushTimer = null }
  const batch = tmdbQueue.splice(0)
  if (batch.length === 0) return
  const titles = [...new Set(batch.map(b => b.title))]
  api.post<{ matches?: Record<string, TmdbMatch> }>('/tmdb/match/batch', { titles }, { validateStatus: () => true })
    .then(r => {
      const matches = r.status === 200 ? (r.data?.matches ?? {}) : {}
      for (const b of batch) {
        const m = matches[b.title] ?? null
        tmdbSessionCache.set(b.title.trim().toLowerCase(), m)
        b.resolve(m)
      }
    })
    .catch(() => { for (const b of batch) b.resolve(null) })
}

export const tmdbMatch = (title: string): Promise<TmdbMatch | null> => {
  const key = title.trim().toLowerCase()
  if (tmdbSessionCache.has(key)) return Promise.resolve(tmdbSessionCache.get(key)!)
  return new Promise(resolve => {
    tmdbQueue.push({ title, resolve })
    if (tmdbQueue.length >= 80) flushTmdbQueue()
    else if (!tmdbFlushTimer) tmdbFlushTimer = setTimeout(flushTmdbQueue, 40)
  })
}

// tmdbTrending returns this week's trending movies + shows for the Discover page.
// Empty array when TMDB is disabled (no key) or on error — the page degrades to
// an "enable TMDB" hint rather than failing.
export type TmdbGenre = { id: number; name: string }

// tmdbTrending returns the trending list. With year/genre it switches to TMDB
// /discover (filtered); without, the weekly trending (carrying ↑/↓ direction).
export const tmdbTrending = (opts?: { year?: number; genre?: number }): Promise<TmdbMatch[]> => {
  const params = new URLSearchParams()
  if (opts?.year) params.set('year', String(opts.year))
  if (opts?.genre) params.set('genre', String(opts.genre))
  const qs = params.toString()
  const path = qs ? `/tmdb/trending?${qs}` : '/tmdb/trending'
  return swrFetch(`tmdb:trending:${qs}`, async () => {
    try {
      const { data } = await api.get<TmdbMatch[]>(path, { validateStatus: () => true })
      return Array.isArray(data) ? data : []
    } catch {
      return []
    }
  }, 180_000)
}

// A recommendation is a TMDB match plus why it surfaced (the watched title that
// seeded it) and how many watched titles point to it.
export type TmdbRecommendation = TmdbMatch & {
  becauseOf?: string
  score?: number
}

// tmdbRecommendations returns personalized recommendations derived from the
// user's watched library. Empty array when TMDB is disabled or nothing has been
// watched yet — the Discover page just hides the section.
type RecommendationsSession = {
  generation: number
  version: number
  pending: Set<Promise<void>>
}
let recommendationsSession: RecommendationsSession | null = null

function currentRecommendationsSession(): RecommendationsSession {
  const generation = getSWRSessionGeneration()
  if (!recommendationsSession || recommendationsSession.generation !== generation) {
    recommendationsSession = { generation, version: 0, pending: new Set() }
  }
  return recommendationsSession
}

export const tmdbRecommendations = async (): Promise<TmdbRecommendation[]> => {
  const reveal = isRevealHidden()
  const key = `tmdb:recs:${reveal ? 'revealed' : 'hidden'}`
  const session = currentRecommendationsSession()
  for (;;) {
    const version = session.version
    await Promise.all(session.pending)
    if (session.generation !== getSWRSessionGeneration()) return []
    if (version !== session.version) continue
    let recommendations: TmdbRecommendation[]
    try {
      recommendations = await swrFetch(key, async () => {
        const { data } = await api.get<TmdbRecommendation[]>('/recommendations', {
          headers: { 'X-JackUI-Reveal-Hidden': reveal ? '1' : '0' },
          sessionGeneration: session.generation,
        } as import('axios').AxiosRequestConfig & { sessionGeneration: number })
        return Array.isArray(data) ? data : []
      }, 120_000)
    } catch {
      return []
    }
    if (session.generation !== getSWRSessionGeneration()) return []
    if (version === session.version) return recommendations
  }
}

// Dismissals coordinate readers in the same login session; logout retires them.
export const tmdbDismissRecommendation = async (kind: 'movie' | 'tv', tmdbId: number): Promise<void> => {
  const session = currentRecommendationsSession()
  session.version++
  invalidateSWR('tmdb:recs')
  const request = api.post('/recommendations/dismiss', { kind, tmdbId }, { sessionGeneration: session.generation } as import('axios').AxiosRequestConfig & { sessionGeneration: number })
  const settled = request.then(() => {}, () => {})
  session.pending.add(settled)
  try {
    const response = await request
    if (response.status < 200 || response.status >= 300) throw new Error(`Dismiss failed (${response.status})`)
  } finally {
    session.pending.delete(settled)
    session.version++
    if (session.generation === getSWRSessionGeneration()) invalidateSWR('tmdb:recs')
  }
}

// tmdbGenres returns the merged movie+tv genre list for the Discover filter.
export const tmdbGenres = async (): Promise<TmdbGenre[]> => {
  try {
    const { data } = await api.get<TmdbGenre[]>('/tmdb/genres', { validateStatus: () => true })
    return Array.isArray(data) ? data : []
  } catch {
    return []
  }
}

// ─── Trailers ───────────────────────────────────────────────────────────────

export type TmdbVideo = {
  key: string // YouTube video id
  name: string
  type: 'Trailer' | 'Teaser'
  official: boolean
}

// Session cache: trailers don't change mid-session and the button can be
// clicked repeatedly from cards sharing the same title.
const videosCache = new Map<string, TmdbVideo[]>()

// tmdbVideos returns the YouTube trailers of a title, best first. Empty array
// when there's none / TMDB off / error — callers degrade to "no trailer".
export const tmdbVideos = async (kind: 'movie' | 'tv', id: number): Promise<TmdbVideo[]> => {
  const cacheKey = `${kind}:${id}`
  const cached = videosCache.get(cacheKey)
  if (cached) return cached
  try {
    const { data } = await api.get<TmdbVideo[]>(`/tmdb/videos?kind=${kind}&id=${id}`, { validateStatus: () => true })
    const videos = Array.isArray(data) ? data : []
    videosCache.set(cacheKey, videos)
    return videos
  } catch {
    return []
  }
}

export type SeriesEpisode = { season: number; episode: number; name: string; airDate: string }
export type SeriesCatalog = {
  id: number
  title: string
  originalTitle: string
  year?: number
  episodes: SeriesEpisode[]
}

export async function seriesCatalog(id: number, signal: AbortSignal): Promise<SeriesCatalog> {
  const { data } = await api.get<SeriesCatalog>(`/tmdb/tv/${id}/episodes`, { signal })
  return data
}

/** TV shows by name, best first. Rejects when TMDB cannot be asked, so that no
 * answer never reads as "no such show". */
export async function searchSeries(name: string, signal: AbortSignal): Promise<TmdbMatch[]> {
  const { data } = await api.get<TmdbMatch[]>('/tmdb/search/tv', { params: { q: name }, signal })
  return data
}

export type TmdbTitlesRequest = {
  query: string
  year?: number
  kind?: string
}

/** Catalog lookup for chat title picking. POST keeps the title out of URL logs.
 * Sends kind only when movie or tv, and omits non-positive year. */
export async function tmdbTitles(req: TmdbTitlesRequest, signal?: AbortSignal): Promise<TmdbMatch[]> {
  const body: { query: string; year?: number; kind?: 'movie' | 'tv' } = {
    query: req.query.trim(),
  }
  if (req.year && req.year > 0) body.year = req.year
  if (req.kind === 'movie' || req.kind === 'tv') body.kind = req.kind
  const { data } = await api.post<TmdbMatch[]>('/tmdb/titles', body, { signal })
  return Array.isArray(data) ? data : []
}

/** IMDb id for one chosen catalog title; empty string when TMDB has none. */
export async function tmdbTitleImdbId(
  kind: 'movie' | 'tv',
  id: number,
  signal?: AbortSignal,
): Promise<string> {
  const { data } = await api.get<{ imdbId?: string }>(`/tmdb/titles/${kind}/${id}/imdb`, { signal })
  return typeof data?.imdbId === 'string' ? data.imdbId : ''
}
