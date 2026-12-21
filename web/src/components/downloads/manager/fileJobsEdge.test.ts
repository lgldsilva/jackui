// Edge-branch coverage for fileJobs.ts (flat-view job planning): parent
// aggregation dedupe/name fallbacks, resume-side stream warnings, stream
// rows without live status, already-warned dedupe and pub-carrying Drive
// rows reaching the Drive scope. Complements fileJobs.test.ts.

import { beforeEach, expect, it, vi } from 'vitest'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { Publication, PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import { aggregateFileParents, planFileJobs, type FileRow } from './fileJobs'

vi.mock('../../../api/client', () => ({ downloadBatchPause: vi.fn(), downloadBatchResume: vi.fn(), downloadStartSeed: vi.fn(), streamPause: vi.fn(), streamResume: vi.fn() }))
import { downloadBatchResume, streamPause } from '../../../api/client'

beforeEach(() => { vi.clearAllMocks() })
const hash = 'c'.repeat(40)
const other = 'd'.repeat(40)

const whole = { id: 9, infoHash: hash, fileIndex: -2, name: 'WholeTorrent', status: 'downloading', fileSize: 1000, bytesDownloaded: 100, progress: 0.1 } as unknown as DownloadEntry
const single = { id: 8, infoHash: hash, fileIndex: 0, name: 'SingleFile', status: 'downloading', fileSize: 100, bytesDownloaded: 10, progress: 0.1 } as unknown as DownloadEntry
const pack = {
  infoHash: other, accountId: 'acc', logicalId: 'dir', folder: 'PackFolder', total: 2, running: 1, waiting: 0, verified: 0,
  cancelled: 0, failed: 0, archived: 0, totalBytes: 900, verifiedBytes: 100, seedRequested: 1, seeding: 0,
  nodes: ['Drive1'], createdAt: '', updatedAt: '',
} satisfies PublicationPack
const torrent = { infoHash: other, name: 'StreamTorrent', status: 'paused', progress: 0.5, files: [] } as unknown as TorrentInfo
const scope = trackerScope([whole, single], [torrent], { items: [], packs: [pack], reload: async () => {} }, '')

const localChild = (fileIndex: number, fileId = 9): FileRow => ({
  id: 'local:9:' + fileIndex, kind: 'local', name: 'f' + fileIndex, parentName: 'WholeTorrent', hash,
  state: 'downloading', size: 50, progress: 10, downloaded: 5, fileIndex, downloadId: 9, parent: 'torrent',
  files: [{ ...whole, id: fileId }],
})
const singleFile: FileRow = {
  id: 'local:8:0', kind: 'local', name: 'SingleFile', parentName: 'SingleFile', hash, state: 'downloading',
  size: 100, progress: 10, downloaded: 10, fileIndex: 0, downloadId: 8, parent: 'file', files: [single],
}
const streamChild: FileRow = {
  id: 'stream:' + other + ':0', kind: 'stream', name: 's0', parentName: 'StreamTorrent', hash: other,
  state: 'downloading', size: 30, progress: 50, downloaded: 15, fileIndex: 0, parent: 'torrent', files: [], live: torrent,
}
const pubRow = (over: Partial<Publication> = {}, rowOver: Partial<FileRow> = {}): FileRow => ({
  id: 'drive:p1', kind: 'drive', name: 'Pub', parentName: 'Pub', hash: other, state: 'uploading', size: 10,
  progress: 0, parent: 'pack', files: [], publicationId: 'p1',
  pub: { id: 'p1', state: 'uploading', accountId: 'acc', logicalId: 'dir', assetId: 'torrent:' + other + ':0', contentSize: 10, name: 'Pub', sourceMode: 'swarm', createdAt: '', updatedAt: '', ...over } as Publication,
  ...rowOver,
})

it('unions distinct legacy files under one parent, skipping already-merged ids and refreshing live', () => {
  const first = localChild(0, 9)
  const { rows } = aggregateFileParents([first, localChild(1, 10), { ...first, files: [{ ...whole, id: 9 }] }])
  expect(rows).toHaveLength(1) // one parent (same downloadId): files 9+10 unioned, duplicate 9 skipped
  const parent = rows.find(r => r.id === 'local:9')
  expect(parent?.files.map(f => f.id)).toEqual([9, 10])
  const live2 = { ...torrent, status: 'seeding' } as TorrentInfo
  const refreshed = aggregateFileParents([{ ...first, live: torrent }, { ...first, live: live2 }]).rows[0]
  expect(refreshed?.live).toBe(live2) // the latest live object wins
})

it('falls back to the row name when a group has no parent name', () => {
  const unnamed = { ...streamChild, parentName: '' }
  const { rows, groups } = aggregateFileParents([unnamed])
  expect(rows[0]).toMatchObject({ name: 's0', parentName: 's0', id: 'stream:' + other })
  expect(groups).toEqual(['s0'])
})

it('resume warns for paused live torrents behind paused or completed files', () => {
  const livePaused = { ...torrent, infoHash: hash, status: 'paused' } as TorrentInfo
  const paused = { ...single, status: 'paused' } as DownloadEntry
  const scopeR = trackerScope([paused], [livePaused], { items: [], packs: [], reload: async () => {} }, '')
  const plan = planFileJobs([{ ...singleFile, state: 'paused', files: [paused] }], scopeR, [], 'resume')
  expect(plan.streams).toEqual([hash]) // the resume un-pauses the WHOLE torrent
  const done = { ...single, status: 'completed' } as DownloadEntry
  const scopeC = trackerScope([done], [livePaused], { items: [], packs: [], reload: async () => {} }, '')
  expect(planFileJobs([{ ...singleFile, state: 'completed', files: [done] }], scopeC, [], 'resume').streams).toEqual([hash])
})

it('a stream row whose live lacks status falls back to the row state for operability', () => {
  const noStatus = { ...streamChild, live: { ...torrent, status: undefined } as TorrentInfo }
  const plan = planFileJobs([noStatus], scope, [], 'pause')
  expect(plan.streams).toEqual([other])
  expect(plan.jobs).toHaveLength(1)
})

it('pausing an already-paused stream row commands and warns nothing', () => {
  const paused = { ...streamChild, live: { ...torrent, status: 'paused' } as TorrentInfo }
  const plan = planFileJobs([paused], scope, [], 'pause')
  expect(plan.streams).toEqual([])
  expect(plan.jobs).toHaveLength(0)
  expect(streamPause).not.toHaveBeenCalled()
})

it('a stream row on an already-warned torrent adds no second stream command', async () => {
  const liveSeeding = { ...torrent, infoHash: other, status: 'seeding' } as TorrentInfo
  const done = { ...single, infoHash: other, status: 'completed' } as DownloadEntry
  const scopeS = trackerScope([done], [liveSeeding], { items: [], packs: [], reload: async () => {} }, '')
  const localDone: FileRow = { ...singleFile, hash: other, state: 'completed', files: [done] }
  const streamRow = { ...streamChild, live: liveSeeding }
  const plan = planFileJobs([localDone, streamRow], scopeS, [], 'pause')
  expect(plan.streams).toEqual([other]) // warned once, from the local side
  for (const job of plan.jobs) await job()
  expect(streamPause).toHaveBeenCalledTimes(1) // commands() owns the hash; the stream row adds nothing
})

it('pub-carrying drive rows reach the drive scope and aggregate by publication id', async () => {
  const { rows, groups } = aggregateFileParents([pubRow(), { ...pubRow(), id: 'drive:p1:b' }])
  expect(rows.map(r => r.id)).toEqual(['drive:p1']) // publicationId keys the parent
  expect(groups).toEqual(['Pub'])
  const pausedFile: FileRow = { ...singleFile, state: 'paused', files: [{ ...single, status: 'paused' }] }
  const plan = planFileJobs([pubRow(), pausedFile], scope, [], 'resume')
  for (const job of plan.jobs) await job()
  expect(downloadBatchResume).toHaveBeenCalledWith([8]) // the local side keeps its own scope
})
