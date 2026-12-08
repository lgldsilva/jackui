// Pure helpers for showing Drive publications inside the Downloads list.
import type { Publication, PublicationDestination } from '../api/publication'
import type { Tab } from '../components/downloads/tabs'
import { destinationKey, publicationTone, type DestinationRef } from './publication'

type PubState = Pick<Publication, 'state'>
type SeedFields = Pick<Publication, 'seedRequested' | 'seeding'>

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
// all → every one; downloading/completed/failed → by state; paused and
// network → none (a publication is never paused, the network tab has no list).
export function publicationsForTab<T extends PubState>(list: readonly T[], tab: Tab): T[] {
  if (tab === 'all') return [...list]
  if (tab === 'paused' || tab === 'network') return []
  return list.filter(p => tabOf(p) === tab)
}

export type SeedStatus = 'seeding' | 'waiting' | 'off'

// seedStatus maps the seed flags to what the card says.
export function seedStatus(p: SeedFields): SeedStatus {
  if (p.seeding) return 'seeding'
  if (p.seedRequested) return 'waiting'
  return 'off'
}

export type SeedAction = 'start' | 'stop' | null

// seedAction is the seed button a card offers: only a swarm publication to a
// seedable destination may seed from Drive; a failed one can only stop.
export function seedAction(p: Pick<Publication, 'state' | 'sourceMode' | 'seedRequested' | 'seeding'>, seedable: boolean): SeedAction {
  if (p.sourceMode !== 'swarm') return null
  if (p.seedRequested || p.seeding) return 'stop'
  if (!seedable || publicationTone(p.state) === 'error') return null
  return 'start'
}

// needsPolling is true while anything on screen can still change by itself:
// an upload in flight or a requested seed that has not started yet.
export function needsPolling(list: readonly (PubState & SeedFields)[]): boolean {
  return list.some(p => publicationTone(p.state) === 'pending' || seedStatus(p) === 'waiting')
}

// isSeedableDestination tells whether the destination `ref` points at can seed.
export function isSeedableDestination(dests: readonly PublicationDestination[], ref: DestinationRef | null): boolean {
  if (!ref) return false
  const key = destinationKey(ref)
  return dests.some(d => d.seedable === true && destinationKey(d) === key)
}

const seedErrorKeys: Record<number, string> = {
  404: 'publication.seed.errors.notFound',
  409: 'publication.seed.errors.notDirect',
  422: 'publication.seed.errors.notSeedable',
}

// seedErrorKey maps a seed/unseed API status to its message key.
export function seedErrorKey(status: number | undefined): string {
  return (status !== undefined && seedErrorKeys[status]) || 'publication.seed.errors.generic'
}
