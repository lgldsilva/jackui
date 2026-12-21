// Flat individual-files view model: one row per FILE. Two sources feed it —
// the /api/downloads/manager/files listing (adapted here, joined back onto
// the legacy rows for scope classification) and, when that endpoint is
// unsupported or empty, the classic grouped queue flattened locally with the
// same live metadata. IDs follow the API's stable scheme so a poll, a filter
// change and a mode switch all keep selection and scroll anchored.

import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import { WHOLE_TORRENT_FILE_INDEX } from '../../../api/downloads'
import type { Publication, PublicationPack, PublicationDestination } from '../../../api/publication'
import { hashOfAsset } from '../../../lib/drivePublications'
import { packKey } from '../../../lib/drivePacks'
import { queue, type Content, type Row, type Scope } from './queue'
import { fileEta } from './rates'
import type { ManagerFile } from './filesApi'

export type { ManagerFile }

export type FileKind = 'local' | 'stream' | 'drive'

/** Operation scope of the row's PARENT — group-level operations are explicit
 * and deduped (fileJobs.ts); a child never silently affects its torrent. */
export type ParentScope = 'file' | 'torrent' | 'pack'

export type FileRow = {
  id: string
  kind: FileKind
  name: string
  /** Torrent folder / pack folder the file belongs to (display only). */
  parentName: string
  sourcePath?: string
  hash: string
  state: string
  size: number
  /** 0..100 */
  progress: number
  downloaded?: number
  fileIndex?: number
  downloadId?: number
  publicationId?: string
  accountId?: string
  logicalId?: string
  parent: ParentScope
  completedAt?: string
  /** ORIGINAL API status (pre-normalization): the tab cut needs it — a
   * completed file whose live torrent is paused normalizes to 'paused' but
   * still belongs to the completed tab (classic semantics). */
  origin?: string
  /** Legacy parent row — powers Details, commands and priority. */
  files: DownloadEntry[]
  live?: TorrentInfo
  pack?: PublicationPack
  pub?: Publication
  nodes?: string[]
  seedNode?: string
  risk?: boolean
  /** Merged view fields (useManagerFiles): estimated rate, ETA seconds,
   * predicted finish epoch, torrent-scoped up/down. */
  rate?: number
  eta?: number
  predictedAt?: number
  down?: number
  up?: number
}

const DRIVE_DONE = new Set(['remote_verified', 'verified', 'complete', 'completed'])
const DRIVE_ACTIVE = new Set(['publishing', 'uploading', 'pending', 'running', 'active']) // queued stays queued

/** Normalizes API statuses into the manager's filter vocabulary. */
export function normalizeState(status: string): string {
  switch (status) {
    case 'active': return 'downloading'
    case 'complete': return 'completed'
    case 'remote_verified':
    case 'verified': return 'completed'
    case 'publishing': return 'uploading'
    case 'staged':
    case 'remote_created': return 'queued' // Drive intent created, not transferring yet
    case 'cancelled': return 'failed'
    default:
      if (DRIVE_DONE.has(status)) return 'completed'
      if (DRIVE_ACTIVE.has(status)) return 'uploading'
      return status
  }
}

function baseName(path: string): string {
  const norm = path.replaceAll('\\', '/')
  const cut = norm.lastIndexOf('/')
  return cut === -1 || cut === norm.length - 1 ? norm : norm.slice(cut + 1)
}

function clampPercent(pct: number): number {
  return Math.max(0, Math.min(100, pct))
}

/** queue.ts:51 parity: a COMPLETED local file mirrors the live swarm state
 * (paused/seeding) so pause/resume semantics keep working. */
const liveSwarmState = (d: { status: string }, live: TorrentInfo | undefined): string => {
  const liveState = live?.status
  return d.status === 'completed' && (liveState === 'seeding' || liveState === 'paused') ? liveState : d.status
}

function childState(state: string, progress: number) {
  return state === 'downloading' && progress >= 1 ? 'completed' : state
}

function completionDate(d: DownloadEntry) {
  return d.status === 'completed' ? d.completedAt ?? undefined : undefined
}

