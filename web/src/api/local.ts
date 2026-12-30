import { videoCapsParam } from '../lib/videoCaps'
// Local files: mount browser (config `external.mounts`), whole-file cache,
// upload, promote, and the "pseudo info-hash" (`local-<b64>`) that lets a disk
// file pass as a torrent in PlayerModal. Extracted from client.ts (god-file, #417).
// The /api/local/* functions mirror the torrent ones (streamProbe, subtitlesAuto…):
// they detect the prefix and route here instead of /api/stream/*.
//
// This file remains the single entry point (`client.ts` does
// `export * from './local'`): it re-exports the sibling modules below so NO
// external import breaks. The shared base (pseudo-hash + "view as user") lives
// in ./local-base to avoid cycles with the siblings.
import { api, privately, withToken } from './http'
import { invalidateSWR, swrFetch } from '../lib/swrCache'
import { audioCapsParam } from '../lib/audioCaps'
import { isIOS } from './stream-browser'
import { streamSubtrackURL } from './stream-urls'
import type { TorrentInfo, StreamFile } from './stream-types'
import { buildLocalHash, parseLocalHash, appendViewAs, withViewAs, localQS } from './local-base'
import { localTransferStatus } from './local-transfer'

export * from './local-base'
export * from './local-promote'
export * from './local-audio'
export * from './local-cache'
export * from './local-transfer'
export * from './local-download'

// Cache of the URL resolved by localPlay (direct or HLS) — populated by
// synthesizeLocalInfo, read by the URL builders (streamFileURL etc.) so
// PlayerModal doesn't need to distinguish torrent from local.
type LocalPlayable = Pick<LocalPlaySource, 'url' | 'kind'>
const localPlayableURLCache = new Map<string, LocalPlayable>()

// synthesizeLocalInfo builds a "fake" TorrentInfo for local files.
// PlayerModal doesn't distinguish — it just reads the same fields (infoHash, name, files,
// totalSize, primaryFile). File index is always 0 (the local file itself).
export async function synthesizeLocalInfo(hash: string, isPrivate = false): Promise<TorrentInfo> {
  const loc = parseLocalHash(hash)
  if (!loc) throw new Error('invalid local hash')
  const isVideo = !/\.(mp3|flac|ogg|wav|m4a|aac|opus)$/i.test(loc.path)
  // Local video on iOS → force HLS (WebKit chokes on progressive MP4). Audio and
  // desktop stay on direct.
  const play = await localPlay(loc.mount, loc.path, isVideo && isIOS(), isPrivate)
  // The URL from localPlay starts with /api/... (no token); withToken adds it.
  localPlayableURLCache.set(hash, { url: play.url, kind: play.kind })
  const name = loc.path.split('/').pop() || loc.path
  const file: StreamFile = {
    index: 0,
    path: loc.path,
    size: 0,
    isVideo,
    downloaded: 0,
    progress: 1,
    priority: 'normal',
  }
  return {
    infoHash: hash,
    name,
    totalSize: 0,
    files: [file],
    peers: 0,
    seeders: 0,
    downRate: 0,
    upRate: 0,
    progress: 1,
    primaryFile: 0,
    localPlaybackKind: play.kind,
  }
}

// localStreamInfo is the poll-time refresh for a local file. Unlike
// synthesizeLocalInfo it does NOT re-run localPlay (ffprobe) every tick — it
// reuses the URL resolved on the first add and only hits the cheap
// transfer-status endpoint, mapping throughput onto the TorrentInfo the player
// already understands (ratePerSec→downRate, bytesRead/size→progress). Falls
// back to a full synthesize when the URL hasn't been resolved yet.
export async function localStreamInfo(hash: string, isPrivate = false): Promise<TorrentInfo> {
  const loc = parseLocalHash(hash)
  if (!loc) throw new Error('invalid local hash')
  if (!localPlayableURLCache.has(hash)) return synthesizeLocalInfo(hash, isPrivate)

  const st = await localTransferStatus(loc.mount, loc.path)
  const playable = localPlayableURLCache.get(hash)!
  const size = st?.size ?? 0
  const bytesRead = st?.bytesRead ?? 0
  const progress = size > 0 ? Math.min(1, bytesRead / size) : 1
  const name = loc.path.split('/').pop() || loc.path
  const file: StreamFile = {
    index: 0,
    path: loc.path,
    size,
    isVideo: !/\.(mp3|flac|ogg|wav|m4a|aac|opus)$/i.test(loc.path),
    downloaded: bytesRead,
    progress,
    priority: 'normal',
  }
  return {
    infoHash: hash,
    name,
    totalSize: size,
    files: [file],
    peers: 0,
    seeders: 0,
    downRate: st?.ratePerSec ?? 0,
    upRate: 0,
    progress,
    primaryFile: 0,
    stalled: st?.stalled ?? false,
    localPlaybackKind: playable.kind,
  }
}

