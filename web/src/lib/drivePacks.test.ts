import { describe, it, expect } from 'vitest'
import type { PublicationPack } from '../api/publication'
import type { Tab } from '../components/downloads/tabs'
import {
  addPackCounts, packActive, packFilterFor, packKey, packPercent, packTab, packThrottle, packsForTab, packsNeedPolling,
} from './drivePacks'

function pack(over: Partial<PublicationPack> = {}): PublicationPack {
  return {
    infoHash: 'a'.repeat(40), accountId: 'me', logicalId: 'lib', folder: 'Pack [aaaaaaaa]',
    total: 10, running: 0, waiting: 0, verified: 10, cancelled: 0, failed: 0, archived: 0,
    totalBytes: 1000, verifiedBytes: 1000, seedRequested: 0, seeding: 0, nodes: ['arm'],
    createdAt: '', updatedAt: '', ...over,
  }
}

describe('packTab', () => {
  it('maps a pack to one tab', () => {
    expect(packTab(pack({ running: 1, verified: 9 }))).toBe('downloading')
    expect(packTab(pack({ waiting: 3, failed: 1, verified: 6 }))).toBe('downloading')
    expect(packTab(pack({ failed: 1, verified: 9 }))).toBe('failed')
    expect(packTab(pack({ cancelled: 2, verified: 8 }))).toBe('failed')
    expect(packTab(pack())).toBe('completed')
    expect(packTab(pack({ archived: 10 }))).toBe('archived')
    expect(packTab(pack({ archived: 9 }))).toBe('completed')
  })
})

describe('packsForTab and addPackCounts', () => {
  const list = [pack({ running: 1, verified: 9 }), pack({ failed: 1, verified: 9 }), pack(), pack({ archived: 10 })]
  it('lists each pack on its tab and on "all" unless archived', () => {
    expect(packsForTab(list, 'all')).toHaveLength(3)
    expect(packsForTab(list, 'downloading')).toEqual([list[0]])
    expect(packsForTab(list, 'archived')).toEqual([list[3]])
    expect(packsForTab(list, 'paused')).toEqual([])
    expect(packsForTab(list, 'network')).toEqual([])
  })
  it('counts a pack of thousands of files as one', () => {
    const zero = { all: 0, downloading: 0, paused: 0, completed: 0, failed: 0, archived: 0, network: 0 } as Record<Tab, number>
    expect(addPackCounts(zero, [pack({ total: 14_140, waiting: 14_140, verified: 0 })])).toMatchObject({ all: 1, downloading: 1, completed: 0 })
  })
})

describe('polling, filters and progress', () => {
  it('polls only while an unarchived pack still has files to upload', () => {
    expect(packsNeedPolling([pack()])).toBe(false)
    expect(packsNeedPolling([pack({ waiting: 1 })])).toBe(true)
    expect(packsNeedPolling([pack({ waiting: 1, archived: 10 })])).toBe(false)
    expect(packActive(pack({ running: 1, waiting: 2 }))).toBe(3)
  })
  it('opens the files the tab is about', () => {
    expect(packFilterFor('downloading')).toBe('active')
    expect(packFilterFor('failed')).toBe('failed')
    expect(packFilterFor('completed')).toBe('done')
    expect(packFilterFor('all')).toBe('all')
  })
  it('counts the bytes on Drive and the ones uploading, capped at 100', () => {
    expect(packPercent(pack({ totalBytes: 100, verifiedBytes: 29, progressBytes: 0 }))).toBe(29)
    expect(packPercent(pack({ verifiedBytes: 250, progressBytes: 250 }))).toBe(50)
    expect(packPercent(pack({ verifiedBytes: 900, progressBytes: 500 }))).toBe(100)
    expect(packPercent(pack({ totalBytes: 0 }))).toBe(0)
  })
  it('keys a pack by torrent and destination', () => {
    expect(packKey(pack())).not.toBe(packKey(pack({ logicalId: 'other' })))
  })
})

describe('packThrottle', () => {
  const now = Date.parse('2026-12-11T12:00:00Z')
  it('names the node pausing the pack\'s account, telling a quota from a rate limit', () => {
    const until = '2026-12-11T12:15:00Z'
    expect(packThrottle(pack({ throttledUntil: until, throttledNode: 'arm', throttleReason: 'dailyLimitExceeded' }), now))
      .toEqual({ node: 'arm', until, kind: 'quota' })
    expect(packThrottle(pack({ throttledUntil: until, throttledNode: 'arm', throttleReason: 'userRateLimitExceeded' }), now)?.kind).toBe('rate')
    expect(packThrottle(pack({ throttledUntil: until, throttledNode: 'arm', throttleReason: 'storageQuotaExceeded' }), now)?.kind).toBe('full')
  })
  it('ignores an ended or absent throttle', () => {
    expect(packThrottle(pack({ throttledUntil: '2026-12-11T11:00:00Z', throttledNode: 'arm' }), now)).toBeNull()
    expect(packThrottle(pack(), now)).toBeNull()
  })
})