function localChildRow(d: DownloadEntry, live: TorrentInfo | undefined, idx: number, file: TorrentInfo['files'][number], torrentName: string): FileRow {
  return {
    id: `local:${d.id}:${idx}`, kind: 'local', name: baseName(file.path), parentName: torrentName || d.name,
    hash: d.infoHash, state: childState(liveSwarmState(d, live), file.progress), size: file.size, progress: clampPercent(file.progress * 100),
    sourcePath: file.path, completedAt: completionDate(d),
    downloaded: file.downloaded, fileIndex: idx, downloadId: d.id, parent: 'torrent', files: [d], live,
    risk: undefined,
  }
}

function localRowFromFile(d: DownloadEntry, live: TorrentInfo | undefined, parent: ParentScope): FileRow {
  // Legacy rows store the full path for single-file downloads: prefer its
  // basename, falling back safely to the stored name.
  const name = (d.filePath ? baseName(d.filePath) : '') || d.name
  return {
    id: d.fileIndex >= 0 ? `local:${d.id}:${d.fileIndex}` : `local:${d.id}`, kind: 'local', name,
    parentName: d.name, hash: d.infoHash, state: d.status, size: d.fileSize, progress: clampPercent(d.progress * 100),
    sourcePath: d.filePath, completedAt: completionDate(d),
    downloaded: d.bytesDownloaded, fileIndex: d.fileIndex >= 0 ? d.fileIndex : undefined, downloadId: d.id,
    parent, files: [d], live,
  }
}

function streamRow(t: TorrentInfo, file?: TorrentInfo['files'][number]): FileRow {
  const idx = file?.index
  return {
    id: idx === undefined ? `stream:${t.infoHash}` : `stream:${t.infoHash}:${idx}`, kind: 'stream',
    name: file ? baseName(file.path) : t.name, parentName: t.name, sourcePath: file?.path, hash: t.infoHash,
    state: childState(t.status ?? (t.progress >= 1 ? 'complete' : 'downloading'), file?.progress ?? t.progress), size: file?.size ?? t.totalSize,
    progress: clampPercent((file?.progress ?? t.progress) * 100), downloaded: file?.downloaded,
    fileIndex: idx, parent: 'torrent', files: [], live: t,
  }
}

function driveRowFromPack(pack: PublicationPack, state: string, live?: TorrentInfo): FileRow {
  return {
    id: `drive:pack:${packKey(pack)}`, kind: 'drive', name: pack.folder, parentName: pack.folder,
    hash: pack.infoHash, state, size: pack.totalBytes,
    progress: clampPercent(pack.totalBytes ? pack.verifiedBytes / pack.totalBytes * 100 : 0),
    parent: 'pack', files: [], pack, live, nodes: pack.nodes, accountId: pack.accountId, logicalId: pack.logicalId,
  }
}

export function driveRowFromPub(pub: Publication): FileRow {
  const state = normalizeState(pub.state)
  const done = state === 'completed'
  const rate = state === 'uploading' ? pub.rateBps : undefined
  // A standalone publication carries its OWN transfer state (never the pack
  // aggregate): percent and bytes from progressBytes, the intent's rateBps as
  // UPLOAD traffic on `up`/`rate` (never `down`) and an ETA from the same
  // fileEta rule the compact list uses — only while actively uploading.
  const downloaded = pub.progressBytes
  const transferred = pub.contentSize > 0 ? (downloaded ?? 0) / pub.contentSize * 100 : 0
  const progress = done ? 100 : clampPercent(transferred)
  // Real semantic state: failed/staged/queued/verifying never get an ETA,
  // even with a stale rateBps.
  const eta = done ? undefined
    : fileEta({ size: pub.contentSize, downloaded, state }, rate, Date.now())
  return {
    id: `drive:${pub.id}`, kind: 'drive', name: pub.name || pub.assetId, parentName: pub.name || pub.assetId,
    hash: pub.assetId?.startsWith('torrent:') ? pub.assetId.split(':')[1] ?? '' : '', state,
    size: pub.contentSize, progress, downloaded, up: rate, rate,
    eta: eta?.eta, predictedAt: eta?.predictedAt, parent: 'pack', files: [], pub,
    nodes: pub.nodeId ? [pub.nodeId] : undefined, publicationId: pub.id,
  }
}


/** Flattens the classic grouped queue rows into individual file rows —
 * the legacy fallback. Whole torrents expand through LIVE metadata; inactive
 * whole torrents and fileless swarms keep a single row (the API's fallback
 * item semantics). Archived/hidden exclusion is inherited from queue(). */

