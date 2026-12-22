import { liveSwarmVisible } from './files'
import type { Row } from './queue'

/** State filters, in sidebar order. */
export const filterIds = ['all', 'downloading', 'queued', 'seeding', 'paused', 'completed', 'failed', 'risk'] as const
export type Filter = typeof filterIds[number]
/** Child names learned from the details panel, by knownKey. */
export type KnownFiles = ReadonlyMap<string, readonly string[]>

export function knownKey(r: Row) {
  return r.id + '|' + r.hash
}

export function matchesFilter(r: Row, state: Filter) {
  if (state === 'all') return true
  if (state === 'risk') return !!r.risk
  if (state === 'seeding') return r.state === 'seeding' || !!r.pack?.seeding || !!r.pub?.seeding
  if (state === 'downloading') return ['downloading','moving','uploading'].includes(r.state)
  return r.state === state || (state === 'completed' && r.state === 'complete')
}

export function countRows(rows: readonly Row[], state: Filter) {
  return rows.filter(r => matchesFilter(r, state)).length
}

export function matchesServer(r: Row, server: string) {
  return !server || !!r.nodes?.includes(server) || r.seedNode === server
}

export function matchesSearch(r: Row, search: string, known: KnownFiles) {
  const query = search.trim().toLowerCase()
  return !query
    || r.name.toLowerCase().includes(query)
    || r.hash.toLowerCase().includes(query)
    || r.files.some(f => (f.name ?? '').toLowerCase().includes(query) || (f.filePath ?? '').toLowerCase().includes(query))
    || (liveSwarmVisible(r) && !!r.live?.files?.some(f => f.path.toLowerCase().includes(query)))
    || !!known.get(knownKey(r))?.some(n => n.includes(query))
}

/** Drive servers that hold or seed a row of the queue. */
export function serverNames(rows: readonly Row[]) {
  return [...new Set(rows.flatMap(r => [...(r.nodes ?? []), r.seedNode]).filter((v): v is string => !!v))]
}
