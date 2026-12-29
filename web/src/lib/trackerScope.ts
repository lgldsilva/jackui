import type { DownloadEntry, TorrentInfo } from '../api/client'
import type { DriveTabPublications } from '../components/publication/useDrivePublications'
import { hashOfAsset } from './drivePublications'
import type { GoalTarget } from './seedGoals'
import { liveTrackerHosts, trackerHosts } from './trackerHosts'

export function amigos(host: string) {
  return host === 'amigos-share.club' || host.endsWith('.amigos-share.club')
}

function since(value: string | null | undefined, cutoff: string) {
  const time = Date.parse(value ?? '')
  return Number.isNaN(time) || time >= Date.parse(cutoff)
}

export function mayOweSeed(d: DownloadEntry, matched = false) {
  if (!matched && !trackerHosts([], d.magnet).some(amigos)) return false
  if (d.status === 'completed') {
    return since(d.completedAt, '2026-09-26T00:00:00-03:00')
  }
  // File progress alone cannot establish the share of the entire pack.
  return since(d.startedAt, '2026-12-07T00:00:00-03:00')
    && (d.fileIndex === -2 && d.fileSize > 0 ? d.bytesDownloaded > d.fileSize / 10 : d.bytesDownloaded > 0)
}

export function trackerScope(rows: DownloadEntry[], live: TorrentInfo[], drive: DriveTabPublications, domain: string) {
  const index = new Map<string, Set<string>>()
  function register(hash: string, hosts: string[]) {
    if (!hash) return
    const key = hash.toLowerCase()
    const set = index.get(key) ?? new Set<string>()
    hosts.forEach(host => set.add(host))
    index.set(key, set)
  }
  drive.packs.forEach(p => register(p.infoHash, p.trackerDomains ?? []))
  drive.items.forEach(p => register(hashOfAsset(p.assetId), p.trackerDomains ?? []))
  rows.forEach(d => register(d.infoHash, trackerHosts([], d.magnet)))
  live.forEach(t => register(t.infoHash, liveTrackerHosts(t.trackers, index.get(t.infoHash.toLowerCase()))))
  const domains = [...new Set([...index.values()].flatMap(set => [...set]))].sort((a, b) => a.localeCompare(b))
  // Tracker hosts of a torrent, never the announce URLs.
  const hosts = (hash: string): ReadonlySet<string> => index.get(hash.toLowerCase()) ?? new Set()
  const matches = (hash: string) => !!index.get(hash.toLowerCase())?.has(domain)
  const atRisk = (hash: string) => [...(index.get(hash.toLowerCase()) ?? [])].some(amigos)
  const risk = (d: DownloadEntry) => mayOweSeed(d, atRisk(d.infoHash))
  if (!domain) return { domains, hosts, items: rows, torrents: live, drive, atRisk, risk }
  return {
    domains, hosts, atRisk, risk,
    items: rows.filter(d => matches(d.infoHash)),
    torrents: live.filter(t => matches(t.infoHash)),
    drive: {
      ...drive,
      items: drive.items.filter(p => matches(hashOfAsset(p.assetId))),
      packs: drive.packs.filter(p => matches(p.infoHash)),
    },
  }
}

function isDownload(target: GoalTarget): target is DownloadEntry {
  return 'id' in target && 'status' in target
}

export function targetRisk(scope: ReturnType<typeof trackerScope>, target: GoalTarget) {
  return isDownload(target) ? scope.risk(target) : scope.atRisk(target.infoHash)
}

// A live copy must not override the dates and progress of its local selection.
export function liveOnly(rows: DownloadEntry[], live: TorrentInfo[]) {
  const local = new Set(rows.filter(d => !d.keepSeeding).map(d => d.infoHash.toLowerCase()))
  return live.filter(s => !local.has(s.infoHash.toLowerCase()))
}

// Pause-all changes the caller's nonterminal rows and also pauses live connections.
export function globalPauseTargets(rows: DownloadEntry[], live: TorrentInfo[]) {
  const active = live.filter(s => s.status !== 'paused')
  const hashes = new Set(active.map(s => s.infoHash.toLowerCase()))
  const targets = rows.filter(d => hashes.has(d.infoHash.toLowerCase()) ||
    (!d.archivedAt && d.status !== 'completed' && d.status !== 'failed'))
  return [...targets, ...liveOnly(targets, active)]
}
