// Pure helpers for showing Drive publications inside the Downloads list.
import type { Publication, PublicationDestination } from '../api/publication'
import type { Tab } from '../components/downloads/tabs'
import { destinationKey, publicationTone, type DestinationRef } from './publication'
import { isArchived } from './archive'
import { pubSeedProblem } from './seedReason'

type PubState = Pick<Publication, 'state'> & { readonly archivedAt?: string | null }
type SeedFields = Pick<Publication, 'seedRequested' | 'seeding' | 'seedError'> & { readonly archivedAt?: string | null }

// Which Downloads tab a publication belongs to, besides "all". Every state that
// is neither verified nor failed (staged, publishing, remote_created, ...) is
// still in flight, so it shows under "downloading".
function tabOf(p: PubState): Tab {
  const tone = publicationTone(p.state)
  if (tone === 'ok') return 'completed'
  if (tone === 'error') return 'failed'
  return 'downloading'
}

// publicationsForTab filters the publications shown under a Downloads tab:
// archived → only the archived ones; every other tab leaves those out, then
// all → every one; downloading/completed/failed → by state; paused and
// network → none (a publication is never paused, the network tab has no list).
export function publicationsForTab<T extends PubState>(list: readonly T[], tab: Tab): T[] {
  if (tab === 'archived') return list.filter(isArchived)
  if (tab === 'paused' || tab === 'network') return []
  const live = list.filter(p => !isArchived(p))
  if (tab === 'all') return live
  return live.filter(p => tabOf(p) === tab)
}

export type SeedStatus = 'seeding' | 'blocked' | 'waiting' | 'stopping' | 'off'

// seedStatus maps the seed flags to what the card says. An archived
// publication's seed is parked: nothing to show until unarchived. A stop is
// applied by the primary's reconciler on its next tick: until then the seed
// still runs but is no longer requested. Blocked: asked for, not running, and
// the reason is known (pubSeedProblem).
export function seedStatus(p: SeedFields): SeedStatus {
  if (isArchived(p)) return 'off'
  if (pubSeedProblem(p)) return 'blocked'
  if (p.seeding) return p.seedRequested ? 'seeding' : 'stopping'
  if (p.seedRequested) return 'waiting'
  return 'off'
}

export type SeedAction = 'start' | 'stop' | null

// seedAction is the seed button a card offers: only a swarm publication to a
// seedable destination may seed from Drive; a failed or archived one can only
// stop.
export function seedAction(p: Pick<Publication, 'state' | 'sourceMode' | 'seedRequested' | 'seeding' | 'archivedAt'>, seedable: boolean): SeedAction {
  if (p.sourceMode !== 'swarm') return null
  if (p.seedRequested) return 'stop'
  if (p.seeding) return null // stopping: nothing to do until it is applied
  if (!seedable || publicationTone(p.state) === 'error' || isArchived(p)) return null
  return 'start'
}

// needsPolling is true while anything on screen can still change soon: an
// upload in flight, or a seed start/stop the node has not applied yet. A seed
// stuck on an error (permanent or backed off) is left to the idle rate.
export function needsPolling(list: readonly (PubState & SeedFields)[]): boolean {
  return list.some(p => !isArchived(p) && (publicationTone(p.state) === 'pending' || seedPending(p)))
}

function seedPending(p: SeedFields): boolean {
  return Boolean(p.seedRequested) !== Boolean(p.seeding) && !p.seedError
}

// tabShowsPublications is false for the tabs that never list a publication.
export function tabShowsPublications(tab: Tab): boolean {
  return tab !== 'paused' && tab !== 'network'
}

// addPublicationCounts adds to each tab badge the publications it lists.
export function addPublicationCounts(counts: Readonly<Record<Tab, number>>, list: readonly PubState[]): Record<Tab, number> {
  const out = { ...counts }
  for (const tab of Object.keys(out) as Tab[]) out[tab] += publicationsForTab(list, tab).length
  return out
}

