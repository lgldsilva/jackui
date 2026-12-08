import { describe, expect, it } from 'vitest'
import type { Publication } from '../api/publication'
import {
  isSeedableDestination, needsPolling, publicationsForTab, seedAction, seedErrorKey, seedStatus,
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
    expect(seedAction({ ...swarm, seeding: true }, false)).toBe('stop')
    expect(seedAction({ ...swarm, state: 'failed', seedRequested: true }, true)).toBe('stop')
  })
  it('offers nothing otherwise', () => {
    expect(seedAction(swarm, false)).toBeNull()
    expect(seedAction({ ...swarm, state: 'failed' }, true)).toBeNull()
    expect(seedAction({ ...swarm, sourceMode: 'local_seed' }, true)).toBeNull()
    expect(seedAction({ ...swarm, sourceMode: 'local_seed', seeding: true }, true)).toBeNull()
  })
})

describe('needsPolling', () => {
  it('polls while an upload runs or a seed waits to start', () => {
    expect(needsPolling([{ state: 'publishing' }])).toBe(true)
    expect(needsPolling([{ state: 'remote_verified', seedRequested: true }])).toBe(true)
  })
  it('stops when everything is settled', () => {
    expect(needsPolling([])).toBe(false)
    expect(needsPolling([{ state: 'remote_verified', seedRequested: true, seeding: true }, { state: 'failed' }])).toBe(false)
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

describe('seedErrorKey', () => {
  it('maps the API statuses', () => {
    expect(seedErrorKey(404)).toBe('publication.seed.errors.notFound')
    expect(seedErrorKey(409)).toBe('publication.seed.errors.notDirect')
    expect(seedErrorKey(422)).toBe('publication.seed.errors.notSeedable')
    expect(seedErrorKey(500)).toBe('publication.seed.errors.generic')
    expect(seedErrorKey(undefined)).toBe('publication.seed.errors.generic')
  })
})