// localResolvedURL returns the backend-selected cached URL with media
// credentials attached, or empty when the file has not been resolved yet.
// Direct playback uses it; an explicit fallback builds a fresh local HLS URL.
export function localResolvedURL(hash: string, tokenOverride?: string): string {
  const source = localPlayableURLCache.get(hash)
  return source ? withToken(source.url, tokenOverride) : ''
}

// localSubtrackBlobURL fetches a LOCAL embedded subtitle track as a WebVTT blob
// URL, retrying while the server reports 503 {code:"extracting"}. Extracting an
// embedded sub demuxes the whole container, so on a large rclone file the server
// does it in the background and 503s until ready — we poll instead of letting a
// <track src> fail. Returns '' when cancelled or on a hard (non-503) failure.
export async function localSubtrackBlobURL(
  hash: string, fileIdx: number, trackIdx: number, token: string,
  isCancelled: () => boolean,
): Promise<string> {
  const url = streamSubtrackURL(hash, fileIdx, trackIdx, token)
  for (let attempt = 0; attempt < 40 && !isCancelled(); attempt++) {
    let res: Response
    try {
      res = await fetch(url)
    } catch {
      return '' // network error — give up quietly
    }
    if (res.status === 200) {
      const text = await res.text()
      if (isCancelled()) return ''
      return URL.createObjectURL(new Blob([text], { type: 'text/vtt' }))
    }
    if (res.status !== 503) return '' // hard failure (e.g. image-based sub)
    await new Promise(r => setTimeout(r, 10000)) // still extracting → wait & retry
  }
  return ''
}

// ---- Local mount browser ----
// Browses filesystem mounts declared in config.yaml's `external.mounts`.
// Lets the player serve content already on disk (HD externo, NAS, etc.)
// without going through anacrolix. http.ServeFile handles HTTP Range for
// progressive playback; HEVC files still need browser support locally.

export type LocalMount = { name: string; path: string; userSubpath?: boolean; restricted?: boolean; freeBytes?: number; totalBytes?: number; cacheable?: boolean }

// ExternalMount is the full admin-side mount config (includes allowedUsers).
export type ExternalMount = {
  name: string
  path: string
  userSubpath?: boolean
  allowedUsers?: string[]
  // Explicit closed audience: with it, an empty allowedUsers frees nobody.
  restricted?: boolean
}

export const getMounts = async (): Promise<ExternalMount[]> => {
  const { data } = await api.get<ExternalMount[]>('/mounts')
  return data || []
}

export const updateMounts = async (mounts: ExternalMount[]): Promise<void> => {
  await api.put('/mounts', mounts)
  invalidateSWR('local:mounts')
}
export type LocalEntry = {
  name: string
  path: string       // relative to mount root
  isDir: boolean
  size: number
  modTime: string
  isPlayable: boolean
  childCount?: number // # of entries inside a directory (0/absent for files)
  locked?: boolean    // dir pinned (.keep) — "clean empty" never removes it
  incomplete?: boolean // download in progress (a .part file, or a dir holding one)
}

export const localMounts = (): Promise<LocalMount[]> =>
  swrFetch('local:mounts', async () => {
    const { data } = await api.get<LocalMount[]>('/local/mounts')
    return data || []
  }, 60_000)

export const localList = async (mount: string, path: string): Promise<LocalEntry[]> => {
  const params = appendViewAs(new URLSearchParams({ mount, path }))
  const { data } = await api.get<LocalEntry[]>(`/local/list?${params}`)
  return data || []
}

export const localDelete = async (mount: string, path: string): Promise<void> => {
  const params = appendViewAs(new URLSearchParams({ mount, path }))
  await api.delete(`/local/file?${params}`)
}

// localCleanEmptyDirs removes empty subdirectories under `path` (mount root when
// empty). Returns how many were deleted. Writable mount / admin only.
export const localCleanEmptyDirs = async (mount: string, path = ''): Promise<{ cleaned: number }> => {
  const params = appendViewAs(new URLSearchParams({ mount, path }))
  const { data } = await api.post<{ cleaned: number }>(`/local/clean-empty?${params}`)
  return data
}

// Duplicate detection: content-identical files (different names) under a folder.
export type DuplicateFile = { path: string; name: string; size: number; modTime: string }
export type DuplicateGroup = { hash: string; size: number; files: DuplicateFile[] }