type SeedRow = { readonly keepSeeding?: boolean }

// withoutDriveSeeds drops the download rows that only exist to seed a Drive
// publication: the caller's Google Drive card already stands for them. Only in
// the admin all-users view (allUsersViewerId = the admin's id) do other users'
// seed rows stay, since they have no card here (tagged, without Promote).
// Undefined (own view, or auth off with no user) hides every seed row.
export function withoutDriveSeeds<T extends SeedRow & { readonly userId: number }>(rows: readonly T[], allUsersViewerId: number | undefined): T[] {
  return rows.filter(d => !d.keepSeeding || (allUsersViewerId !== undefined && d.userId !== allUsersViewerId))
}

// promotable keeps the rows that may be promoted: promoting a Drive seed row
// would move the file off the Drive mount and delete the Drive copy.
export function promotable<T extends SeedRow>(rows: readonly T[]): T[] {
  return rows.filter(d => !d.keepSeeding)
}

// isSeedableDestination tells whether the destination `ref` points at can seed.
export function isSeedableDestination(dests: readonly PublicationDestination[], ref: DestinationRef | null): boolean {
  if (!ref) return false
  const key = destinationKey(ref)
  return dests.some(d => d.seedable === true && destinationKey(d) === key)
}

export type SeedErrorMessage = { readonly key: string } | { readonly text: string }

function serverMessage(data: unknown): string {
  if (typeof data !== 'object' || data === null) return ''
  const msg = (data as { error?: unknown }).error
  return typeof msg === 'string' ? msg.trim() : ''
}

// seedErrorMessage explains a refused seed/unseed: fixed texts for an unknown
// publication (404) and an unseedable destination (422 without details);
// otherwise the server's own message (e.g. a 409 for a failed or non-direct
// publication), or a generic one.
export function seedErrorMessage(status: number | undefined, data: unknown): SeedErrorMessage {
  if (status === 404) return { key: 'publication.seed.errors.notFound' }
  const text = serverMessage(data)
  if (text) return { text }
  if (status === 422) return { key: 'publication.seed.errors.notSeedable' }
  return { key: 'publication.seed.errors.generic' }
}

// hashOfAsset is the info hash in a publication asset id
// ("torrent:<hash>:<index>"), or '' for another shape.
export function hashOfAsset(assetId: string): string {
  const m = /^torrent:([0-9a-f]{40}):\d+$/i.exec(assetId)
  return m ? m[1].toLowerCase() : ''
}

// driveTorrentHashes lists the torrents the caller is sending to Drive right
// now (publications still uploading, packs with files to upload; archived
// ones left out): their Google Drive card already stands for them. A
// finished, failed or cancelled upload hides nothing.
export function driveTorrentHashes(
  items: readonly (Pick<Publication, 'assetId' | 'state'> & { readonly archivedAt?: string | null })[],
  packs: readonly { readonly infoHash: string; readonly running: number; readonly waiting: number }[],
): Set<string> {
  const out = new Set<string>()
  for (const p of items) {
    const h = !isArchived(p) && publicationTone(p.state) === 'pending' && hashOfAsset(p.assetId)
    if (h) out.add(h)
  }
  for (const p of packs) {
    if (p.running + p.waiting > 0) out.add(p.infoHash.toLowerCase())
  }
  return out
}

// withoutDriveGhosts drops the live torrents that only exist because the
// torrent was opened to list its files before a Drive publication (the
// upload itself may run on another node): no byte of it is on this node, and
// its Google Drive card already stands for it. A torrent with data (someone
// streams it here) keeps its card.
export function withoutDriveGhosts<T extends { readonly infoHash: string; readonly progress: number }>(
  torrents: readonly T[], driveHashes: ReadonlySet<string>,
): T[] {
  if (driveHashes.size === 0) return [...torrents]
  return torrents.filter(t => !(driveHashes.has(t.infoHash.toLowerCase()) && !(t.progress > 0)))
}
