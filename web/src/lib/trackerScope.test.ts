import { describe, expect, it } from 'vitest'
import type { DownloadEntry, TorrentInfo } from '../api/client'
import type { PublicationPack } from '../api/publication'
import { globalPauseTargets, amigos, mayOweSeed, trackerScope } from './trackerScope'
import { commands } from '../components/downloads/TrackerBar'

const infoHash = 'a'.repeat(40)
const row = { infoHash, status: 'completed', magnet: 'magnet:?tr=https://pass@tr.amigos-share.club/key&tr=udp://other.test:80' } as DownloadEntry
const torrent = { infoHash, trackers: ['https://other.test/secret'], status:'paused' } as TorrentInfo
const pack = { infoHash, total: 2, archived: 0, seedRequested: 1, accountId: 'a', logicalId: 'l' } as PublicationPack
const drive = { packs: [pack], items: [], reload: async () => {} }
describe('tracker scope', () => {
  it('groups by domain without counting a duplicated tracker or another hash', () => {
    for (const host of ['tr.amigos-share.club', 'other.test']) {
      const scope = trackerScope([row, { ...row, infoHash:'b', magnet:'' }], [torrent], drive, host)
      expect(scope.domains).toEqual(['other.test', 'tr.amigos-share.club'])
      expect(scope.items).toEqual([row])
      expect(scope.drive.packs).toEqual([pack])
      expect(commands(scope, [], 'seed')).toHaveLength(1)
      expect(commands(scope, [{ ...pack, seedable:true }], 'seed')).toHaveLength(2)
      expect(commands(scope, [], 'pause')).toHaveLength(1)
    }
  })
  it('counts a tracker once when the live torrent names only its registered domain', () => {
    const live = { ...torrent, trackers: ['https://amigos-share.club', 'udp://other.test:80'] }
    expect(trackerScope([row], [live], drive, '').domains).toEqual(['other.test', 'tr.amigos-share.club'])
    expect(trackerScope([], [live], drive, '').atRisk(infoHash)).toBe(true)
  })
  it('never widens an unavailable selection to all torrents', () => {
    const scope = trackerScope([row], [torrent], drive, 'missing')
    expect(commands(scope, [], 'pause')).toEqual([])
    expect(scope.items).toEqual([])
    expect(scope.torrents).toEqual([])
  })
  it('guards unknown completion dates and respects the cutoff', () => {
    expect(amigos('fakeamigos-share.club')).toBe(false)
    expect(mayOweSeed(row)).toBe(true)
    expect(mayOweSeed({ ...row, completedAt:'2026-09-26T02:59:59Z' })).toBe(false)
    expect(mayOweSeed({ ...row, completedAt:'2026-09-26T03:00:00Z' })).toBe(true)
  })
})

it('can restart a stopped Drive pack after the live torrent disappears', () => {
  const stopped = { ...pack, seedRequested: 0, trackerDomains: ['other.test'] }
  const scope = trackerScope([], [], { ...drive, packs: [stopped] }, 'other.test')
  expect(commands(scope, [{ ...pack, seedable: true }], 'seed')).toHaveLength(1)
})
it('resumes both queue and connections for a mixed pack', () => {
  const scope = trackerScope([row, { ...row, status: 'paused' }], [torrent], drive, 'other.test')
  expect(commands(scope, [], 'resume')).toHaveLength(2)
})

it('reactivates on-disk local torrents once per hash and skips archives and Drive links', () => {
  const scope = trackerScope([row, row, { ...row, infoHash: 'c', keepSeeding: true }, { ...row, infoHash: 'd', archivedAt:'today' }], [], { ...drive, packs: [] }, 'other.test')
  expect(commands(scope, [], 'seed')).toHaveLength(1)
})
it('uses a strict ten percent threshold only when the whole torrent size is known', () => {
  const d = { ...row, status: 'paused' as const, fileIndex: -2, fileSize: 100, bytesDownloaded: 10, startedAt: '2026-12-07T03:00:00Z' }
  expect(mayOweSeed(d)).toBe(false)
  expect(mayOweSeed({ ...d, bytesDownloaded: 11 })).toBe(true)
  expect(mayOweSeed({ ...d, bytesDownloaded: 11, startedAt: '2026-12-07T02:59:59Z' })).toBe(false)
})

it('does not assign an unknown domain to a missing torrent', () => {
  const scope = trackerScope([{ ...row, infoHash: '' }], [], { ...drive, packs: [], items: [{ assetId: '' } as import('../api/publication').Publication] }, 'other.test')
  expect(scope.atRisk('absent')).toBe(false)
  expect(scope.items).toHaveLength(0)
  expect(scope.domains).toEqual([])
})

it('limits global pause to nonterminal unarchived downloads and active connections', () => {
  const partial = { ...row, infoHash: 'partial', status: 'downloading' as const }
  const live = { ...torrent, status: 'seeding' as const }
  const rows = [partial, row, { ...partial, infoHash: 'archived', archivedAt: '2026-12-01' },
    { ...row, infoHash: 'failed', status: 'failed' as const }]
  expect(globalPauseTargets(rows, [])).toEqual([partial])
  expect(globalPauseTargets(rows, [torrent])).toEqual([partial])
  expect(globalPauseTargets(rows, [live])).toEqual([partial, row])
})
