import { describe, expect, it } from 'vitest'
import type { Publication } from '../api/publication'
import {
  addPublicationCounts, isSeedableDestination, needsPolling, promotable, publicationsForTab, seedAction,
  seedErrorMessage, seedStatus, tabShowsPublications, withoutDriveSeeds, driveTorrentHashes, withoutDriveGhosts,
} from './drivePublications'
import type { Tab } from '../components/downloads/tabs'

const states = ['staged', 'publishing', 'remote_created', 'remote_verified', 'failed'] as const
const list = states.map(state => ({ id: state, state }))
const ids = (tab: Tab) => publicationsForTab(list, tab).map(p => p.id)

describe('publicationsForTab', () => {
  it('shows every publication under all', () => {
    expect(ids('all')).toEqual([...states])
  })
  it('shows in-flight publications under downloading', () => {
    expect(ids('downloading')).toEqual(['staged', 'publishing', 'remote_created'])
  })
  it('shows verified under completed and failed under failed', () => {
    expect(ids('completed')).toEqual(['remote_verified'])
    expect(ids('failed')).toEqual(['failed'])
  })
  it('shows nothing under paused and network', () => {
    expect(ids('paused')).toEqual([])
    expect(ids('network')).toEqual([])
  })
  it('treats an unknown state as in flight', () => {
    expect(publicationsForTab([{ state: 'claimed' }], 'downloading')).toHaveLength(1)
  })
  it('returns a copy for all', () => {
    expect(publicationsForTab(list, 'all')).not.toBe(list)
  })
})

describe('seedStatus', () => {
  it('maps the seed flags', () => {
    expect(seedStatus({ seeding: true, seedRequested: true })).toBe('seeding')
    expect(seedStatus({ seeding: false, seedRequested: true })).toBe('waiting')
    expect(seedStatus({ seeding: false, seedRequested: false })).toBe('off')
    // Stop requested, the primary has not unlinked the seed yet.
    expect(seedStatus({ seeding: true, seedRequested: false })).toBe('stopping')
    expect(seedStatus({ seeding: true })).toBe('stopping')
    expect(seedStatus({})).toBe('off')
  })
})

describe('seedAction', () => {
  const swarm: Pick<Publication, 'state' | 'sourceMode' | 'seedRequested' | 'seeding'> = { state: 'remote_verified', sourceMode: 'swarm' }
  it('offers start on a seedable swarm publication', () => {
    expect(seedAction(swarm, true)).toBe('start')
    expect(seedAction({ ...swarm, state: 'publishing' }, true)).toBe('start')
  })
  it('offers stop once seeding was requested or is running', () => {
    expect(seedAction({ ...swarm, seedRequested: true }, true)).toBe('stop')
    expect(seedAction({ ...swarm, seeding: true, seedRequested: true }, false)).toBe('stop')
    expect(seedAction({ ...swarm, state: 'failed', seedRequested: true }, true)).toBe('stop')
  })
  it('offers nothing while a stop is being applied', () => {
    expect(seedAction({ ...swarm, seeding: true, seedRequested: false }, true)).toBeNull()
    expect(seedAction({ ...swarm, seeding: true }, false)).toBeNull()
  })
  it('offers nothing otherwise', () => {
    expect(seedAction(swarm, false)).toBeNull()
    expect(seedAction({ ...swarm, state: 'failed' }, true)).toBeNull()
    expect(seedAction({ ...swarm, sourceMode: 'local_seed' }, true)).toBeNull()
    expect(seedAction({ ...swarm, sourceMode: 'local_seed', seeding: true }, true)).toBeNull()
  })
})