function flatLocalRow(d: DownloadEntry, r: Row, tab: string, whole: boolean): FileRow {
  return { ...localRowFromFile(d, r.live, whole ? 'torrent' : 'file'),
    // Archived cuts first; otherwise a completed file mirrors ONLY the
    // specific live overlay (liveSwarmState) — in a mixed group
    // [downloading, completed] the completed child keeps 'completed'.
    state: tab === 'archived' ? 'archived' : liveSwarmState(d, r.live), risk: r.risk }
}

function flatDriveRow(r: Row, tab: string): FileRow | undefined {
  if (r.pack) return { ...driveRowFromPack(r.pack, tab === 'archived' ? 'archived' : r.state, r.live), seedNode: r.seedNode, risk: r.risk }
  if (r.pub) {
    const flat = { ...driveRowFromPub(r.pub), state: tab === 'archived' ? 'archived' : r.state, seedNode: r.seedNode, risk: r.risk }
    if (tab === 'archived') { flat.eta = undefined; flat.predictedAt = undefined } // arquivado não transfere
    return flat
  }
  return undefined
}

function flatStreamRows(r: Row): FileRow[] {
  const files = r.live?.files
  if (!r.live) return []
  if (files?.length) return files.map(f => ({ ...streamRow(r.live as TorrentInfo, f), risk: r.risk }))
  return [{ ...streamRow(r.live), risk: r.risk }]
}

// Only disambiguate siblings. Keep absolute storage paths out of the UI.
function distinguishNames(files: FileRow[]) {
  const seen = new Set<string>()
  const duplicates = new Set<string>()
  for (const file of files) {
    if (seen.has(file.name)) duplicates.add(file.name)
    seen.add(file.name)
  }
  for (const file of files) {
    if (!duplicates.has(file.name)) continue
    const path = file.sourcePath?.replaceAll('\\', '/')
    file.name = path && !/^(?:[a-z]:)?\//i.test(path) && path !== file.name
      ? path : `${file.name} (#${file.fileIndex ?? file.downloadId})`
  }
}

export function flattenQueue(rows: readonly Row[], tab: string): FileRow[] {
  const out: FileRow[] = []
  for (const r of rows) {
    const drive = flatDriveRow(r, tab)
    if (drive) { out.push(drive); continue }
    const start = out.length
    if (!r.files.length) out.push(...flatStreamRows(r))
    const liveFiles = r.live?.files
    for (const d of r.files) {
      const whole = d.fileIndex === undefined || d.fileIndex === -2
      if (whole && liveFiles?.length) {
        const name = r.live?.name || d.name
        liveFiles.forEach(f => out.push({ ...localChildRow(d, r.live, f.index, f, name), risk: r.risk }))
      } else out.push(flatLocalRow(d, r, tab, whole))
    }
    distinguishNames(out.slice(start))
  }
  return out
}

/** Adapts one API page. Each local item is joined back onto the legacy
 * download row by id to learn its selection scope (whole torrent vs file);
 * an item with no resolvable parent row is treated as torrent-scoped — the
 * safe default that never silently file-pauses a whole torrent. Drive items
 * match packs by infoHash + accountId + logicalId (same-hash pack matching). */
function adaptDriveItem(
  it: ManagerFile, live: TorrentInfo | undefined,
  drive: { items: readonly Publication[]; packs: readonly PublicationPack[] },
  destinations: readonly PublicationDestination[] = [],
): FileRow {
  // API-FIRST overlay shared by ALL three paths (pack, standalone pub, orphan):
  // id/size/name/state come from the API item; progress from verified state or
  // the intent's own progressBytes — never the pack aggregate.
  const state = normalizeState(it.status)
  let progress = 100
  if (state !== 'completed') {
    progress = it.progressBytes !== undefined && it.size > 0 ? 100 * it.progressBytes / it.size : 100 * (it.progress ?? 0)
  }
  progress = clampPercent(progress)
  const base: FileRow = {
    id: it.id, kind: 'drive', name: it.name, parentName: it.name, hash: it.infoHash, state,
    origin: it.status, size: it.size, progress, downloaded: it.progressBytes ?? it.downloaded, rate: it.rateBps,
    parent: 'pack', files: [], completedAt: it.completedAt, publicationId: it.publicationId,
    accountId: it.accountId, logicalId: it.logicalId, live,
  }
  // queue.ts:103 parity: the seed node comes from the REAL destination
  // matching account+logical id — for packs AND standalone publications.
  const seedNode = destinations.find(d => d.accountId === it.accountId && d.logicalId === it.logicalId)?.seedNode
  const pack = drive.packs.find(p => p.accountId === it.accountId && p.logicalId === it.logicalId && p.infoHash.toLowerCase() === it.infoHash.toLowerCase())
  if (pack) return { ...base, parentName: pack.folder, pack, nodes: pack.nodes, seedNode }
  const pub = drive.items.find(p => p.id === it.publicationId)
  if (pub) return { ...base, parentName: pub.name || it.name, pub, nodes: pub.nodeId ? [pub.nodeId] : undefined, seedNode }
  return base
}

