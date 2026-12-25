import type { Content, Row, Scope } from './queue'
import { countTorrents } from '../../../lib/downloadGroups'
import { packKey, packsForTab } from '../../../lib/drivePacks'
import { hashOfAsset, publicationsForTab } from '../../../lib/drivePublications'
import { trackerHosts } from '../../../lib/trackerHosts'
import { isActive, isRunning, stateOf } from './states'

/** State filters, in sidebar order. Persisted: never rename one. */
export const filterIds = [
  'all', 'downloading', 'seeding', 'completed', 'running', 'stopped', 'active', 'inactive', 'queued',
  'stalledDownloading', 'stalledUploading', 'checking', 'moving', 'fetchingMetadata', 'missingFiles', 'error', 'notSeeding', 'risk',
] as const
export type Filter = typeof filterIds[number]
/** One choice per sidebar section, combined with AND. In category and tracker
 * undefined is "all" and '' is "none". */
export type Filters = { state: Filter; category?: string; tracker?: string; server: string }
export const noFilters: Filters = { state: 'all', server: '' }

export function matchesFilter(r: Row, filter: Filter): boolean {
  switch (filter) {
    case 'all': return true
    case 'risk': return !!r.risk
    case 'active': return isActive(r)
    case 'inactive': return !isActive(r)
    case 'running': return isRunning(r)
    // A Drive row may seed some files while it uploads others.
    case 'seeding': return stateOf(r) !== 'notSeeding' && (stateOf(r) === 'seeding' || !!r.pack?.seeding || !!r.pub?.seeding)
    // An upload to Drive is listed as a transfer in progress, like in its tab.
    case 'downloading': return ['downloading', 'uploading'].includes(stateOf(r))
    default: return stateOf(r) === filter
  }
}

export function matchesServer(r: Row, server: string) {
  return !server || !!r.nodes?.includes(server) || r.seedNode === server
}

/** Drive servers that hold or seed a row of the queue. */
export function serverNames(rows: readonly Row[]) {
  return [...new Set(rows.flatMap(r => [...(r.nodes ?? []), r.seedNode]).filter((v): v is string => !!v))]
}

/** The category as a clean "a/b/c" path, '' without one. */
export function categoryOf(r: Row): string {
  const raw = r.files.find(f => f.category)?.category ?? ''
  return raw.split('/').map(s => s.trim()).filter(Boolean).join('/')
}

/** The category itself or any category under it. */
export function matchesCategory(r: Row, wanted: string | undefined) {
  if (wanted === undefined) return true
  const own = categoryOf(r)
  return own === wanted || (wanted !== '' && own.startsWith(wanted + '/'))
}

export type Hosts = Scope['hosts']
/** Tracker hosts only: an announce URL may carry a passkey. */
export function hostsOf(r: Row, hosts: Hosts): readonly string[] {
  return r.hash ? [...hosts(r.hash)] : [...trackerHosts([], r.files[0]?.magnet), ...(r.pub?.trackerDomains ?? [])]
}

export function matchesTracker(r: Row, wanted: string | undefined, hosts: Hosts) {
  if (wanted === undefined) return true
  const own = hostsOf(r, hosts)
  return wanted === '' ? own.length === 0 : own.includes(wanted)
}

export function filterRows(rows: readonly Row[], f: Filters, hosts: Hosts) {
  return rows.filter(r => matchesFilter(r, f.state) && matchesServer(r, f.server)
    && matchesCategory(r, f.category) && matchesTracker(r, f.tracker, hosts))
}

// Same identity as countTorrents: a torrent listed twice (local and on Drive)
// is one torrent; a row without a hash counts by itself.
const torrentKey = (r: Row) => r.hash.toLowerCase() || r.id

export function countRows(rows: readonly Row[]) {
  return new Set(rows.map(torrentKey)).size
}

export type Facets = {
  states: ReadonlyMap<string, number>
  /** Every path and every parent of one, '' for no category. */
  categories: ReadonlyMap<string, number>
  trackers: ReadonlyMap<string, number>
}

function tally() {
  const seen = new Map<string, Set<string>>()
  return {
    add(value: string, torrent: string) {
      const set = seen.get(value)
      if (set) set.add(torrent)
      else seen.set(value, new Set([torrent]))
    },
    counts: () => new Map([...seen].map(([value, set]) => [value, set.size])),
  }
}

/** Every sidebar count in one pass over the rows. */
export function facets(rows: readonly Row[], hosts: Hosts): Facets {
  const states = tally(), categories = tally(), trackers = tally()
  for (const r of rows) {
    const torrent = torrentKey(r)
    for (const f of filterIds) if (matchesFilter(r, f)) states.add(f, torrent)
    const parts = categoryOf(r).split('/')
    parts.forEach((_, i) => categories.add(parts.slice(0, i + 1).join('/'), torrent))
    const own = hostsOf(r, hosts)
    for (const h of own.length ? own : ['']) trackers.add(h, torrent)
  }
  return { states: states.counts(), categories: categories.counts(), trackers: trackers.counts() }
}

/** The archived view is another tab: its rows are not in the live queue. */
export function countArchived(content: Pick<Content, 'tabDownloads'>, scope: Scope) {
  return countTorrents([
    ...(content.tabDownloads.archived ?? []),
    ...packsForTab(scope.drive.packs, 'archived').map(p => ({ id: packKey(p), infoHash: p.infoHash })),
    ...publicationsForTab(scope.drive.items, 'archived').map(p => ({ id: p.id, infoHash: hashOfAsset(p.assetId) })),
  ])
}

export type CategoryNode = { path: string; name: string; count: number; children: CategoryNode[] }

/** The counted paths as a tree; `selected` stays listed after its last torrent
 * left, so the active filter is always visible. */
export function categoryTree(counts: ReadonlyMap<string, number>, selected = ''): CategoryNode[] {
  const nodes = new Map<string, CategoryNode>()
  const roots: CategoryNode[] = []
  const paths = selected ? [...counts.keys(), ...selected.split('/').map((_, i, all) => all.slice(0, i + 1).join('/'))] : [...counts.keys()]
  for (const path of [...new Set(paths)].filter(Boolean).sort((a, b) => a.split('/').length - b.split('/').length || a.localeCompare(b))) {
    const cut = path.lastIndexOf('/')
    const node = { path, name: path.slice(cut + 1), count: counts.get(path) ?? 0, children: [] }
    nodes.set(path, node)
    const siblings = cut < 0 ? roots : nodes.get(path.slice(0, cut))!.children
    siblings.push(node)
  }
  return roots
}
