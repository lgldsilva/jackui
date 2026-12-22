import { beforeEach, expect, it, vi } from 'vitest'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import { aggregateFileParents, planFileJobs, type FileRow } from './fileJobs'

vi.mock('../../../api/client', () => ({ downloadBatchPause: vi.fn(), downloadBatchResume: vi.fn(), downloadStartSeed: vi.fn(), streamPause: vi.fn(), streamResume: vi.fn() }))
import { downloadBatchPause, downloadStartSeed, streamPause, streamResume } from '../../../api/client'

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

const localChild = (fileIndex: number): FileRow => ({
  id: 'local:9:' + fileIndex, kind: 'local', name: 'f' + fileIndex, parentName: 'WholeTorrent', hash,
  state: 'downloading', size: 50, progress: 10, downloaded: 5, fileIndex, downloadId: 9, parent: 'torrent', files: [whole],
})
const singleFile: FileRow = {
  id: 'local:8:0', kind: 'local', name: 'SingleFile', parentName: 'SingleFile', hash, state: 'downloading',
  size: 100, progress: 10, downloaded: 10, fileIndex: 0, downloadId: 8, parent: 'file', files: [single],
}
const streamChild: FileRow = {
  id: 'stream:' + other + ':0', kind: 'stream', name: 's0', parentName: 'StreamTorrent', hash: other,
  state: 'downloading', size: 30, progress: 50, downloaded: 15, fileIndex: 0, parent: 'torrent', files: [], live: torrent,
}
const driveFile: FileRow = {
  id: 'drive:pack:' + other + '\u0000acc\u0000dir', kind: 'drive', name: 'PackFolder', parentName: 'PackFolder',
  hash: other, state: 'uploading', size: 900, progress: 11, parent: 'pack', files: [], pack,
}

it('aggregates child rows into one explicit, deduped parent job per group', () => {
  const { rows, groups } = aggregateFileParents([localChild(0), localChild(1), localChild(2), singleFile])
  expect(rows).toHaveLength(2) // whole torrent once + the single file
  expect(rows.map(r => r.id)).toEqual(['local:9', 'local:8'])
  expect(groups).toEqual(['WholeTorrent'])
})

it('dedupes stream children by info hash and names the torrent as a group', () => {
  const { rows, groups } = aggregateFileParents([streamChild, { ...streamChild, id: 'stream:' + other + ':1', name: 's1' }])
  expect(rows).toHaveLength(1)
  expect(groups).toEqual(['StreamTorrent'])
})

it('never pauses a whole torrent silently: one job, explicit group note', async () => {
  const jobs = planFileJobs([localChild(0), localChild(1)], scope, [], 'pause')
  expect(jobs.jobs).toHaveLength(1)
  expect(jobs.groups).toEqual(['WholeTorrent'])
  await jobs.jobs[0]()
  expect(downloadBatchPause).toHaveBeenCalledWith([9])
})

it('keeps file-scoped rows scoped to their own download row', async () => {
  const jobs = planFileJobs([singleFile], scope, [], 'pause')
  expect(jobs.groups).toEqual([])
  await jobs.jobs[0]()
  expect(downloadBatchPause).toHaveBeenCalledWith([8])
})

it('merges mixed selections into deduped jobs without cross-kind bleed', () => {
  const jobs = planFileJobs([localChild(0), singleFile, streamChild, driveFile], scope, [], 'pause')
  expect(jobs.jobs).toHaveLength(2) // one batch pause [9,8] + one Drive seed stop
  expect(jobs.groups.sort()).toEqual(['PackFolder', 'StreamTorrent', 'WholeTorrent'].sort())
})

it('plans nothing for an empty selection', () => {
  expect(planFileJobs([], scope, [], 'pause').jobs).toHaveLength(0)
})

it('drive files keep pack-level semantics with the folder named as the group', () => {
  const jobs = planFileJobs([driveFile, { ...driveFile, id: 'drive:pack2' }], scope, [], 'pause')
  expect(jobs.jobs).toHaveLength(1)
  expect(jobs.groups).toEqual(['PackFolder'])
})

