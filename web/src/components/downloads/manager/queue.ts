import type { ComponentProps } from 'react'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { Publication, PublicationPack, PublicationDestination } from '../../../api/publication'
import { groupByHash, groupProgress } from '../../../lib/downloadGroups'
import { packKey, packPercent, packsForTab, packTab } from '../../../lib/drivePacks'
import { publicationsForTab, hashOfAsset } from '../../../lib/drivePublications'
import { destinationKey, publicationTone } from '../../../lib/publication'
import type { trackerScope } from '../../../lib/trackerScope'
import type { DownloadsTabContent } from '../DownloadsTabContent'

export type Content = ComponentProps<typeof DownloadsTabContent>
export type Scope = ReturnType<typeof trackerScope>
export type Row = {
  id: string
  name: string
  hash: string
  state: string
  size: number
  progress: number
  down: number | undefined
  up: number | undefined
  eta?: number
  ratio?: number
  live?: TorrentInfo
  files: DownloadEntry[]
  pack?: PublicationPack
  pub?: Publication
  nodes?: string[]
  seedNode?: string
  risk?: boolean
}

export function visibleSelection(rows: Row[], selected: Set<string>) {
  return rows.filter(r => selected.has(r.id))
}

/** Episode-shaped stored name (S01E02 / 1x02 markers) or a bare file name. */
const EPISODE_NAME = /(^|[\s.\-_])(?:S\d{1,3}E\d{1,3}|\d{1,3}x\d{1,3})([\s.\-_]|$)/i
const FILE_NAME = /\.[a-z0-9]{1,4}$/i

/** Deepest folder segment shared by EVERY file path of the group ('' when the
 * paths share no folder or any path is missing). Absolute paths yield a
 * leading empty segment from split('/'); it is ignored, not a mismatch. */
function commonFolder(files: readonly DownloadEntry[]): string {
  const dirs = files.map(f => (f.filePath ?? '').replaceAll('\\', '/'))
  if (dirs.some(d => !d.includes('/'))) return ''
  const parts = dirs.map(d => d.slice(0, d.lastIndexOf('/')).split('/'))
  let shared: string[] = []
  for (let i = 0; i < parts[0].length; i++) {
    const seg = parts[0][i]
    if (!parts.every(p => p[i] === seg)) break
    shared.push(seg)
  }
  const named = shared.filter(Boolean)
  return named.length ? named[named.length - 1] : ''
}

/** Display name of a torrent row: the live swarm's name wins; when the stored
 * name is an episode file name, the common folder represents the torrent;
 * otherwise the download's own name. Pure + exported for unit tests. */
export function torrentName(files: readonly DownloadEntry[], live?: TorrentInfo): string {
  if (live?.name) return live.name
  // Parity with groupByHash: legacy rows may carry the name in the path.
  const name = files[0]?.name || files[0]?.filePath || ''
  if (files.length > 1 && (EPISODE_NAME.test(name) || FILE_NAME.test(name))) {
    const folder = commonFolder(files)
    if (folder) return folder
  }
  return name
}

function metrics(live?: TorrentInfo) {
  const ratio = live?.bytesDownloaded && live.bytesUploaded !== undefined
    ? live.bytesUploaded / live.bytesDownloaded : undefined
  return { live, down: live?.downRate, up: live?.upRate, ratio }
}

const priority = ['downloading', 'moving', 'queued', 'failed', 'paused', 'completed']
export function localRows(entries: DownloadEntry[], swarms: Map<string, TorrentInfo>): Row[] {
  return groupByHash(entries, []).map(group => {
    const { files } = group
    const hash = files[0].infoHash
    const live = swarms.get(hash)
    const name = torrentName(files, live)
    const { total: size, pct } = groupProgress(group)
    const status = priority.find(s => files.some(f => f.status === s)) ?? files[0].status
    const state = status === 'completed' && (live?.status === 'seeding' || live?.status === 'paused')
      ? live.status : status
    return {
      id: 'local:' + files.map(f => f.id).sort((a,b) => a-b).join(','), files, hash, name, size, state,
      progress: size ? pct : files[0].progress * 100,
      ...metrics(live), down: live?.downRate ?? files[0].downRate, up: live?.upRate ?? files[0].upRate,
    }
  })
}