// localDuplicates scans `path` (recursive) for files that look identical (size,
// start and end). Read-only. remote: the folder is on a mount where nothing can
// be deleted as a duplicate.
export const localDuplicates = async (mount: string, path = ''): Promise<{ groups: DuplicateGroup[]; remote: boolean }> => {
  const { data } = await api.get<{ groups: DuplicateGroup[]; remote?: boolean }>(`/local/duplicates?${localQS(mount, path)}`)
  return { groups: data.groups || [], remote: !!data.remote }
}

export type DuplicateRefusal = { path: string; reason: string }

// localDeleteDuplicate removes one duplicate file if the server finds it equal,
// byte by byte, to one of `keep`. It reads both whole, which takes minutes for
// large files; aborting cancels it. Writable mount / admin only. `unlisted`: files
// it deleted without being able to take their download off the list.
type DuplicateDeletion = { deletedPaths: string[]; refused: DuplicateRefusal[]; unlisted?: string[] }
export const localDeleteDuplicate = async (mount: string, path: string, keep: string[], signal?: AbortSignal): Promise<DuplicateDeletion> => {
  const { data } = await api.post<DuplicateDeletion>(
    withViewAs('/local/duplicates/delete'), { mount, paths: [path], keep }, { signal })
  return data
}

// localWalk recursively lists all files under a directory in a mount.
// Returns entries with paths relative to the mount root (same format as localList).
export const localWalk = async (
  mount: string,
  path: string,
  mediaOnly = false,
): Promise<{ entries: LocalEntry[]; total: number }> => {
  const params = appendViewAs(new URLSearchParams({ mount, path, media_only: mediaOnly ? '1' : '0' }))
  const { data } = await api.get<{ entries: LocalEntry[]; total: number }>(`/local/walk?${params}`)
  // Go nil slice → JSON null; callers do r.entries.filter(...) → guard both fields.
  return { entries: data?.entries ?? [], total: data?.total ?? 0 }
}

// localMove moves a file or directory from one mount to another (admin only).
// dstPath is the target directory; the source name is preserved. The move runs
// asynchronously server-side (202): it returns a jobId tracked by the global
// Transfers dock; the file lands once the job finishes.
export const localMove = async (
  srcMount: string,
  srcPath: string,
  dstMount: string,
  dstPath: string,
): Promise<{ moved?: string; jobId?: string; async?: boolean }> => {
  const { data } = await api.post(withViewAs('/local/move'), { srcMount, srcPath, dstMount, dstPath })
  return data ?? {}
}

// localRename renames a file/folder in place (new bare name, no path separators).
export const localRename = async (
  mount: string,
  path: string,
  newName: string,
): Promise<{ renamed: string; relinked: number }> => {
  const { data } = await api.post<{ renamed: string; relinked: number }>(
    withViewAs('/local/rename'),
    { mount, path, newName },
  )
  return data
}

// localMkdir creates a new subdirectory inside a writable mount.
export const localMkdir = async (
  mount: string,
  parentPath: string,
  name: string,
): Promise<{ created: string; path: string }> => {
  const { data } = await api.post<{ created: string; path: string }>(
    withViewAs('/local/mkdir'),
    { mount, parentPath, name },
  )
  return data
}

// localWriteText creates or atomically saves a UTF-8 text/markdown/code file.
export const localWriteText = async (
  mount: string,
  path: string,
  content: string,
  opts?: { createOnly?: boolean; expectedModTime?: string },
): Promise<{ path: string; size: number; modTime: string }> => {
  const { data } = await api.put<{ path: string; size: number; modTime: string }>(
    withViewAs('/local/text'),
    { mount, path, content, ...opts },
  )
  return data
}

// localSetFolderLock pins/unpins a folder so "clean empty" keeps it (.keep marker).
export const localSetFolderLock = async (mount: string, path: string, locked: boolean): Promise<void> => {
  await api.post(withViewAs('/local/lock'), { mount, path, locked })
}

// Direct file URL with auth token in query string (http.ServeFile handles Range
// natively; <video src> can hit this directly).
export const localFileURL = (mount: string, path: string): string => {
  const params = appendViewAs(new URLSearchParams({ mount, path }))
  return withToken(`/api/local/file?${params}`)
}

// Export the original file, even if the player resolved it to an HLS playlist.
// localFileURL already carries mount, path, view-as and media credentials.
export const localExportURL = (mount: string, path: string): string =>
  localFileURL(mount, path) + '&download=1'

export function playerExportURL(hash: string, streamURL: string): string {
  const loc = parseLocalHash(hash)
  return loc ? localExportURL(loc.mount, loc.path) : streamURL
}

// Formats browsers can play natively without transcoding.
const NATIVE_VIDEO_EXTS = new Set(['.mp4', '.m4v', '.webm', '.mov'])