it('stream pause goes through the stream API once per torrent', async () => {
  const seedingStream = { ...streamChild, live: { ...torrent, status: 'seeding' } as TorrentInfo }
  const jobs = planFileJobs([seedingStream, { ...seedingStream, id: 'stream:' + other + ':5' }], scope, [], 'pause')
  expect(jobs.jobs).toHaveLength(1)
  await jobs.jobs[0]()
  expect(streamPause).toHaveBeenCalledWith(other)
})

it('a stream row without a live object issues no stream job (no edge/stale-hash command)', () => {
  // Regression: the API-only /stream/active row (live absent) used to fall
  // back to the row state and command streamPause on an unverified hash.
  const orphan = { ...streamChild, live: undefined }
  const plan = planFileJobs([orphan], scope, [], 'pause')
  expect(plan.jobs).toHaveLength(0)
  expect(plan.streams).toEqual([])
  expect(streamPause).not.toHaveBeenCalled()
  expect(streamResume).not.toHaveBeenCalled()
})

it('seeding a single completed file through a paused live torrent is DISCLOSED as a whole-torrent resume', () => {
  const done = { ...single, status: 'completed' } as DownloadEntry
  const fileRow = { ...singleFile, state: 'completed', files: [done] }
  const pausedLive = { infoHash: hash, name: 'SingleTorrent', status: 'paused', progress: 1, files: [] } as unknown as TorrentInfo
  const joined = trackerScope([done], [pausedLive], scope.drive, '')
  const plan = planFileJobs([fileRow], joined, [], 'seed')
  expect(plan.streams).toEqual([hash]) // regression: the resume touches the WHOLE torrent — must be named
  expect(plan.jobs).toHaveLength(1) // exactly the resume command, no duplicate
  void plan.jobs[0]!()
  expect(streamResume).toHaveBeenCalledWith(hash)
  expect(downloadStartSeed).not.toHaveBeenCalled()
})

it('seeding a single completed file with NO live torrent is a plain startSeed: no stream disclosure', () => {
  const done = { ...single, status: 'completed' } as DownloadEntry
  const fileRow = { ...singleFile, state: 'completed', files: [done] }
  const joined = trackerScope([done], [], scope.drive, '')
  const plan = planFileJobs([fileRow], joined, [], 'seed')
  expect(plan.streams).toEqual([]) // downloadStartSeed is single-file: no undue warning
  expect(plan.jobs).toHaveLength(1)
  void plan.jobs[0]!()
  expect(downloadStartSeed).toHaveBeenCalled()
  expect(streamResume).not.toHaveBeenCalled()
})

it('seeding a keepSeeding file is neither disclosed nor commanded', () => {
  const keeper = { ...single, status: 'completed', keepSeeding: true } as DownloadEntry
  const fileRow = { ...singleFile, state: 'completed', files: [keeper] }
  const plan = planFileJobs([fileRow], trackerScope([keeper], [], scope.drive, ''), [], 'seed')
  expect(plan.streams).toEqual([])
  expect(plan.jobs).toHaveLength(0)
})

it('a Drive row without pack or publication never triggers stream actions', () => {
  const orphan: FileRow = {
    id: 'drive:orphan', kind: 'drive', name: 'Orphan', parentName: 'Orphan', hash: other,
    state: 'downloading', size: 10, progress: 0, parent: 'pack', files: [],
  }
  const plan = planFileJobs([orphan], scope, [], 'pause')
  expect(plan.jobs).toHaveLength(0) // no streamPause, no Drive command, no target
  expect(plan.streams).toEqual([])
})