describe('needsPolling', () => {
  it('polls while an upload runs or a seed start/stop is pending', () => {
    expect(needsPolling([{ state: 'publishing' }])).toBe(true)
    expect(needsPolling([{ state: 'remote_verified', seedRequested: true }])).toBe(true)
    expect(needsPolling([{ state: 'remote_verified', seedRequested: false, seeding: true }])).toBe(true)
  })
  it('stops when everything is settled', () => {
    expect(needsPolling([])).toBe(false)
    expect(needsPolling([{ state: 'remote_verified', seedRequested: true, seeding: true }, { state: 'failed' }])).toBe(false)
  })
  it('falls back to the idle rate while a seed is stuck on an error', () => {
    expect(needsPolling([{ state: 'remote_verified', seedRequested: true, seedError: 'multi-file torrent' }])).toBe(false)
    expect(needsPolling([{ state: 'publishing', seedRequested: true, seedError: 'x' }])).toBe(true)
  })
})

describe('tabShowsPublications', () => {
  it('is false only for tabs that never list publications', () => {
    for (const tab of ['all', 'downloading', 'completed', 'failed'] as const) expect(tabShowsPublications(tab)).toBe(true)
    expect(tabShowsPublications('paused')).toBe(false)
    expect(tabShowsPublications('network')).toBe(false)
  })
})

describe('addPublicationCounts', () => {
  it('adds each tab its publications', () => {
    const counts = { all: 1, downloading: 1, paused: 2, completed: 0, failed: 0, archived: 0, network: 0 }
    expect(addPublicationCounts(counts, list)).toEqual({ all: 6, downloading: 4, paused: 2, completed: 1, failed: 1, archived: 0, network: 0 })
    expect(addPublicationCounts(counts, [])).toEqual(counts)
  })
  it('counts an archived publication only under archived', () => {
    const counts = { all: 0, downloading: 0, paused: 0, completed: 0, failed: 0, archived: 1, network: 0 }
    const withArchived = [...list, { id: 'old', state: 'remote_verified', archivedAt: '2026-12-01T00:00:00Z' }]
    expect(addPublicationCounts(counts, withArchived)).toEqual({ all: 5, downloading: 3, paused: 0, completed: 1, failed: 1, archived: 2, network: 0 })
  })
})

describe('archived publications', () => {
  const at = '2026-12-01T00:00:00Z'
  const mixed = [
    { id: 'live-ok', state: 'remote_verified' },
    { id: 'arch-ok', state: 'remote_verified', archivedAt: at },
    { id: 'arch-run', state: 'publishing', archivedAt: at },
    { id: 'live-null', state: 'failed', archivedAt: null },
  ]
  const tabIds = (tab: Tab) => publicationsForTab(mixed, tab).map(p => p.id)
  it('appear only under archived, whatever their state', () => {
    expect(tabIds('archived')).toEqual(['arch-ok', 'arch-run'])
    expect(tabIds('all')).toEqual(['live-ok', 'live-null'])
    expect(tabIds('completed')).toEqual(['live-ok'])
    expect(tabIds('downloading')).toEqual([])
    expect(tabIds('failed')).toEqual(['live-null'])
  })
  it('the archived tab lists publications', () => {
    expect(tabShowsPublications('archived')).toBe(true)
  })
  it('show a parked seed as off, offer only stop, and do not keep polling', () => {
    const parked = { state: 'remote_verified', sourceMode: 'swarm' as const, seedRequested: true, seeding: false, archivedAt: at }
    expect(seedStatus(parked)).toBe('off')
    expect(seedAction(parked, true)).toBe('stop')
    expect(seedAction({ ...parked, seedRequested: false }, true)).toBeNull()
    expect(needsPolling([parked, { state: 'publishing', archivedAt: at }])).toBe(false)
  })
})

describe('Drive seed download rows', () => {
  const rows = [
    { id: 1, userId: 5 }, { id: 2, userId: 5, keepSeeding: true },
    { id: 3, userId: 5, keepSeeding: false }, { id: 4, userId: 6, keepSeeding: true },
  ]
  it('in the admin all-users view, hides only the viewer’s (their Drive card stands for them)', () => {
    expect(withoutDriveSeeds(rows, 5).map(r => r.id)).toEqual([1, 3, 4])
  })
  it('hides every seed row outside that view or without a known user (auth off)', () => {
    expect(withoutDriveSeeds(rows, undefined).map(r => r.id)).toEqual([1, 3])
  })
  it('are never promotable', () => {
    expect(promotable(rows).map(r => r.id)).toEqual([1, 3])
  })
})

