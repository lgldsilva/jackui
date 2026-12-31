import type { SearchResult, StreamFile, TorrentInfo } from '../../api/client'
import { canonicalInfoHash } from '../../lib/magnet'

export interface ResolveDeps {
  metadata: (hash: string, signal?: AbortSignal) => Promise<TorrentInfo | null>
  add: (source: string, signal?: AbortSignal) => Promise<TorrentInfo>
}

export type ResolveGuard = {
  signal?: AbortSignal
  isCurrent?: () => boolean
}

export type ResolvedFiles =
  | { files: StreamFile[]; error?: undefined; cancelled?: undefined }
  | { files?: undefined; error: string; cancelled?: undefined }
  | { files?: undefined; error?: undefined; cancelled: true }

const CANCELLED: ResolvedFiles = { cancelled: true }

type AddOutcome =
  | { info: TorrentInfo; error?: undefined; cancelled?: undefined }
  | { info?: undefined; error: string; cancelled?: undefined }
  | { info?: undefined; error?: undefined; cancelled: true }

function stopped(guard: ResolveGuard): boolean {
  if (guard.signal?.aborted) return true
  return guard.isCurrent?.() === false
}

function torrentSource(result: Partial<Pick<SearchResult, 'magnetUri' | 'infoHash' | 'link'>>) {
  const magnet = result.magnetUri || (result.infoHash ? `magnet:?xt=urn:btih:${result.infoHash}` : '')
  const infoHash = result.infoHash || canonicalInfoHash(result.infoHash, magnet)
  return { infoHash, source: magnet || result.link || '' }
}

async function lookupMetadata(deps: ResolveDeps, infoHash: string, guard: ResolveGuard) {
  const call = guard.signal ? deps.metadata(infoHash, guard.signal) : deps.metadata(infoHash)
  return call.catch(() => null)
}

async function addTorrent(
  deps: ResolveDeps,
  source: string,
  guard: ResolveGuard,
  msgs: { fallbackFailed: string },
): Promise<AddOutcome> {
  const call = guard.signal ? deps.add(source, guard.signal) : deps.add(source)
  try {
    return { info: await call }
  } catch (e) {
    if (stopped(guard)) return { cancelled: true }
    return { error: (e as Error)?.message || msgs.fallbackFailed }
  }
}

function finishWith(info: TorrentInfo | null, msgs: { notYet: string }): ResolvedFiles {
  const files = info?.files ?? []
  return files.length > 0 ? { files } : { error: msgs.notYet }
}

/**
 * Resolves a torrent's file list for the download picker: metadata cache first
 * (instant when the torrent was played/downloaded before), then streamAdd —
 * also when the cache answers with no files.
 * A streamAdd failure keeps ITS message (fallbackFailed only when it has
 * none); an add that succeeds without files yields notYet. Never rejects.
 * Cancellation stops before streamAdd and never reports an error.
 */
export async function resolveTorrentFiles(
  result: Partial<Pick<SearchResult, 'magnetUri' | 'infoHash' | 'link'>>,
  deps: ResolveDeps,
  msgs: { notYet: string; fallbackFailed: string },
  guard: ResolveGuard = {},
): Promise<ResolvedFiles> {
  if (stopped(guard)) return CANCELLED
  const { infoHash, source } = torrentSource(result)
  let info = infoHash ? await lookupMetadata(deps, infoHash, guard) : null
  if (stopped(guard)) return CANCELLED
  // A cached entry without files (a health-probe-only row on older servers,
  // which browsers may keep for a day) is not metadata: resolve it.
  if (!info?.files?.length && source) {
    const added = await addTorrent(deps, source, guard, msgs)
    if (added.cancelled) return CANCELLED
    if (stopped(guard)) return CANCELLED
    if (added.error !== undefined) return { error: added.error }
    info = added.info
  }
  return finishWith(info, msgs)
}