function publicationRow(pub: Publication): Row {
  const done = publicationTone(pub.state) === 'ok'
  const pending = publicationTone(pub.state) === 'pending'
  return {
    id: 'pub:' + pub.id, pub, files: [], hash: hashOfAsset(pub.assetId), name: pub.name || pub.assetId,
    size: pub.contentSize, nodes: pub.nodeId ? [pub.nodeId] : [],
    progress: done ? 100 : (pub.progressBytes ?? 0) * 100 / Math.max(1, pub.contentSize),
    state: done ? 'completed' : pending ? 'uploading' : 'failed', ...metrics(),
  }
}

function packRow(pack: PublicationPack): Row {
  const status = packTab(pack)
  return {
    id: 'pack:' + packKey(pack), hash: pack.infoHash, name: pack.folder, pack, files: [],
    state: status === 'downloading' ? 'uploading' : status, nodes: pack.nodes ?? [],
    size: pack.totalBytes, progress: packPercent(pack), ...metrics(),
  }
}

function streamRow(t: TorrentInfo): Row {
  return {
    id: 'stream:' + t.infoHash, hash: t.infoHash, name: t.name, files: [], size: t.totalSize,
    state: t.status ?? (t.progress >= 1 ? 'complete' : 'downloading'),
    progress: t.progress * 100, ...metrics(t),
  }
}

function remaining(r: Row) {
  if (r.state !== 'downloading' && r.state !== 'uploading') return
  if (r.files.length === 1 && r.files[0].eta && r.files[0].eta > 0) return r.files[0].eta
  const rate = r.nodes ? r.pack?.rateBps ?? r.pub?.rateBps : r.down
  if (rate && rate > 0 && r.size && r.progress < 100) return Math.ceil(r.size * (1-r.progress/100) / rate)
}

export function queue(content: Content, scope: Scope, destinations: readonly PublicationDestination[]): Row[] {
  const tab = content.activeTab
  const swarms = new Map(scope.torrents.map(t => [t.infoHash, t]))
  const drive = [
    ...packsForTab(scope.drive.packs, tab).map(packRow),
    ...publicationsForTab(scope.drive.items, tab).map(publicationRow),
  ]
  for (const r of drive) {
    const ref = r.pack ?? r.pub
    if (!ref) continue
    const destination = destinations.find(d => destinationKey(d) === destinationKey(ref))
    r.seedNode = destination?.seedNode
    if (ref.seeding && tab !== 'archived') {
      Object.assign(r, metrics(swarms.get(r.hash)))
      if (r.state === 'completed') r.state = 'seeding'
    }
  }
  const local = localRows(content.tabDownloads[tab], tab === 'archived' ? new Map() : swarms)
  if (tab === 'paused') {
    const shown = new Set(local.map(r => r.hash))
    const pausedSeeds = content.tabDownloads.completed.filter((f: DownloadEntry) =>
      !shown.has(f.infoHash) && swarms.get(f.infoHash)?.status === 'paused')
    local.push(...localRows(pausedSeeds, swarms))
  }
  const rows = [
    ...local,
    ...content.tabTorrents[tab].map(streamRow),
    ...drive,
  ]
  return rows.map(r => ({
    ...r, eta: tab === 'archived' ? undefined : remaining(r), state: tab === 'archived' ? 'archived' : r.state,
    progress: Math.max(0, Math.min(100, r.progress || 0)),
    risk: tab !== 'archived' && (r.files.length ? r.files.some(scope.risk) : scope.atRisk(r.hash)),
  }))
}

// Only include local swarms for selected local transfers. A Drive operation
// must never pause a local download with the same info hash.
export function subset(scope: Scope, rows: Row[]): Scope {
  const hashes = new Set(rows.filter(r => r.files.length).map(r => r.hash))
  return {
    ...scope, items: rows.flatMap(r => r.files), torrents: scope.torrents.filter(t => hashes.has(t.infoHash)),
    drive: {
      reload: scope.drive.reload,
      packs: rows.flatMap(r => r.pack ? [r.pack] : []),
      items: rows.flatMap(r => r.pub ? [r.pub] : []),
    },
  }
}