describe('isSeedableDestination', () => {
  const dests = [
    { accountId: 'a', logicalId: 'lib', seedable: true },
    { accountId: 'a', logicalId: 'arch', seedable: false },
    { accountId: 'a', logicalId: 'old' },
  ]
  it('matches the destination by account and logical id', () => {
    expect(isSeedableDestination(dests, { accountId: 'a', logicalId: 'lib' })).toBe(true)
    expect(isSeedableDestination(dests, { accountId: 'b', logicalId: 'lib' })).toBe(false)
    expect(isSeedableDestination(dests, { accountId: 'a', logicalId: 'arch' })).toBe(false)
    expect(isSeedableDestination(dests, { accountId: 'a', logicalId: 'old' })).toBe(false)
    expect(isSeedableDestination(dests, null)).toBe(false)
  })
})

describe('seedErrorMessage', () => {
  it('maps 404 and 422 to fixed messages', () => {
    expect(seedErrorMessage(404, { error: 'x' })).toEqual({ key: 'publication.seed.errors.notFound' })
    expect(seedErrorMessage(422, undefined)).toEqual({ key: 'publication.seed.errors.notSeedable' })
  })
  it('prefers the server message otherwise', () => {
    expect(seedErrorMessage(409, { error: 'publication failed', code: 'failed' })).toEqual({ text: 'publication failed' })
    expect(seedErrorMessage(422, { error: 'multi-file torrent' })).toEqual({ text: 'multi-file torrent' })
  })
  it('falls back to a generic message', () => {
    expect(seedErrorMessage(409, {})).toEqual({ key: 'publication.seed.errors.generic' })
    expect(seedErrorMessage(409, { error: '  ' })).toEqual({ key: 'publication.seed.errors.generic' })
    expect(seedErrorMessage(500, 'oops')).toEqual({ key: 'publication.seed.errors.generic' })
    expect(seedErrorMessage(undefined, null)).toEqual({ key: 'publication.seed.errors.generic' })
  })
})

const H1 = 'a'.repeat(40)
const H2 = 'b'.repeat(40)
const H3 = 'c'.repeat(40)

describe('driveTorrentHashes', () => {
  it('collects the hashes of uploads still running', () => {
    const got = driveTorrentHashes(
      [
        { assetId: `torrent:${H1.toUpperCase()}:0`, state: 'publishing' },
        { assetId: `torrent:${H2}:3`, state: 'staged', archivedAt: '2026-01-01T00:00:00Z' },
        { assetId: `torrent:${H2}:4`, state: 'remote_verified' },
        { assetId: 'other', state: 'staged' },
      ],
      [{ infoHash: H3.toUpperCase(), running: 1, waiting: 0 }, { infoHash: H2, running: 0, waiting: 0 }],
    )
    expect([...got].sort()).toEqual([H1, H3])
  })
})

describe('withoutDriveGhosts', () => {
  // Regression: the primary showed a Drive upload run by the ARM node twice:
  // its Google Drive card and the torrent it only opened to list the files.
  it('drops a data-less torrent a Drive card stands for', () => {
    const torrents = [
      { infoHash: H1, progress: 0 },
      { infoHash: H2, progress: 0.4 },
      { infoHash: H3, progress: 0 },
    ]
    expect(withoutDriveGhosts(torrents, new Set([H1, H2]))).toEqual([
      { infoHash: H2, progress: 0.4 },
      { infoHash: H3, progress: 0 },
    ])
  })
  it('keeps everything without Drive hashes', () => {
    const torrents = [{ infoHash: H1.toUpperCase(), progress: 0 }]
    expect(withoutDriveGhosts(torrents, new Set())).toEqual(torrents)
    expect(withoutDriveGhosts(torrents, new Set([H1]))).toEqual([])
  })
})
