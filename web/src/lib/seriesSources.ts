import type { SearchResult } from '../api/client'
import { api } from '../api/http'
import type { StreamFile, TorrentInfo } from '../api/stream-types'
import type { SeriesCatalog, SeriesEpisode } from '../api/tmdb'
import { BATCH_CAPS } from './batchChunk'
import { canonicalInfoHash, extractInfoHashFromMagnet } from './magnet'
import { episodeKey, matchFile, matchRelease } from './seriesSourcesMatch'
import { load } from './storage'

export type SeriesSource = { result: SearchResult; info: TorrentInfo; file: StreamFile; source: string }
export type SeriesChoice = { episode: SeriesEpisode; sources: SeriesSource[] }
export type SeriesPlan = { choices: SeriesChoice[]; failedSearches: number; failedMetadata: number }

type Candidate = { result: SearchResult; hash: string; single: string }
type Metadata = { infoHash: string; name?: string; files?: StreamFile[] }
type Progress = (done: number, total: number) => void

// Each season with its episodes, in order: what the page offers to narrow a search.
export function seasonCounts(catalog: SeriesCatalog): [season: number, count: number][] {
  const counts = new Map<number, number>()
  for (const { season } of catalog.episodes) counts.set(season, (counts.get(season) ?? 0) + 1)
  return [...counts].sort(([a], [b]) => a - b)
}

// A search already fans out across indexers. Limit both that and concurrent
// uncached metadata requests, and never start the next job after cancellation.
async function bounded<T, R>(items: T[], signal: AbortSignal, run: (item: T) => Promise<R>) {
  const results: R[] = []
  let next = 0
  async function worker() {
    while (next < items.length) {
      signal.throwIfAborted()
      const index = next++
      results[index] = await run(items[index])
    }
  }
  await Promise.all([worker(), worker()])
  signal.throwIfAborted()
  return results
}

function queries(catalog: SeriesCatalog) {
  const names = [catalog.originalTitle.trim(), catalog.title.trim()].filter(Boolean)
  const seasons = catalog.episodes.map(e => names[0] + ' S' + String(e.season).padStart(2, '0'))
  return [...new Set([...names, ...seasons])]
}

// Search strips the API key. Only forward download links; the server also
// verifies the configured Jackett host before injecting its own credential.
function jackettLink(link: string): string {
  if (!link) return ''
  try {
    const u = new URL(link)
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return ''
    if (u.username || u.password || u.searchParams.has('apikey')) return ''
    return u.pathname.includes('/dl/') ? link : ''
  } catch {
    return ''
  }
}

function candidate(catalog: SeriesCatalog, result: SearchResult): Candidate | null {
  const match = matchRelease(catalog, result)
  if (!match) return null
  const hash = canonicalInfoHash(result.infoHash, result.magnetUri)
  const magnetHash = extractInfoHashFromMagnet(result.magnetUri)
  if (magnetHash && hash !== magnetHash) return null
  const link = jackettLink(result.link)
  if (!link && !magnetHash) return null
  return { result: { ...result, link, magnetUri: magnetHash ? result.magnetUri : '' }, hash, single: match.single }
}

// One entry per torrent. Conflicting episode labels on one hash can never
// use an auto-pick.
function mergeReleases(catalog: SeriesCatalog, results: SearchResult[]): Candidate[] {
  const episodeKeys = new Set(catalog.episodes.map(episodeKey))
  const releaseMap = new Map<string, Candidate>()
  for (const result of results) {
    const item = candidate(catalog, result)
    if (!item || (item.single && !episodeKeys.has(item.single))) continue
    const key = item.hash || item.result.link
    const previous = releaseMap.get(key)
    const release = previous?.result.link ? previous : item
    if (previous && previous.single !== item.single) release.single = ''
    releaseMap.set(key, release)
  }
  return [...releaseMap.values()]
}

