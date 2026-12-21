// Edge-branch coverage for files.ts (flat files view model): status
// normalization, basename derivation, live-metadata fallbacks, Drive
// pack/publication rows, API adaptation orphans and tab/membership cuts.
// Complements files.test.ts with the branches its scenarios never reach.

import { expect, it } from 'vitest'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { Publication, PublicationDestination, PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import { adaptManagerFiles, flattenQueue, fileMatches, normalizeState, scopeHashes, tabAdmits, type FileRow, type ManagerFile } from './files'
import type { Row } from './queue'

const hash = 'b'.repeat(40)
const hash2 = 'f'.repeat(40)

type LiveFile = TorrentInfo['files'][number]

const entry = (over: Partial<DownloadEntry> = {}): DownloadEntry =>
  ({ id: 1, infoHash: hash, fileIndex: 0, name: 'Single', status: 'downloading', fileSize: 1000, bytesDownloaded: 400, progress: 0.4, ...over }) as unknown as DownloadEntry

const liveFile = (over: Record<string, unknown> = {}): LiveFile =>
  ({ index: 0, path: 'Pack/a.mkv', size: 900, downloaded: 300, progress: 0.3, isVideo: true, priority: 'normal', ...over }) as unknown as LiveFile

const live = (over: Record<string, unknown> = {}, files?: TorrentInfo['files']): TorrentInfo =>
  ({ infoHash: hash, name: 'Pack', status: 'downloading', progress: 0.4, files: files ?? [liveFile()], downRate: 10, upRate: 4, seeders: 2, activePeers: 5, trackers: [], ...over }) as unknown as TorrentInfo

const pack = {
  infoHash: hash2, accountId: 'acc', logicalId: 'dir', folder: 'Folder', total: 1, running: 1, waiting: 0, verified: 0,
  cancelled: 0, failed: 0, archived: 0, totalBytes: 900, verifiedBytes: 300, seedRequested: 0, seeding: 0,
  rateBps: 7, nodes: ['Drive1'], createdAt: '', updatedAt: '',
} satisfies PublicationPack

const pub = (over: Partial<Publication> = {}): Publication =>
  ({ id: 'p1', state: 'uploading', accountId: 'acc', logicalId: 'dir', assetId: 'torrent:' + hash + ':0', contentSize: 500, name: 'Remote', sourceMode: 'swarm', createdAt: '', updatedAt: '', ...over }) as Publication

/** Hand-built grouped row so flattenQueue edge branches are reachable
 * directly (queue() cannot produce a row without pack/pub/live). */
const row = (over: Partial<Row> = {}): Row =>
  ({ id: 'r', name: 'Row', hash, state: 'downloading', size: 100, progress: 10, down: 1, up: undefined, files: [], ...over }) as Row

const fileRow = (over: Partial<FileRow> = {}): FileRow =>
  ({ id: 'x', kind: 'local', name: 'n', parentName: 'p', hash, state: 'downloading', size: 1, progress: 0, parent: 'torrent', files: [], ...over })

it.each<[string, string]>([
  ['active', 'downloading'], ['complete', 'completed'], ['remote_verified', 'completed'], ['verified', 'completed'],
  ['publishing', 'uploading'], ['staged', 'queued'], ['remote_created', 'queued'], ['cancelled', 'failed'],
  ['completed', 'completed'], // DRIVE_DONE default branch
  ['running', 'uploading'], ['pending', 'uploading'], // DRIVE_ACTIVE default branch
  ['paused', 'paused'], ['mystery', 'mystery'], // plain passthrough
])('normalizeState(%s) → %s', (status: string, expected: string) => {
  expect(normalizeState(status)).toBe(expected)
})

it('derives basenames from windows, slash-less and trailing-slash paths', () => {
  const flat = flattenQueue([
    row({ live: live({}, [liveFile({ path: 'C:\\dir\\a.mkv' })]) }),
    row({ id: 'r2', live: live({}, [liveFile({ path: 'plain.mkv' })]) }),
    row({ id: 'r3', live: live({}, [liveFile({ path: 'dir/' })]) }),
  ], 'all')
  expect(flat.map(r => r.name)).toEqual(['a.mkv', 'plain.mkv', 'dir/'])
})

it('streams without status derive their state from progress and fall back to torrent size', () => {
  const done = flattenQueue([row({ live: live({ status: undefined, progress: 1, totalSize: 900 }, [liveFile({ size: undefined })]) })], 'all')
  expect(done[0]).toMatchObject({ id: 'stream:' + hash + ':0', state: 'complete', size: 900, progress: 30 })
  const partial = flattenQueue([row({ live: live({ status: undefined, progress: 0.5, totalSize: 900, files: [] }) })], 'all')
  expect(partial[0]).toMatchObject({ id: 'stream:' + hash, state: 'downloading', size: 900, progress: 50 }) // fileless: torrent-level fields
})

it('labels expanded whole-torrent children with the download name when the live torrent has none', () => {
  const d = entry({ id: 2, fileIndex: -2, name: 'Whole' })
  const flat = flattenQueue([row({ files: [d], live: live({ name: undefined }, [liveFile({ path: 'Pack/a.mkv', index: 0 })]) })], 'all')
  expect(flat[0]).toMatchObject({ id: 'local:2:0', parentName: 'Whole', parent: 'torrent' })
})

it('keeps the parent risk flag on flattened local rows', () => {
  const flat = flattenQueue([row({ files: [entry({ status: 'completed' })], risk: true })], 'all')
  expect(flat[0]?.risk).toBe(true)
})

it('joins API local items onto legacy rows keeping path-derived names and legacy scope', () => {
  const withPath = entry({ id: 5, fileIndex: 0, name: 'WrongName', filePath: '/data/movies/real.mkv' })
  const noIndex = entry({ id: 6, fileIndex: undefined, name: 'NoIdx' })
  const items: ManagerFile[] = [
    { id: 'local:5:0', kind: 'local', downloadId: 5, infoHash: hash, fileIndex: 0, name: 'real.mkv', size: 10, status: 'downloading', downloaded: 2, progress: 0.2 },
    { id: 'local:6', kind: 'local', downloadId: 6, infoHash: hash, name: 'NoIdx', size: 10, status: 'downloading' },
  ]
  const adapted = adaptManagerFiles(items, [withPath, noIndex], [], { items: [], packs: [] })
  expect(adapted[0]).toMatchObject({ id: 'local:5:0', name: 'real.mkv', parent: 'file', files: [withPath] })
  expect(adapted[1]).toMatchObject({ id: 'local:6', parent: 'torrent', files: [noIndex], fileIndex: undefined })
})

it('treats API local items without a resolvable parent as torrent-scoped and mirrors the live swarm', () => {
  const items: ManagerFile[] = [
    { id: 'local:7', kind: 'local', infoHash: hash, name: 'Orphan', size: 10, status: 'completed', completedAt: 't' },
    { id: 'local:8', kind: 'local', downloadId: 99, infoHash: hash, name: 'Stale', size: 10, status: 'downloading' },
  ]
  const adapted = adaptManagerFiles(items, [], [live({ status: 'seeding' })], { items: [], packs: [] })
  expect(adapted[0]).toMatchObject({ parent: 'torrent', files: [], state: 'seeding', origin: 'completed', completedAt: 't' }) // completed + live seeding shows the swarm state
  expect(adapted[1]).toMatchObject({ parent: 'torrent', files: [], state: 'downloading' })
})

it('completed legacy rows mirror the live swarm state and keep the group state otherwise', () => {
  const stateOf = (dStatus: string, rOver: Partial<Row>) =>
    flattenQueue([row({ files: [entry({ status: dStatus as DownloadEntry['status'] })], ...rOver })], 'all')[0]?.state
  expect(stateOf('completed', { live: live({ status: 'seeding' }) })).toBe('seeding')
  expect(stateOf('completed', { live: live({ status: 'paused' }) })).toBe('paused')
  expect(stateOf('completed', { state: 'completed', live: live({ status: 'downloading' }) })).toBe('completed')
  expect(stateOf('downloading', { state: 'downloading', live: live({ status: 'seeding' }) })).toBe('downloading')
  expect(flattenQueue([row({ files: [entry()] })], 'archived')[0]?.state).toBe('archived')
})

it('drive rows take the archived state from pack or publication parents and keep seed nodes', () => {
  const withPack = flattenQueue([row({ pack, hash: hash2, state: 'uploading', seedNode: 'n1' })], 'archived')
  expect(withPack[0]).toMatchObject({ kind: 'drive', state: 'archived', id: 'drive:pack:' + hash2 + '\u0000acc\u0000dir', seedNode: 'n1', risk: undefined })
  const withPub = flattenQueue([row({ pub: pub({ nodeId: 'node1' }), state: 'uploading', seedNode: 'n2' })], 'archived')
  expect(withPub[0]).toMatchObject({ kind: 'drive', state: 'archived', id: 'drive:p1', nodes: ['node1'], seedNode: 'n2' })
  const liveTab = flattenQueue([row({ pub: pub(), state: 'uploading' })], 'all')
  expect(liveTab[0]).toMatchObject({ state: 'uploading' })
})

it('builds publication rows from the intent: name/hash/state/progress/node variants', () => {
  const mk = (over: Partial<Publication>, rState = 'downloading') => flattenQueue([row({ pub: pub(over), state: rState })], 'all')[0] as FileRow
  expect(mk({}).hash).toBe(hash) // torrent: asset → info hash
  expect(mk({ assetId: 'asset-9' }).hash).toBe('') // non-torrent asset yields no hash
  expect(mk({ name: '' }).name).toBe('torrent:' + hash + ':0') // falls back to the asset id
  // progress mirrors the intent: done → 100, running → 0 (the tab state comes from the row)
  expect(mk({ state: 'remote_verified' }, 'completed')).toMatchObject({ state: 'completed', progress: 100 })
  expect(mk({ state: 'uploading' })).toMatchObject({ progress: 0 })
  expect(mk({ nodeId: undefined }).nodes).toBeUndefined()
  expect(mk({ nodeId: 'node9' }).nodes).toEqual(['node9'])
})

it('drops stream rows without live metadata from the legacy flatten', () => {
  expect(flattenQueue([row({ live: undefined })], 'all')).toEqual([])
})

it('adapts drive progress from progressBytes, its own progress or the completed shortcut', () => {
  const adapt = (it: ManagerFile) => adaptManagerFiles([it], [], [], { items: [], packs: [] })[0]?.progress
  expect(adapt({ id: 'd1', kind: 'drive', infoHash: hash, name: 'D', size: 200, status: 'uploading', progress: 0.5 })).toBe(50)
  expect(adapt({ id: 'd2', kind: 'drive', infoHash: hash, name: 'D', size: 200, status: 'uploading', progressBytes: 50, progress: 0.5 })).toBe(25)
  expect(adapt({ id: 'd3', kind: 'drive', infoHash: hash, name: 'D', size: 200, status: 'uploading' })).toBe(0)
  expect(adapt({ id: 'd4', kind: 'drive', infoHash: hash, name: 'D', size: 0, status: 'uploading', progress: 0.4 })).toBe(40)
  expect(adapt({ id: 'd5', kind: 'drive', infoHash: hash, name: 'D', size: 200, status: 'remote_verified', progressBytes: 10 })).toBe(100)
})

it('joins API drive items to their publication intent and destination seed node', () => {
  const item: ManagerFile = { id: 'drive:p1', kind: 'drive', publicationId: 'p1', infoHash: hash, name: 'RemoteFile', size: 500, status: 'uploading', progressBytes: 100, rateBps: 12, accountId: 'acc', logicalId: 'dir' }
  const destinations = [{ accountId: 'acc', logicalId: 'dir', seedNode: 'home' }] as PublicationDestination[]
  const intent = pub({ name: '', nodeId: 'node1' })
  const adapted = adaptManagerFiles([item], [], [], { items: [intent], packs: [] }, destinations)
  expect(adapted[0]).toMatchObject({
    id: 'drive:p1', parentName: 'RemoteFile', state: 'uploading', origin: 'uploading', rate: 12,
    progress: 20, downloaded: 100, nodes: ['node1'], seedNode: 'home', pub: intent,
  })
  expect(adapted[0]?.up).toBeUndefined() // rateBps becomes `rate`; the upload decoration belongs to the hook
})

it('adapts stream rows from sparse API fields alone', () => {
  const adapted = adaptManagerFiles([{ id: 'stream:' + hash + ':0', kind: 'stream', infoHash: hash, name: 's.mkv', size: 10, status: 'paused' }], [], [], { items: [], packs: [] })
  expect(adapted[0]).toMatchObject({ state: 'paused', origin: 'paused', parentName: 's.mkv', progress: 0, downloaded: undefined, live: undefined })
})

it.each<[string, string, string, boolean]>([
  ['drive', 'paused', 'uploading', false],
  ['drive', 'downloading', 'uploading', true],
  ['drive', 'downloading', 'verified', false],
  ['drive', 'completed', 'remote_verified', true],
  ['drive', 'completed', 'uploading', false],
  ['drive', 'failed', 'failed', true],
  ['drive', 'failed', 'cancelled', true],
  ['drive', 'failed', 'uploading', false],
  ['stream', 'downloading', 'downloading', true],
  ['stream', 'completed', 'seeding', true],
  ['stream', 'completed', 'active', false],
  ['stream', 'paused', 'paused', true],
  ['stream', 'paused', 'active', false],
  ['local', 'paused', 'completed', true],
  ['local', 'failed', 'cancelled', true],
  ['local', 'completed', 'completed', true],
  ['local', 'completed', 'downloading', false],
  ['local', 'downloading', 'queued', true],
  ['local', 'search', 'downloading', true],
])('tabAdmits %s/%s with origin %s → %s', (kind: string, tab: string, origin: string, expected: boolean) => {
  const liveMeta: TorrentInfo | undefined = tab === 'paused' && kind === 'local' ? ({ status: 'paused' } as TorrentInfo) : undefined
  expect(tabAdmits(fileRow({ kind: kind as FileRow['kind'], origin, state: origin, live: liveMeta }), tab)).toBe(expected)
})

it('a finished live torrent puts an active stream row in the completed tab', () => {
  const finished = fileRow({ kind: 'stream', origin: 'active', state: 'downloading', live: { progress: 1 } as TorrentInfo })
  const early = fileRow({ kind: 'stream', origin: 'active', state: 'downloading', live: { progress: 0.2 } as TorrentInfo })
  expect(tabAdmits(finished, 'completed')).toBe(true)
  expect(tabAdmits(early, 'completed')).toBe(false)
})

it('rows without origin fall back to their normalized state for tab membership', () => {
  expect(tabAdmits(fileRow({ state: 'downloading' }), 'downloading')).toBe(true)
  expect(tabAdmits(fileRow({ state: 'downloading' }), 'completed')).toBe(false)
})

it.each<[string, Partial<FileRow>, boolean]>([
  ['risk', { risk: true }, true],
  ['risk', {}, false],
  ['seeding', { state: 'seeding' }, true],
  ['seeding', { pack: { seeding: 1 } as FileRow['pack'] }, true],
  ['seeding', { pub: { seeding: true } as FileRow['pub'] }, true],
  ['seeding', {}, false],
  ['downloading', { state: 'moving' }, true],
  ['downloading', { state: 'uploading' }, true],
  ['completed', { state: 'complete' }, true],
  ['paused', { state: 'paused' }, true],
])('fileMatches %s', (state: string, over: Partial<FileRow>, expected: boolean) => {
  expect(fileMatches(fileRow(over), state)).toBe(expected)
})

it('collects scope hashes lowercased and skips assets without a torrent hash', () => {
  const s = trackerScope(
    [entry({ infoHash: hash.toUpperCase() })], [live()],
    { items: [pub({ assetId: 'asset-9' })], packs: [pack], reload: async () => {} }, '',
  )
  const hashes = scopeHashes(s)
  expect(hashes.has(hash)).toBe(true) // uppercase legacy row folded in
  expect([...hashes].sort()).toEqual([hash, hash2]) // exactly the real hashes — 'asset-9' (→ '') skipped
})