function adaptStreamItem(it: ManagerFile, live: TorrentInfo | undefined): FileRow {
  // API-FIRST per episode: /stream/active normally carries NO live.files, so
  // name/size/downloaded/progress/fileIndex/status ALWAYS come from the
  // listing item — the row stays visible and searchable. `live` is attached
  // only as the shared parent (grouping, details, actions), never as a field
  // source; without it the row still renders from the API alone.
  return {
    id: it.id, kind: 'stream', name: it.name, parentName: live?.name ?? it.name,
    hash: it.infoHash, state: normalizeState(it.status), origin: it.status, size: it.size,
    progress: clampPercent((it.progress ?? 0) * 100), downloaded: it.downloaded,
    fileIndex: it.fileIndex, parent: 'torrent', files: [], live,
  }
}

function adaptLocalItem(it: ManagerFile, parent: DownloadEntry | undefined, live: TorrentInfo | undefined): FileRow {
  const parentScope: ParentScope = parent?.fileIndex === undefined || parent.fileIndex === -2 ? 'torrent' : 'file'
  if (!parent) {
    return {
      id: it.id, kind: 'local', name: it.name, parentName: it.name, hash: it.infoHash,
      state: liveSwarmState({ status: normalizeState(it.status) }, live), origin: it.status,
      size: it.size, progress: clampPercent((it.progress ?? 0) * 100), downloaded: it.downloaded, fileIndex: it.fileIndex,
      downloadId: it.downloadId, parent: 'torrent', files: [], live, completedAt: it.completedAt,
    }
  }
  const file = parentScope === 'file' || it.fileIndex === undefined ? undefined
    : live?.files?.find(f => f.index === it.fileIndex)
  return {
    // completed + live paused/seeding shows the swarm state; individual
    // progress is preserved (file progress preferred, then API intent).
    ...localRowFromFile(parent, live, parentScope), id: it.id, name: it.name, size: it.size,
    state: liveSwarmState({ status: normalizeState(it.status) }, live), origin: it.status,
    progress: clampPercent(((file?.progress ?? it.progress ?? 0)) * 100), downloaded: file?.downloaded ?? it.downloaded,
    fileIndex: it.fileIndex, completedAt: it.completedAt, live,
  }
}

export function adaptManagerFiles(
  items: readonly ManagerFile[],
  legacyRows: readonly DownloadEntry[],
  liveTorrents: readonly TorrentInfo[],
  drive: { items: readonly Publication[]; packs: readonly PublicationPack[] },
  // _destinations kept in the signature for API stability (seed-node lookup
  // moved to the Drive destination resolver); intentionally unused.
  _destinations?: readonly PublicationDestination[],
): FileRow[] {
  const byDownloadId = new Map(legacyRows.map(d => [d.id, d]))
  const byHash = new Map(liveTorrents.map(t => [t.infoHash.toLowerCase(), t]))
  const out: FileRow[] = []
  for (const it of items) {
    const live = byHash.get(it.infoHash.toLowerCase())
    if (it.kind === 'drive') {
      out.push(adaptDriveItem(it, live, drive, _destinations))
      continue
    }
    if (it.kind === 'stream') {
      out.push(adaptStreamItem(it, live))
      continue
    }
    out.push(adaptLocalItem(it, it.downloadId !== undefined ? byDownloadId.get(it.downloadId) : undefined, live))
  }
  return out
}

const LOCAL_ACTIVE = new Set(['downloading', 'queued']) // classic 'Baixando' tab
const STREAM_DONE = new Set(['seeding', 'complete'])

/** Drive branch of the classic tab cut, mirroring packsForTab and
 * publicationsForTab: paused lists none; active intents (uploading/queued
 * states incl. staged/remote_created) belong to downloading; verified to
 * completed; failed/cancelled to failed. */