async function search(catalog: SeriesCatalog, scoped: SeriesCatalog, signal: AbortSignal) {
  const preferDual = load('search.preferDual', false)
  const dualOnly = load('search.dualOnly', false)
  let failedSearches = 0
  const terms = queries(scoped)
  const searches = await bounded(terms, signal, async q => {
    const params = { q, seriesPreview: '1', prefer_dual: preferDual ? '1' : undefined, dual_only: dualOnly ? '1' : undefined }
    try {
      const { data } = await api.get<SearchResult[]>('/search', { params, signal })
      return data ?? []
    } catch {
      failedSearches++
      return []
    }
  })
  // Nothing was asked: an empty preview would claim the show has no sources.
  if (failedSearches === terms.length) throw new Error('No search answered')
  // Merge against the full catalog first. A link without a hash may still
  // resolve to the same torrent as a conflicting single from another season.
  const releases = mergeReleases(catalog, searches.flat())
  if (scoped === catalog) return { releases, failedSearches }
  const wanted = new Set(scoped.episodes.map(episodeKey))
  return { releases: releases.filter(r => !r.hash || !r.single || wanted.has(r.single)), failedSearches }
}

async function cachedMetadata(releases: Candidate[], signal: AbortSignal) {
  const keys = releases.map(r => r.hash).filter(Boolean)
  const cache = new Map<string, Metadata>()
  for (let i = 0; i < keys.length; i += BATCH_CAPS.metadata) {
    signal.throwIfAborted()
    const hashes = keys.slice(i, i + BATCH_CAPS.metadata)
    try {
      const { data } = await api.post<{ results: Record<string, Metadata> }>('/stream/metadata/batch', { hashes }, { signal })
      for (const [hash, info] of Object.entries(data.results)) {
        if (info.files?.length) cache.set(hash, info)
      }
    } catch {
      // Optional cache. Cold resolution handles a miss or a disabled cache.
      signal.throwIfAborted()
    }
  }
  return cache
}

async function readMetadata(payload: { url: string } | { magnet: string }, signal: AbortSignal) {
  const { data } = await api.post<Metadata>('/stream/metadata/resolve', payload, { signal, timeout: 45000 })
  if (!data.files?.length) throw new Error('No torrent files available')
  return data
}

async function linkMetadata(result: SearchResult, signal: AbortSignal) {
  try {
    return await readMetadata({ url: result.link }, signal)
  } catch (error) {
    signal.throwIfAborted()
    if (!result.magnetUri) throw error
    return undefined
  }
}

async function resolve(item: Candidate, cache: Map<string, Metadata>, signal: AbortSignal, requireFile: boolean) {
  const { result, hash, single } = item
  let meta = cache.get(hash)
  let source = result.magnetUri || result.link
  if (!meta && result.link) {
    meta = await linkMetadata(result, signal)
    if (meta) source = result.link
  }
  if (!meta && (requireFile || !single)) meta = await readMetadata({ magnet: result.magnetUri }, signal)
  const infoHash = meta ? canonicalInfoHash(meta.infoHash) : hash
  if (!infoHash || (hash && hash !== infoHash)) throw new Error('Inconsistent torrent identity')
  const files = meta?.files ?? []
  if (new Set(files.map(f => f.index)).size !== files.length) throw new Error('Ambiguous file indexes')
  const info: TorrentInfo = {
    infoHash, files, name: meta?.name || result.title, totalSize: result.size,
    peers: 0, seeders: result.seeders, downRate: 0, upRate: 0, progress: 0, primaryFile: -1,
  }
  return { info, source, result }
}

// Reads the file list of a source found without one and returns the source with
// the episode's own file. Drive needs it: there is no worker to pick later.
export async function locateFile(catalog: SeriesCatalog, episode: SeriesEpisode, source: SeriesSource, signal: AbortSignal): Promise<SeriesSource> {
  const { info, result } = source
  const meta = await readMetadata(/^https?:/i.test(source.source) ? { url: source.source } : { magnet: source.source }, signal)
  if (canonicalInfoHash(meta.infoHash) !== info.infoHash) throw new Error('Inconsistent torrent identity')
  const key = episodeKey(episode)
  const found = picks(catalog, { result, source: source.source, info: { ...info, files: meta.files ?? [] } }, key).get(key)
  if (!found) throw new Error('Episode not found in the torrent')
  return found
}