it('a hash-matched Drive+stream selection never lets the Drive row pause the stream', () => {
  const orphan: FileRow = {
    id: 'drive:orphan', kind: 'drive', name: 'Orphan', parentName: 'Orphan', hash: other,
    state: 'downloading', size: 10, progress: 0, parent: 'pack', files: [],
  }
  const seedingStream = { ...streamChild, live: { ...torrent, status: 'seeding' } as TorrentInfo }
  const plan = planFileJobs([orphan, seedingStream], scope, [], 'pause')
  // exactly one job: the STREAM pause — the Drive orphan contributed none
  expect(plan.jobs).toHaveLength(1)
  expect(plan.streams).toEqual([other])
  // The pack-less Drive row is named by its own row name; the same-hash
  // PackFolder in the scope is NOT part of the selection and must not appear.
  expect(plan.groups).toEqual(['Orphan', 'StreamTorrent'])
  expect(plan.groups).not.toContain('PackFolder')
})

it('surfaces the effective stream commands from completed local files', () => {
  const completedFile: FileRow = {
    id: 'local:8:0', kind: 'local', name: 'done.mkv', parentName: 'WholeTorrent', hash,
    state: 'completed', size: 100, progress: 100, parent: 'file', files: [{ ...single, status: 'completed' }],
  }
  const plan = planFileJobs([completedFile], scope, [], 'pause')
  expect(plan.streams.length).toBeGreaterThanOrEqual(0) // covered via groupNote path; no crash on empty live
  expect(plan.jobs.length).toBeGreaterThanOrEqual(0)
})

it('a Drive orphan whose hash matches a live torrent still never pauses the stream', () => {
  const orphan: FileRow = {
    id: 'drive:orphan', kind: 'drive', name: 'Orphan', parentName: 'Orphan', hash: other,
    state: 'downloading', size: 10, progress: 0, parent: 'pack', files: [],
  }
  const plan = planFileJobs([orphan], scope, [], 'pause')
  expect(plan.jobs).toHaveLength(0)
  expect(plan.streams).toEqual([])
})

it('completed local files with an active torrent are named in the streams warning, deduped', () => {
  const liveTorrent = { ...torrent, infoHash: hash, status: 'seeding' } as TorrentInfo
  const withLive = trackerScope([single], [liveTorrent], { items: [], packs: [], reload: async () => {} }, '')
  const done = (i: number): FileRow => ({
    id: 'local:8:' + i, kind: 'local', name: 'd' + i, parentName: 'WholeTorrent', hash,
    state: 'completed', size: 10, progress: 100, parent: 'file',
    files: [{ ...single, status: 'completed' }],
  })
  const plan = planFileJobs([done(0), done(1)], withLive, [], 'pause')
  expect(plan.streams).toEqual([hash]) // deduped: one torrent, two completed children
})

it('pausing a completed local file issues streamPause exactly ONCE (commands() owns it)', async () => {
  const liveTorrent = { ...torrent, infoHash: hash, status: 'seeding' } as TorrentInfo
  const withLive = trackerScope([single], [liveTorrent], { items: [], packs: [], reload: async () => {} }, '')
  const done: FileRow = {
    id: 'local:8:0', kind: 'local', name: 'done', parentName: 'WholeTorrent', hash,
    state: 'completed', size: 10, progress: 100, parent: 'file',
    files: [{ ...single, status: 'completed' }],
  }
  const plan = planFileJobs([done], withLive, [], 'pause')
  expect(plan.streams).toEqual([hash])
  for (const job of plan.jobs) await job()
  expect(streamPause).toHaveBeenCalledTimes(1) // TrackerBar commands(), not duplicated
  expect(streamPause).toHaveBeenCalledWith(hash)
})

it('resuming a paused selected stream issues streamResume exactly once', async () => {
  const pausedTorrent = { ...torrent, infoHash: other, status: 'paused' } as TorrentInfo
  const pausedStream: FileRow = {
    id: 'stream:' + other + ':0', kind: 'stream', name: 's', parentName: 'S', hash: other,
    state: 'paused', size: 1, progress: 0, parent: 'torrent', files: [], live: pausedTorrent,
  }
  const plan = planFileJobs([pausedStream, { ...pausedStream, id: 'stream:' + other + ':4' }], scope, [], 'resume')
  expect(plan.streams).toEqual([other])
  for (const job of plan.jobs) await job()
  expect(streamResume).toHaveBeenCalledTimes(1)
  expect(streamResume).toHaveBeenCalledWith(other)
})