function driveAdmits(origin: string, tab: string): boolean {
  if (tab === 'paused') return false
  if (tab === 'downloading') return ['uploading', 'queued'].includes(normalizeState(origin))
  if (tab === 'completed') return normalizeState(origin) === 'completed'
  if (tab === 'failed') return origin === 'failed' || origin === 'cancelled'
  return true
}

/** Classic tab membership for the API path — the endpoint returns EVERY
 * status, so the tab cuts client-side using the ORIGINAL status (never the
 * normalized state, which folds completed+paused-live into 'paused').
 * Local: downloading = downloading|queued; paused = paused PLUS the completed
 * seed whose live torrent is paused; completed = completed (live paused/
 * seeding does NOT disqualify). Streams follow torrentStatus: active →
 * downloading; paused → paused; seeding/complete (or a finished live torrent)
 * → completed. Drive follows packsForTab/publicationsForTab: paused lists
 * none, active intents → downloading, verified → completed, failed → failed. */
export function tabAdmits(r: FileRow, tab: string): boolean {
  const origin = r.origin ?? r.state
  switch (tab) {
    case 'downloading':
      if (r.kind === 'local') return LOCAL_ACTIVE.has(origin)
      if (r.kind === 'stream') return origin === 'active' || origin === 'downloading'
      return driveAdmits(origin, tab)
    case 'paused':
      if (r.kind === 'drive') return false
      if (r.kind === 'stream') return origin === 'paused'
      return origin === 'paused' || (origin === 'completed' && r.live?.status === 'paused')
    case 'completed':
      if (r.kind === 'local') return origin === 'completed'
      if (r.kind === 'stream') return STREAM_DONE.has(origin) || (r.live?.progress ?? 0) >= 1
      return driveAdmits(origin, tab)
    case 'failed':
      return origin === 'failed' || origin === 'cancelled'
    default: // all — and archived, which never reaches the API path
      return true
  }
}

/** Same state vocabulary as the grouped table's filter sidebar. */
export function fileMatches(r: FileRow, state: string): boolean {
  if (state === 'all') return true
  if (state === 'risk') return !!r.risk
  if (state === 'seeding') return r.state === 'seeding' || !!r.pack?.seeding || !!r.pub?.seeding
  if (state === 'downloading') return ['downloading', 'moving', 'uploading'].includes(r.state)
  if (state === 'completed') return r.state === 'completed' || r.state === 'complete'
  return r.state === state
}

/** Structural view of a row the swarm gate needs (FileRow is not assignable
 * to Row: Row requires down/up). */
type SwarmRow = Pick<Row, 'id' | 'live' | 'nodes' | 'files'>

/** True when the row's live torrent may be presented as the row's OWN swarm
 * (details files/contents panel): confirmed parents only. A Drive row without
 * pack/publication/node (orphan intent) and a local row without a joined
 * parent must NOT infer a stream from a same-hash live torrent — that lists
 * files outside the cut and lets actions command the wrong swarm. */
export function liveSwarmVisible(r: SwarmRow): boolean {
  if (!r.live || r.nodes) return false
  if ((r as FileRow).kind === 'stream' || r.id.startsWith('stream:')) return true // confirmed stream parent
  return r.files.some(f => f.fileIndex === WHOLE_TORRENT_FILE_INDEX) // joined whole-torrent parent
}

/** Legacy fallback rows for the current tab, reusing queue()'s tab semantics
 * (archived, paused seeds, hidden curtain) — never leaking hidden/archived
 * rows into the flat view. */
export function legacyFileRows(content: Content, scope: Scope, destinations: readonly PublicationDestination[], tab: string): FileRow[] {
  return flattenQueue(queue(content, scope, destinations), tab)
}

/** Every info hash the (possibly domain-filtered) scope still represents —
 * the flat view's tracker-filter membership test. */
export function scopeHashes(scope: Scope): Set<string> {
  const hashes = new Set<string>()
  const add = (hash: string | undefined) => { if (hash) hashes.add(hash.toLowerCase()) }
  scope.items.forEach(d => add(d.infoHash))
  scope.torrents.forEach(t => add(t.infoHash))
  scope.drive.packs.forEach(p => add(p.infoHash))
  scope.drive.items.forEach(p => add(hashOfAsset(p.assetId)))
  return hashes
}