function picks(catalog: SeriesCatalog, resolved: Omit<SeriesSource, 'file'>, single: string) {
  const { info, result } = resolved
  const found = new Map<string, SeriesSource>()
  if (!info.files.length && single) {
    const file: StreamFile = { index: -1, path: '', size: result.size, isVideo: true, downloaded: 0, progress: 0, priority: 'none' }
    found.set(single, { ...resolved, file })
    return found
  }
  for (const file of info.files) {
    const key = matchFile(catalog, file)
    if (!key || (single && key !== single)) continue
    if (!Number.isInteger(file.index) || file.index < 0) continue
    if (file.size > (found.get(key)?.file.size ?? 0)) found.set(key, { ...resolved, file })
  }
  return found
}

export async function findSeriesSources(catalog: SeriesCatalog, signal: AbortSignal, onProgress?: Progress, season?: number): Promise<SeriesPlan> {
  signal.throwIfAborted()
  const scoped = season === undefined ? catalog : { ...catalog, episodes: catalog.episodes.filter(e => e.season === season) }
  if (!scoped.episodes.length) return { choices: [], failedMetadata: 0, failedSearches: 0 }
  const { releases, failedSearches } = await search(catalog, scoped, signal)
  const cache = await cachedMetadata(releases, signal)
  let failedMetadata = 0
  let done = 0
  onProgress?.(done, releases.length)
  const sets = await bounded(releases, signal, async item => {
    try {
      // A skipped season query could have labelled this same magnet differently.
      return picks(catalog, await resolve(item, cache, signal, season !== undefined), item.single)
    } catch {
      failedMetadata++
      return new Map<string, SeriesSource>()
    } finally {
      if (!signal.aborted) onProgress?.(++done, releases.length)
    }
  })
  const choices = groupChoices(scoped, sets)
  return { choices, failedSearches, failedMetadata }
}

// Two distinct URLs may resolve to the same hash. Once an exact file list is
// known, never mix it with the worker's single-file auto-pick for this hash.
function indexedSources(sets: Map<string, SeriesSource>[]) {
  const exact = new Set<string>()
  const labels = new Map<string, Set<string>>()
  for (const set of sets) {
    for (const [key, pick] of set) {
      const hash = pick.info.infoHash
      if (pick.file.index >= 0) exact.add(hash)
      const episodes = labels.get(hash) ?? new Set<string>()
      episodes.add(key)
      labels.set(hash, episodes)
    }
  }
  return (pick: SeriesSource) => pick.file.index >= 0 ||
    (!exact.has(pick.info.infoHash) && labels.get(pick.info.infoHash)?.size === 1)
}

function groupChoices(catalog: SeriesCatalog, sets: Map<string, SeriesSource>[]) {
  const byEpisode = new Map<string, Map<string, SeriesSource>>()
  const assigned = new Set<string>()
  const allowed = indexedSources(sets)
  for (const set of sets) {
    for (const [key, pick] of set) {
      const id = pick.info.infoHash + ':' + pick.file.index
      if (assigned.has(id) || !allowed(pick)) continue
      assigned.add(id)
      const sources = byEpisode.get(key) ?? new Map<string, SeriesSource>()
      sources.set(pick.info.infoHash, pick)
      byEpisode.set(key, sources)
    }
  }
  return catalog.episodes.map(episode => {
    const options = byEpisode.get(episodeKey(episode))
    const sources = options ? [...options.values()] : []
    // Stable within each tier, preserving the indexer's audio preference order.
    sources.sort((a, b) => Number(a.file.index < 0) - Number(b.file.index < 0))
    return { episode, sources }
  })
}
