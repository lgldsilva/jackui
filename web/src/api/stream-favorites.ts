// Favorites, folders and torrent import. Extracted from stream.ts (R3 follow-up).
import { api } from './http'
import { BATCH_CAPS, runChunked } from '../lib/batchChunk'
import type { FavoriteFolder, ImportResult, StreamFavorite } from './stream-types'

const emptyFavBatch: FavoriteBatchResult = { affected: 0, total: 0, failed: [] }
const mergeFavBatch = (a: FavoriteBatchResult, b: FavoriteBatchResult): FavoriteBatchResult => ({
  affected: a.affected + b.affected,
  total: a.total + b.total,
  failed: [...a.failed, ...b.failed],
  ...(a.folderKept || b.folderKept ? { folderKept: true } : {}),
})

export const favoritesList = async (includeHidden = false): Promise<StreamFavorite[]> => {
  const { data } = await api.get<StreamFavorite[]>(`/stream/favorites${includeHidden ? '?includeHidden=1' : ''}`)
  return data
}

export type FavoriteAddRequest = {
  name: string
  infoHash: string
  magnet: string
  reason: 'manual' | 'auto-5min'
  /** The torrent's category ("Movies/HD"): a new favorite is filed under it. */
  category?: string
  /** Explicit pick, instead of the category's folder. A null id is the root. */
  folder?: { id: number | null }
}

/** folderKept: the explicit folder was not applied; the favorite stayed where it was. */
/** name: how it was stored; another torrent may already have the one asked for. */
type FavoriteAdded = { folderKept?: boolean; name?: string }

export const favoriteAdd = async (req: FavoriteAddRequest): Promise<FavoriteAdded> => {
  const { data } = await api.post<FavoriteAdded>('/stream/favorite', req)
  return data
}

/** infoHash: the favorites of that torrent, whatever they are called; with
 * single, only the one called name, if it still is of that torrent. */
export const favoriteRemove = async (name: string, infoHash?: string, single = false): Promise<void> => {
  await api.delete(`/stream/favorite/${encodeURIComponent(name)}`, { params: { infoHash: infoHash || undefined, single: single && infoHash ? 1 : undefined } })
}

/** Result of favorites batch remove/folder (Perf #9). */
export type FavoriteBatchResult = {
  affected: number
  total: number
  failed: string[]
  /** Folder moves only: some favorite kept its current folder. */
  folderKept?: boolean
}

/** The torrent each name was of when listed: the server refuses (failed) one that
 * passed to another torrent since. */
export type FavoriteHashes = Record<string, string>

const hashesFor = (names: string[], hashes?: FavoriteHashes) => {
  const known = names.filter(n => hashes && Object.hasOwn(hashes, n) && hashes[n]).map(n => [n, hashes![n]])
  return known.length > 0 ? { hashes: Object.fromEntries(known) as FavoriteHashes } : {}
}

/** Remove many favorites in ONE call (Perf #9 — no N DELETE /stream/favorite/:name). */
export const favoriteRemoveBatch = async (names: string[], hashes?: FavoriteHashes): Promise<FavoriteBatchResult> =>
  runChunked(names, BATCH_CAPS.favorites, async chunk => {
    const { data } = await api.post<FavoriteBatchResult>('/stream/favorites/batch/remove', { names: chunk, ...hashesFor(chunk, hashes) })
    return data
  }, mergeFavBatch, emptyFavBatch)

export const streamImport = async (
  payload: { magnet?: string; torrentB64?: string; name?: string; folderId?: number | null },
): Promise<ImportResult> => {
  const { data } = await api.post<ImportResult>('/stream/import', payload)
  return data
}

/** Import a .torrent file into favorites as a multipart upload: the server
 *  bounds it like /stream/add-file (64 MiB), well past what base64 inside the
 *  2 MiB JSON body cap could carry. */
export const streamImportFile = async (file: File, folderId: number | null): Promise<ImportResult> => {
  const fd = new FormData()
  fd.append('file', file)
  if (folderId != null) fd.append('folderId', String(folderId))
  const { data } = await api.post<ImportResult>('/stream/import', fd, {
    headers: { 'Content-Type': 'multipart/form-data' }
  })
  return data
}

export const folderList = async (includeHidden = false): Promise<FavoriteFolder[]> => {
  const { data } = await api.get<FavoriteFolder[]>(`/stream/favorites/folders${includeHidden ? '?includeHidden=1' : ''}`)
  return data || []
}

export const folderCreate = async (name: string, parentId: number | null = null, hidden = false): Promise<FavoriteFolder> => {
  const { data } = await api.post<FavoriteFolder>('/stream/favorites/folders', { name, parentId, hidden })
  return data
}

export const folderSetHidden = async (id: number, hidden: boolean): Promise<void> => {
  await api.patch(`/stream/favorites/folders/${id}`, { hidden })
}

export const folderRename = async (id: number, name: string): Promise<void> => {
  await api.patch(`/stream/favorites/folders/${id}`, { name })
}

export const folderMove = async (id: number, newParentID: number | null): Promise<void> => {
  await api.patch(`/stream/favorites/folders/${id}`, newParentID === null
    ? { parentToRoot: true }
    : { parentId: newParentID })
}

export const folderDelete = async (id: number): Promise<void> => {
  await api.delete(`/stream/favorites/folders/${id}`)
}

export const favoriteSetFolder = async (name: string, folderID: number | null, infoHash?: string): Promise<void> => {
  const expected = infoHash ? { infoHash } : {}
  await api.patch(`/stream/favorite/${encodeURIComponent(name)}/folder`, folderID === null
    ? { toRoot: true, ...expected }
    : { folderId: folderID, ...expected })
}

/** Move many favorites into a folder (or root) in ONE call (Perf #9). */
export const favoriteSetFolderBatch = async (
  names: string[],
  folderID: number | null,
  hashes?: FavoriteHashes,
): Promise<FavoriteBatchResult> =>
  runChunked(names, BATCH_CAPS.favorites, async chunk => {
    const body = folderID === null
      ? { names: chunk, toRoot: true as const }
      : { names: chunk, folderId: folderID }
    const { data } = await api.post<FavoriteBatchResult>('/stream/favorites/batch/folder', { ...body, ...hashesFor(chunk, hashes) })
    return data
  }, mergeFavBatch, emptyFavBatch)