// localTranscodeURL returns a server-side transcode URL for formats browsers
// can't decode natively (MKV, AVI, WMV, etc.).
export const localTranscodeURL = (mount: string, path: string): string => {
  const params = appendViewAs(new URLSearchParams({ mount, path }))
  return withToken(`/api/local/transcode?${params}`)
}

// localVideoURL returns the best URL to play a local file: direct for
// native formats, transcoded for everything else.
export const localVideoURL = (mount: string, path: string): string => {
  const ext = path.slice(path.lastIndexOf('.')).toLowerCase()
  return NATIVE_VIDEO_EXTS.has(ext) ? localFileURL(mount, path) : localTranscodeURL(mount, path)
}

// localThumbURL returns a JPEG preview for a local video, image or HEIC file
// (204 server-side for unsupported / undecodable files; <img> onError falls back
// to the generic icon). Optional width maps to backend cache buckets (160/320/640/1600).
export const localThumbURL = (mount: string, path: string, width?: 160 | 320 | 640 | 1600): string => {
  const params = appendViewAs(new URLSearchParams({ mount, path }))
  if (width) params.set('w', String(width))
  return withToken(`/api/local/thumb?${params}`)
}

// LocalPlaySource describes how the frontend should load a local file. The
// backend probes the file (ffprobe) and either tells us to direct-play it
// (browser-compatible container + codecs) or to load an HLS playlist that the
// transcode pipeline produces on demand. Mirrors the torrent-side decision so
// the player can stay codec-agnostic — it just sets <video src> to `url`.
export type LocalPlaySource = {
  kind: 'direct' | 'hls'
  url: string         // ready to drop into <video src>, token already appended
  reason?: string     // when kind=hls, why (e.g. "container=matroska", "vcodec=hevc")
  vcodec?: string
  acodec?: string
  container?: string
}

// localPlay asks the server how to play a local file. The URL it returns is
// ready to use — it already carries `?token=` so it works in <video src>
// without the JS axios interceptor (which can't set headers on the element).
export const localPlay = async (mount: string, path: string, forceHLS = false, isPrivate = false): Promise<LocalPlaySource> => {
  const sp = new URLSearchParams({ mount, path })
  // Tell the server which non-universal audio codecs this browser can play
  // inline, so it transcodes (audio-only HLS) the ones it can't — Safari can't
  // do FLAC/OGG/Opus. Harmless on video files (the server ignores it there).
  const videoCaps = videoCapsParam()
  if (videoCaps) sp.set('caps', videoCaps)
  const caps = audioCapsParam()
  if (caps) sp.set('acaps', caps)
  // forceHLS: local video on iOS/Safari. WebKit chokes on progressive MP4 over HTTP,
  // so local video goes through HLS (remux, no re-encode to H264) — the SAME reliable
  // path as torrent. Without this iOS loaded the <video src=mp4> and stalled at rs2.
  if (forceHLS) sp.set('transcode', 'hls')
  const params = appendViewAs(sp)
  const { data } = await api.get<LocalPlaySource>(`/local/play?${params}`, privately(isPrivate))
  // The backend builds data.url (direct file or HLS playlist) without the
  // ?user= override; re-append it so the <video> request re-scopes correctly.
  return { ...data, url: withViewAs(data.url) }
}

// localPlayBatch resolves direct-vs-HLS + the URL for MANY local files in ONE
// call (POST /api/local/play/batch) and PRE-WARMS localPlayableURLCache — exactly
// as synthesizeLocalInfo does per file. Callers send only the next few files: each
// one is an ffprobe, slow on a remote mount. A warmed track's play/auto-advance
// is instant (cache hit via localStreamInfo, which skips
// synthesizeLocalInfo when the URL is already cached). forceHLS mirrors
// synthesizeLocalInfo's iOS choice so the pre-warmed video URL matches the real
// play (audio ignores it server-side). Best-effort: per-file errors are ignored
// (that track just falls back to the normal resolve path on play), and so is an
// answer given without a finished probe: it would stick for the real play.
export async function localPlayBatch(mount: string, paths: string[]): Promise<void> {
  if (paths.length === 0) return
  const { data } = await api.post<{ items: { path: string; kind?: 'direct' | 'hls'; url?: string; reason?: string; error?: string }[] }>(
    withViewAs('/local/play/batch'),
    { mount, paths, forceHLS: isIOS(), caps: videoCapsParam() || undefined },
  )
  for (const it of data.items ?? []) {
    if (it.url && it.kind && !it.error && !it.reason?.startsWith('probe_')) {
      localPlayableURLCache.set(buildLocalHash(mount, it.path), { url: withViewAs(it.url), kind: it.kind })
    }
  }
}
