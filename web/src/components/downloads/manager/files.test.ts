import { expect, it } from 'vitest'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { Publication, PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import { queue, type Content } from './queue'
import { driveRowFromPub, adaptManagerFiles, flattenQueue, fileMatches, liveSwarmVisible, normalizeState, tabAdmits, type ManagerFile, type FileRow } from './files'

const hash = 'a'.repeat(40)
const entry = (id: number, fileIndex: number, status = 'downloading'): DownloadEntry =>
  ({ id, infoHash: hash, fileIndex, name: 'Single' + id, status, fileSize: 1000, bytesDownloaded: 400, progress: 0.4 }) as DownloadEntry
const live = (files: TorrentInfo['files']): TorrentInfo =>
  ({ infoHash: hash, name: 'Pack', status: 'downloading', progress: 0.4, files, downRate: 10, upRate: 4, seeders: 2, activePeers: 5, trackers: [] }) as unknown as TorrentInfo
const pack = {
  infoHash: hash, accountId: 'acc', logicalId: 'dir', folder: 'Folder', total: 1, running: 1, waiting: 0, verified: 0,
  cancelled: 0, failed: 0, archived: 0, totalBytes: 900, verifiedBytes: 0, seedRequested: 0, seeding: 0,
  rateBps: 7, nodes: ['Drive1'], createdAt: '', updatedAt: '',
} satisfies PublicationPack
const scope = trackerScope([entry(1, 0)], [live([{ index: 0, path: 'Pack/a.mkv', size: 900, downloaded: 300, progress: 0.3, isVideo: true, priority: 'normal' }])], { items: [], packs: [pack], reload: async () => {} }, '')
const content = { activeTab: 'all', tabDownloads: { all: [entry(1, 0)] }, tabTorrents: { all: [] } } as unknown as Content

function rows() { return queue(content, scope, []) }

it('flattens individually selected files as file-scoped rows with API-stable ids', () => {
  const flat = flattenQueue(rows(), 'all')
  const file = flat.find(r => r.kind === 'local')
  expect(file).toMatchObject({ id: 'local:1:0', parent: 'file', name: 'Single1', size: 1000, progress: 40 })
  expect(file?.files).toHaveLength(1)
})

it('expands whole torrents per live file, torrent-scoped, and keeps a single fallback when metadata is missing', () => {
  const whole = { ...entry(2, -2), name: 'Whole' } as DownloadEntry
  const withWhole = trackerScope([whole, entry(1, 0)], [live([
    { index: 0, path: 'Pack/a.mkv', size: 500, downloaded: 100, progress: 0.2, isVideo: true, priority: 'normal' },
    { index: 1, path: 'Pack/b.mkv', size: 400, downloaded: 40, progress: 0.1, isVideo: true, priority: 'normal' },
  ])], scope.drive, '')
  const flat = flattenQueue(queue({ ...content, tabDownloads: { all: [whole, entry(1, 0)] } } as unknown as Content, withWhole, []), 'all')
  const children = flat.filter(r => r.id.startsWith('local:2:'))
  expect(children.map(r => r.id)).toEqual(['local:2:0', 'local:2:1'])
  expect(children[0]).toMatchObject({ parent: 'torrent', parentName: 'Pack', name: 'a.mkv', size: 500, downloaded: 100, progress: 20, hash: hash }) // the live torrent's name labels the expanded group
  expect(children.every(c => c.parent === 'torrent' && c.files[0] === whole)).toBe(true)
  const stale = flattenQueue(queue({ ...content, tabDownloads: { all: [whole] } } as unknown as Content, trackerScope([whole], [], scope.drive, ''), []), 'all')
  expect(stale.filter(r => r.kind === 'local')).toEqual([expect.objectContaining({ id: 'local:2', parent: 'torrent', name: 'Whole' })])
})

it('expands live stream favourites per file and keeps one row for fileless swarms', () => {
  const streamContent = { ...content, tabDownloads: { all: [] }, tabTorrents: { all: [live([{ index: 2, path: 'S/c.mkv', size: 70, downloaded: 7, progress: 0.1, isVideo: true, priority: 'normal' }])] } } as unknown as Content
  // Drive-free scope: the pack row would otherwise join the flat list.
  const noDrive = trackerScope([], [], { items: [], packs: [], reload: async () => {} }, '')
  const flat = flattenQueue(queue(streamContent, noDrive, []), 'all')
  expect(flat).toHaveLength(1)
  expect(flat[0]).toMatchObject({ id: 'stream:' + hash + ':2', kind: 'stream', parent: 'torrent', name: 'c.mkv', size: 70, downloaded: 7, state: 'downloading' })
  const bare = flattenQueue(queue({ ...streamContent, tabTorrents: { all: [live(undefined as unknown as TorrentInfo['files'])] } } as unknown as Content, noDrive, []), 'all')
  expect(bare).toHaveLength(1)
  expect(bare[0]).toMatchObject({ id: 'stream:' + hash, parent: 'torrent', name: 'Pack' })
})

it('keeps Drive files pack-scoped with their own rate, matched by account and logical id', () => {
  const driveContent = { ...content, tabDownloads: { all: [] }, tabTorrents: { all: [] } } as unknown as Content
  const flat = flattenQueue(queue(driveContent, scope, []), 'all')
  const drive = flat.find(r => r.kind === 'drive')
  expect(drive).toMatchObject({ id: 'drive:pack:' + hash + '\u0000acc\u0000dir', parent: 'pack', name: 'Folder', size: 900 })
  expect(drive?.pack?.rateBps).toBe(7)
})

it('adapts API items: parent scope from the joined legacy row, packs by account+logical, never a hidden scope guess', () => {
  const items: ManagerFile[] = [
    { id: 'local:9:3', kind: 'local', downloadId: 9, infoHash: hash, fileIndex: 3, name: 'x.mkv', size: 10, status: 'downloading', downloaded: 2, progress: 0.2 },
    { id: 'local:8:0', kind: 'local', downloadId: 8, infoHash: hash, fileIndex: 0, name: 'y.mkv', size: 10, status: 'downloading', downloaded: 5, progress: 0.5 },
    { id: 'local:7:1', kind: 'local', downloadId: 7, infoHash: hash, fileIndex: 1, name: 'z.mkv', size: 10, status: 'downloading', downloaded: 1, progress: 0.1 },
    { id: 'stream:' + hash + ':0', kind: 'stream', infoHash: hash, fileIndex: 0, name: 's.mkv', size: 30, status: 'active', downloaded: 3, progress: 0.1 },
    { id: 'drive:one', kind: 'drive', publicationId: 'one', infoHash: hash, name: 'Remote', size: 8, status: 'remote_verified', accountId: 'acc', logicalId: 'dir', completedAt: '2026-12-01T10:00:00Z' },
  ]
  const whole = { ...entry(9, -2), name: 'WholeTorrent' } as DownloadEntry
  const joined = trackerScope([whole, entry(8, 0)], [live(undefined as unknown as TorrentInfo['files'])], scope.drive, '')
  const adapted = adaptManagerFiles(items, joined.items, joined.torrents, joined.drive)
  const byId = new Map(adapted.map(r => [r.id, r]))
  // parent row is a whole torrent → group-scoped child, torrent metrics attached
  expect(byId.get('local:9:3')).toMatchObject({ parent: 'torrent', parentName: 'WholeTorrent', files: [whole], live: expect.objectContaining({ infoHash: hash }) })
  // individually selected file → file-scoped
  expect(byId.get('local:8:0')).toMatchObject({ parent: 'file', files: [entry(8, 0)] })
  // no legacy row found → safe whole-torrent default, never a file-scoped guess
  expect(byId.get('local:7:1')).toMatchObject({ parent: 'torrent', files: [] })
  expect(byId.get('stream:' + hash + ':0')).toMatchObject({ parent: 'torrent', kind: 'stream', state: 'downloading' })
  const drive = byId.get('drive:one') as FileRow
  expect(drive).toMatchObject({ parent: 'pack', pack: expect.objectContaining({ rateBps: 7 }), nodes: ['Drive1'], state: 'completed', completedAt: '2026-12-01T10:00:00Z' })
})

it('adapts stream episodes from API fields alone when the swarm is not live (normal /stream/active)', () => {
  const item: ManagerFile = { id: 'stream:' + hash + ':2', kind: 'stream', infoHash: hash, fileIndex: 2, name: 'e2.mkv', size: 70, status: 'active', downloaded: 21, progress: 0.3 }
  const adapted = adaptManagerFiles([item], [], [], { items: [], packs: [] })
  expect(adapted).toHaveLength(1) // regression: the row used to be DROPPED without live (invisible, unsearchable)
  expect(adapted[0]).toMatchObject({ id: item.id, kind: 'stream', name: 'e2.mkv', size: 70, downloaded: 21, progress: 30, fileIndex: 2, state: 'downloading', hash, parent: 'torrent' })
  expect(adapted[0].live).toBeUndefined()
})

it('uses live only as the shared stream parent; per-episode fields still come from the API', () => {
  const item: ManagerFile = { id: 'stream:' + hash + ':0', kind: 'stream', infoHash: hash, fileIndex: 0, name: 'e1.mkv', size: 40, status: 'active', downloaded: 8, progress: 0.2 }
  const adapted = adaptManagerFiles([item], [], [live(undefined as unknown as TorrentInfo['files'])], { items: [], packs: [] })
  expect(adapted[0]).toMatchObject({ name: 'e1.mkv', size: 40, downloaded: 8, progress: 20, parentName: 'Pack', state: 'downloading' })
  expect(adapted[0].live).toEqual(expect.objectContaining({ infoHash: hash }))
})

it('details swarm visibility: only confirmed parents infer a live stream (Drive orphan and parentless local never do)', () => {
  const liveT = live([])
  const mk = (over: Partial<FileRow>): FileRow => ({
    id: 'x', kind: 'local', name: 'n', parentName: 'p', hash, state: 'downloading', size: 1,
    progress: 0, parent: 'torrent', files: [], ...over,
  })
  expect(liveSwarmVisible(mk({ kind: 'stream', id: 'stream:' + hash, live: liveT }))).toBe(true) // API/stream parent
  expect(liveSwarmVisible(mk({ files: [{ ...entry(1, -2) }], live: liveT }))).toBe(true) // whole-torrent local parent
  expect(liveSwarmVisible(mk({ live: liveT }))).toBe(false) // local WITHOUT parent: same-hash live must not leak
  expect(liveSwarmVisible(mk({ kind: 'drive', id: 'drive:orphan', live: liveT }))).toBe(false) // Drive without pack/pub/node
  expect(liveSwarmVisible(mk({ kind: 'drive', id: 'pub:1', live: liveT }))).toBe(false) // publication without nodeId
  expect(liveSwarmVisible(mk({ kind: 'stream', id: 'stream:' + hash, nodes: ['d1'], live: liveT }))).toBe(false) // Drive nodes
  expect(liveSwarmVisible(mk({ files: [{ ...entry(1, 0) }], live: liveT }))).toBe(false) // file-scoped child
})

it('API tab membership mirrors the classic tabs (downloading incl. queued; completed keeps live-paused seeds)', () => {
  const row = (over: Partial<FileRow>): FileRow => ({
    id: 'x', kind: 'local', name: 'n', parentName: 'p', hash, state: 'downloading', size: 1,
    progress: 0, parent: 'torrent', files: [], ...over,
  })
  const pausedLive = { ...live([]), status: 'paused' } as TorrentInfo
  const doneLive = { ...live([]), progress: 1 } as TorrentInfo
  // LOCAL — real useDownloadsView semantics: downloading = downloading|queued
  expect(tabAdmits(row({ origin: 'downloading' }), 'downloading')).toBe(true)
  expect(tabAdmits(row({ origin: 'queued' }), 'downloading')).toBe(true)
  expect(tabAdmits(row({ origin: 'completed' }), 'downloading')).toBe(false)
  expect(tabAdmits(row({ origin: 'paused' }), 'paused')).toBe(true)
  expect(tabAdmits(row({ origin: 'completed', live: pausedLive }), 'paused')).toBe(true) // paused seed overlay
  expect(tabAdmits(row({ origin: 'completed', live: pausedLive }), 'completed')).toBe(true) // still completed
  expect(tabAdmits(row({ origin: 'completed' }), 'completed')).toBe(true)
  expect(tabAdmits(row({ origin: 'failed' }), 'failed')).toBe(true)
  // STREAM — classic torrentStatus
  expect(tabAdmits(row({ kind: 'stream', origin: 'active' }), 'downloading')).toBe(true)
  expect(tabAdmits(row({ kind: 'stream', origin: 'paused' }), 'downloading')).toBe(false)
  expect(tabAdmits(row({ kind: 'stream', origin: 'paused' }), 'paused')).toBe(true)
  expect(tabAdmits(row({ kind: 'stream', origin: 'seeding' }), 'completed')).toBe(true)
  expect(tabAdmits(row({ kind: 'stream', origin: 'complete' }), 'completed')).toBe(true)
  expect(tabAdmits(row({ kind: 'stream', origin: 'active', live: doneLive }), 'completed')).toBe(true) // finished live fallback
  // DRIVE — packsForTab/publicationsForTab: paused lists none
  expect(tabAdmits(row({ kind: 'drive', origin: 'publishing' }), 'downloading')).toBe(true)
  expect(tabAdmits(row({ kind: 'drive', origin: 'staged' }), 'downloading')).toBe(true)
  expect(tabAdmits(row({ kind: 'drive', origin: 'remote_verified' }), 'completed')).toBe(true)
  expect(tabAdmits(row({ kind: 'drive', origin: 'remote_verified' }), 'paused')).toBe(false)
  expect(tabAdmits(row({ kind: 'drive', origin: 'failed' }), 'failed')).toBe(true)
  expect(tabAdmits(row({ origin: 'downloading' }), 'all')).toBe(true)
})

it('normalizes states into the manager filter vocabulary', () => {
  expect(normalizeState('active')).toBe('downloading')
  expect(normalizeState('complete')).toBe('completed')
  expect(normalizeState('remote_verified')).toBe('completed')
  expect(normalizeState('publishing')).toBe('uploading')
  expect(normalizeState('failed')).toBe('failed')
  expect(normalizeState('paused')).toBe('paused')
  expect(normalizeState('staged')).toBe('queued') // Drive intents not yet transferring
  expect(normalizeState('remote_created')).toBe('queued')
})

it('filters flat rows by state the same way the grouped table does', () => {
  const row = (state: string): FileRow => ({ id: 'x', kind: 'local', name: 'n', parentName: 'p', hash: '', state, size: 1, progress: 0, parent: 'file', files: [] })
  expect(fileMatches(row('downloading'), 'all')).toBe(true)
  expect(fileMatches(row('downloading'), 'downloading')).toBe(true)
  expect(fileMatches(row('moving'), 'downloading')).toBe(true)
  expect(fileMatches(row('uploading'), 'downloading')).toBe(true)
  expect(fileMatches(row('completed'), 'completed')).toBe(true)
  expect(fileMatches(row('complete'), 'completed')).toBe(true)
  expect(fileMatches(row('seeding'), 'seeding')).toBe(true)
  expect(fileMatches(row('paused'), 'paused')).toBe(true)
  expect(fileMatches(row('failed'), 'failed')).toBe(true)
  expect(fileMatches(row('queued'), 'queued')).toBe(true)
  expect(fileMatches(row('downloading'), 'completed')).toBe(false)
})

it('a completed local API file mirrors the live paused/seeding swarm state', () => {
  const done = entry(8, 0, 'completed')
  const pausedLive = { ...live([]), status: 'paused' } as TorrentInfo
  const item = (status: string) => ({ id: 'local:8:0', kind: 'local' as const, infoHash: hash, name: 'done', size: 10, status, downloaded: 10, progress: 1, downloadId: 8, fileIndex: 0 })
  expect(adaptManagerFiles([item('completed')], [done], [pausedLive], { items: [], packs: [] })[0].state).toBe('paused')
  const seedingLive = { ...pausedLive, status: 'seeding' } as TorrentInfo
  expect(adaptManagerFiles([item('completed')], [done], [seedingLive], { items: [], packs: [] })[0].state).toBe('seeding')
  // Individual progress preserved even when the swarm state overlays.
  const partial = live([{ index: 0, path: 'x/done', size: 10, downloaded: 4, progress: 0.4, isVideo: true, priority: 'normal' }])
  const row = adaptManagerFiles([{ id: 'local:8:0', kind: 'local' as const, infoHash: hash, name: 'done', size: 10, status: 'downloading', downloaded: 4, progress: 0.4, downloadId: 8, fileIndex: 0 }], [entry(8, 0)], [partial], { items: [], packs: [] })[0]
  expect(row.state).toBe('downloading')
  expect(row.progress).toBe(40)
})

it('drive rows disclose the pack folder as parent and the REAL destination seed node', () => {
  const dests = [{ accountId: 'a', logicalId: 'l', label: 'Drive', seedNode: 'seed-1' }] as never[]
  const packRow = { ...pack, accountId: 'a', logicalId: 'l' } as PublicationPack
  const rows = adaptManagerFiles([{ id: 'drive:1', kind: 'drive' as const, infoHash: hash, name: 'File', size: 5, status: 'downloading', downloaded: 1, accountId: 'a', logicalId: 'l' }], [], [], { items: [], packs: [packRow] }, dests)
  expect(rows[0].parentName).toBe('Folder') // the fixture pack's folder
  expect(rows[0].seedNode).toBe('seed-1')
  const pub = { id: 'p1', name: 'PubName', accountId: 'a', logicalId: 'l', assetId: 'x', contentSize: 5, state: 'publishing', nodeId: 'n1' } as never
  const pubRows = adaptManagerFiles([{ id: 'drive:2', kind: 'drive' as const, infoHash: hash, name: 'File2', size: 5, status: 'downloading', downloaded: 1, accountId: 'a', logicalId: 'l', publicationId: 'p1' }], [], [], { items: [pub], packs: [] }, dests)
  expect(pubRows[0].parentName).toBe('PubName')
  expect(pubRows[0].seedNode).toBe('seed-1')
})

it('keeps a completed child completed in a mixed group, with only the live overlay and the archived cut', () => {
  const done = { ...entry(2, 1, 'completed'), bytesDownloaded: 1000, progress: 1 }
  const mixed = { ...content, tabDownloads: { all: [entry(1, 0), done] } } as unknown as Content
  const row = queue(mixed, scope, [])[0]
  expect(row.state).toBe('downloading') // grupo misto [baixando, concluído]
  const flat = flattenQueue([row], 'all')
  expect(flat.find(f => f.id === 'local:1:0')?.state).toBe('downloading')
  expect(flat.find(f => f.id === 'local:2:1')?.state).toBe('completed') // não herda o grupo
  // Overlay live ESPECÍFICO: torrent pausado → só o filho concluído mostra 'paused'.
  const pausedScope = trackerScope([entry(1, 0), done], [{ ...live([]), status: 'paused' } as TorrentInfo],
    { items: [], packs: [], reload: async () => {} }, '')
  const pausedFlat = flattenQueue(queue(mixed, pausedScope, []), 'all')
  expect(pausedFlat.find(f => f.id === 'local:1:0')?.state).toBe('downloading')
  expect(pausedFlat.find(f => f.id === 'local:2:1')?.state).toBe('paused')
  // Archived corta por cima de tudo.
  const archived = flattenQueue(queue(mixed, scope, []), 'archived')
  expect(archived.every(f => f.state === 'archived')).toBe(true)
})

it('fills a standalone Drive publication with progress, uploaded bytes, up rate, ETA and predictedAt', () => {
  const before = Date.now()
  const pub = {
    id: 'p1', state: 'uploading', accountId: 'a', logicalId: 'l', assetId: 'torrent:' + hash,
    name: 'Standalone', contentSize: 100, progressBytes: 50, rateBps: 5, sourceMode: 'local_seed', createdAt: '',
  } as Publication
  // Fixture isolado: sem locais/streams na fila — a linha [0] é a pub.
  const empty = { ...content, tabDownloads: { all: [] }, tabTorrents: { all: [] } } as unknown as Content
  const pubScope = trackerScope([], [], { items: [pub], packs: [], reload: async () => {} }, '')
  const row = queue(empty, pubScope, [])[0]
  const [flat] = flattenQueue([row], 'all')
  expect(flat).toMatchObject({ id: 'drive:p1', kind: 'drive', progress: 50, downloaded: 50, up: 5, rate: 5 })
  expect(flat?.down).toBeUndefined() // publicação é UPLOAD: nunca down
  expect(flat?.eta).toBe(10) // (100−50)/5 B/s
  expect(flat?.predictedAt).toBeGreaterThanOrEqual(before + 9_900)
  expect(flat?.predictedAt).toBeLessThanOrEqual(Date.now() + 10_100)
  // Sucesso REAL do Drive: remote_verified → 100%, sem ETA mesmo com rate residual.
  const donePub = { ...pub, state: 'remote_verified', progressBytes: 100, rateBps: 5 }
  const [doneFlat] = flattenQueue(
    [queue(empty, trackerScope([], [], { items: [donePub], packs: [], reload: async () => {} }, ''), [])[0]], 'all')
  expect(doneFlat).toMatchObject({ progress: 100, downloaded: 100 })
  expect(doneFlat?.eta).toBeUndefined()
  expect(doneFlat?.predictedAt).toBeUndefined()
  // Falha: normalizeState('cancelled') → 'failed' → sem ETA mesmo com rate.
  const failedPub = { ...pub, state: 'cancelled', progressBytes: 50, rateBps: 5 }
  const [failedFlat] = flattenQueue(
    [queue(empty, trackerScope([], [], { items: [failedPub], packs: [], reload: async () => {} }, ''), [])[0]], 'all')
  expect(failedFlat?.eta).toBeUndefined()
  expect(failedFlat?.predictedAt).toBeUndefined()
  // Archived: estado cortado, sem ETA.
  const [archFlat] = flattenQueue([row], 'archived')
  expect(archFlat.state).toBe('archived')
  expect(archFlat.eta).toBeUndefined()
  expect(archFlat.predictedAt).toBeUndefined()
})

it('marks a finished child as completed while its torrent is still downloading', () => {
  const done = { index: 0, path: 'Pack/done.mkv', size: 50, downloaded: 50, progress: 1, isVideo: true, priority: 'normal' }
  const info = live([done, { ...done, index: 1, path: 'Pack/next.mkv', downloaded: 0, progress: 0 }] as TorrentInfo['files'])
  const row = rows()[0]
  for (const files of [[entry(2, -2)], []]) {
    const children = flattenQueue([{ ...row, files, live: info }], 'all')
    expect(children.map(child => child.state)).toEqual(['completed', 'downloading'])
  }
})

it('keeps completion dates only for completed local downloads including whole torrents', () => {
  const completedAt = '2026-12-19T10:30:00Z'
  const files = [0, 1, -2].map((index, i) => ({
    ...entry(i + 1, index, i === 1 ? 'downloading' : 'completed'), completedAt,
  }))
  const info = live([{ index: 0, path: 'One.mkv', size: 50, downloaded: 50, progress: 1 }] as TorrentInfo['files'])
  const flat = flattenQueue([{ ...rows()[0], files, live: info }], 'all')
  expect(flat.map(f => f.completedAt)).toEqual([completedAt, undefined, completedAt])
})

it.each(['failed', 'cancelled'])('keeps %s publications out of active uploads', state => {
  const item = driveRowFromPub({ id: 'f', state, rateBps: 5, contentSize: 100, progressBytes: 50 } as Publication)
  expect(item.state).toBe('failed')
  expect(item.eta).toBeUndefined()
  expect(item.up).toBeUndefined()
})

it('distinguishes duplicate names in torrent subfolders and streams', () => {
  const paths = ['S1/01.mkv', 'S2/01.mkv', 'S2/02.mkv']
  const info = live(paths.map((path, index) => ({ path, index, size: 50, downloaded: 0, progress: 0 })) as TorrentInfo['files'])
  for (const files of [[], [entry(9, -2)], paths.map((filePath, i) => ({ ...entry(i, i), filePath }))]) {
    const flat = flattenQueue([{ ...rows()[0], files, live: info }], 'all')
    expect(flat.map(f => f.name)).toEqual(['S1/01.mkv', 'S2/01.mkv', '02.mkv'])
  }
})
