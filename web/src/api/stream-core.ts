// Streaming core: add, metadata, info, drop, queue. Extracted from stream.ts (R3).
import { api, privately } from './http'
import { BATCH_CAPS, runChunked } from '../lib/batchChunk'
import { extractBtihFromMagnet } from '../lib/magnet'
import { downloadCreate, WHOLE_TORRENT_FILE_INDEX, type DownloadEntry } from './downloads'
import {
  isLocalHash,
  localStreamInfo,
  synthesizeLocalInfo,
} from './local'
import type { TorrentInfo } from './stream-types'
import type { AudioMeta } from './local-audio'

const metadataPeekCache = new Map<string, TorrentInfo | null>()

export const streamMetadata = async (hash: string, isPrivate = false, signal?: AbortSignal): Promise<TorrentInfo | null> => {
  if (signal?.aborted) return null
  if (isLocalHash(hash)) return synthesizeLocalInfo(hash, isPrivate).catch(() => null)
  const cached = metadataPeekCache.get(hash)
  if (cached !== undefined) return cached
  try {
    const config = { validateStatus: () => true, ...(signal ? { signal } : {}) }
    const { data, status } = await api.get<TorrentInfo>(`/stream/metadata/${hash}`, config)
    if (signal?.aborted) return null
    const result = status === 200 ? data : null
    metadataPeekCache.set(hash, result)
    return result
  } catch {
    if (signal?.aborted) return null
    metadataPeekCache.set(hash, null)
    return null
  }
}

export const streamMetadataBatch = async (hashes: readonly string[]): Promise<Record<string, TorrentInfo | null>> => {
  const torrent = [...new Set(hashes.filter(h => h && !isLocalHash(h)))]
  const postChunk = async (chunk: string[]): Promise<Record<string, TorrentInfo | null>> => {
    const { data } = await api.post<{ results?: Record<string, TorrentInfo> }>('/stream/metadata/batch', { hashes: chunk })
    const out: Record<string, TorrentInfo | null> = {}
    for (const h of chunk) {
      const hit = data.results?.[h]
      const info = hit?.files?.length ? hit : null
      out[h] = info
      metadataPeekCache.set(h, info)
    }
    return out
  }
  // The server loads every cached files-blob for the batch at once and
  // re-serializes the whole answer, so an unbounded playlist (hundreds of
  // season-pack rows) turned one peek into a large allocation spike. Chunks
  // bound the per-request live set; results still merge into one map.
  return runChunked(torrent, BATCH_CAPS.metadata, postChunk, (a, b) => ({ ...a, ...b }), {})
}

export const resolveTorrentInfo = async (magnet: string, infoHash?: string): Promise<TorrentInfo> => {
  if (infoHash && isLocalHash(infoHash)) return synthesizeLocalInfo(infoHash)
  if (infoHash) {
    const cached = await streamMetadata(infoHash)
    if (cached?.files?.length) return cached
  }
  return streamAdd(magnet, undefined, infoHash)
}

export const queueAllTorrentFiles = async (
  info: TorrentInfo, magnet: string, name: string, tracker?: string, category?: string,
): Promise<DownloadEntry> =>
  downloadCreate({
    infoHash: info.infoHash, fileIndex: WHOLE_TORRENT_FILE_INDEX, magnet, name,
    filePath: '', fileSize: info.totalSize, tracker, category,
  })

const HEX40 = /^[0-9a-f]{40}$/i

/**
 * `infoHash` (optional) lets the server retry with a bare-hash magnet when a
 * .torrent URL can't be fetched — e.g. a favorite saved on another node keeps
 * that node's Jackett link. Only a 40-hex value is sent.
 */
export const streamAdd = async (magnet: string, kind?: 'audio' | 'video', infoHash?: string, isPrivate = false, signal?: AbortSignal): Promise<TorrentInfo> => {
  // extractBtihFromMagnet keeps the raw btih segment (incl. a `local-…`
  // pseudo-hash); extractInfoHashFromMagnet normalises to hex40 only, so the old
  // second check could never see a local hash — it was dead code.
  const rawBtih = extractBtihFromMagnet(magnet)
  if (rawBtih && isLocalHash(rawBtih)) return synthesizeLocalInfo(rawBtih, isPrivate)
  const body: { magnet: string; kind?: string; infoHash?: string } = { magnet }
  if (kind) body.kind = kind
  if (infoHash && HEX40.test(infoHash)) body.infoHash = infoHash
  const base = privately(isPrivate)
  const config = signal ? { ...(base ?? {}), signal } : base
  const { data } = await api.post<TorrentInfo>('/stream/add', body, config)
  return data
}

export const streamAddTorrentFile = async (file: File, isPrivate = false): Promise<TorrentInfo> => {
  const fd = new FormData()
  fd.append('file', file)
  const { data } = await api.post<TorrentInfo>('/stream/add-file', fd, {
    headers: { 'Content-Type': 'multipart/form-data', ...privately(isPrivate)?.headers },
  })
  return data
}

export const streamInfo = async (hash: string, isPrivate = false): Promise<TorrentInfo> => {
  if (isLocalHash(hash)) return localStreamInfo(hash, isPrivate)
  const { data } = await api.get<TorrentInfo>(`/stream/info/${hash}`)
  return data
}

/** Admin-only (global mutation): the server answers 403 for non-admins. */
export const streamDrop = async (hash: string): Promise<void> => {
  await api.delete(`/stream/${hash}`)
}

/** Perf #7: drop many torrents (+ HLS) in one POST instead of N DELETE /stream/:hash.
 *  Admin-only (global mutation): the server answers 403 for non-admins. */
export type StreamDropBatchResult = {
  dropped: number
  total: number
  failed?: string[]
}
/** removed: their downloads were just removed; the server leaves alone the rows
 * that stayed and a torrent they still use. */
export const streamDropBatch = async (hashes: string[], removed = false): Promise<StreamDropBatchResult> =>
  runChunked(hashes, BATCH_CAPS.streamDrop, async chunk => {
    const { data } = await api.post<StreamDropBatchResult>('/stream/drop/batch', removed ? { hashes: chunk, removed } : { hashes: chunk })
    return data
  }, (a, b) => ({
    dropped: a.dropped + b.dropped,
    total: a.total + b.total,
    failed: [...(a.failed ?? []), ...(b.failed ?? [])],
  }), { dropped: 0, total: 0, failed: [] })

export const streamAudioMeta = async (hash: string, fileIdx: number): Promise<AudioMeta> => {
  const { data } = await api.get<AudioMeta>(`/stream/audio/meta/${hash}/${fileIdx}`)
  return data
}
