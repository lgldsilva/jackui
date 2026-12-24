import { describe, expect, it } from 'vitest'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { Publication, PublicationPack } from '../../../api/publication'
import { opensInGoogle, savableDownload, savablePublication } from '../../../lib/saveToDevice'
import { trackerScope } from '../../../lib/trackerScope'
import {
  commonPriority, copyValues, localOpener, menuRows, planActions, playable, promotableFiles, rowActions,
  type ActionContext, type ActionId,
} from './rowActions'
import { sharedDir, type Row } from './queue'

const hash = 'a'.repeat(40)
const dest = { accountId: 'a', logicalId: 'l', seedable: true }
const file = (extra: Partial<DownloadEntry> = {}) => ({
  id: 1, infoHash: hash, status: 'downloading', name: 'F', filePath: '/data/F.mkv', fileIndex: 0, bytesDownloaded: 5, fileSize: 10, magnet: '', ...extra,
}) as DownloadEntry
const row = (extra: Partial<Row> = {}): Row => ({
  id: 'r', name: 'R', hash, state: 'downloading', size: 10, progress: 50, down: 0, up: 0, files: [], ...extra,
})
const local = (extra: Partial<DownloadEntry> = {}, more: Partial<Row> = {}) => {
  const f = file(extra)
  return row({ state: f.status, files: [f], ...more })
}
const live = (extra: Partial<TorrentInfo> = {}) => ({ infoHash: hash, status: 'seeding', progress: 1, totalSize: 10, files: [], ...extra }) as unknown as TorrentInfo
const pack = (extra: Partial<PublicationPack> = {}) => row({ nodes: ['n'], pack: {
  ...dest, infoHash: hash, folder: 'P', total: 3, running: 0, waiting: 0, verified: 3, cancelled: 0, failed: 0, archived: 0,
  seeding: 0, seedRequested: 0, totalBytes: 1, verifiedBytes: 1, nodes: [], createdAt: '', updatedAt: '', ...extra,
} })
const pub = (extra: Partial<Publication> = {}) => row({ nodes: [], pub: {
  ...dest, id: 'p', assetId: '', state: 'remote_verified', sourceMode: 'swarm', contentSize: 1, createdAt: '', updatedAt: '', ...extra,
} as Publication })

function context(extra: Partial<ActionContext> = {}, torrents: TorrentInfo[] = [], archived = false): ActionContext {
  return {
    content: { activeTab: archived ? 'archived' : 'all', onArchiveMany: () => {}, openLocalFor: d => d.filePath.startsWith('/data') ? () => {} : undefined },
    scope: trackerScope([], torrents, { items: [], packs: [], reload: async () => {} }, ''),
    destinations: [dest], guest: false, admin: true, publishable: () => true,
    savable: ({ file: f, pub: p }) => p ? savablePublication(p) : !!f && savableDownload(f, undefined),
    opensInGoogle: p => opensInGoogle(p, [dest]), ...extra,
  }
}
const ids = (rows: Row[], c = context()) => planActions(rows, c).map(p => p.action.id)
const offers = (id: ActionId, r: Row, c = context()) => ids([r], c).includes(id)

describe('which rows each action applies to', () => {
  const stream = (extra: Partial<TorrentInfo> = {}, more: Partial<Row> = {}) => row({ live: live(extra), ...more })
  const done = { status: 'completed' as const }
  const cases: Record<ActionId, { yes: Row[]; no: Row[] }> = {
    resume: { yes: [local({ status: 'paused' }), local({ status: 'failed' }), stream({}, { state: 'paused' })], no: [local(), local(done), stream(), pack(), local({ status: 'failed', keepSeeding: true })] },
    uploadResume: { yes: [pack({ cancelled: 2 })], no: [pack(), pub({ state: 'failed', failure: 'cancelled' }), local()] },
    pause: { yes: [local(), local({ status: 'queued' }), stream()], no: [local({ status: 'paused' }), pack({ running: 1, seedRequested: 1 }), stream({}, { state: 'paused' })] },
    remove: { yes: [local(), local(done), stream()], no: [pack(), pub(), row()] },
    uploadCancel: { yes: [pack({ waiting: 1 }), pack({ running: 1 }), pub({ state: 'publishing' })], no: [pack(), pub(), local()] },
    priority: { yes: [local(), local({ status: 'paused' }), stream()], no: [local(done), row({ files: [file(), file({ id: 2 })] }), pack({ running: 1 })] },
    seed: { yes: [local(done), pub(), pack()], no: [local(), pub({ accountId: 'other' }), stream()] },
    seedStop: { yes: [pub({ seedRequested: true }), pack({ seedRequested: 1 })], no: [pub(), pack({ running: 1 }), local(done)] },
    stopRemove: { yes: [local(done)], no: [local(), row({ files: [file(done), file({ id: 2 })] }), stream(), pub()] },
    play: { yes: [local(), stream()], no: [local({ status: 'failed' }), local({ bytesDownloaded: 0 }), stream({ progress: 0 }), pack()] },
    openLocal: { yes: [local(done)], no: [local(), local({ ...done, filePath: '/cache/x' }), stream()] },
    save: { yes: [local(done), local({ ...done, fileIndex: -2 }), pub()], no: [local(), local({ ...done, keepSeeding: true }), row({ files: [file(done), file(done)] }), pub({ state: 'publishing' }), pack(), stream()] },
    openGoogle: { yes: [pub()], no: [pub({ accountId: 'other' }), pub({ state: 'publishing' }), pack(), local(done)] },
    verify: { yes: [local(done), local({ status: 'paused' })], no: [local({ status: 'moving' }), local({ ...done, keepSeeding: true }), stream(), pub()] },
    promote: { yes: [local(done)], no: [local(), local({ ...done, keepSeeding: true }), stream()] },
    publish: { yes: [local(done), local({ ...done, fileIndex: -2 }), local(done, { live: live({ files: [{}, {}] as TorrentInfo['files'] }) })],
      no: [local({ ...done, fileIndex: -2 }, { live: live({ files: [{}, {}] as TorrentInfo['files'] }) }), row({ files: [file(done), file(done)] }), pub()] },
    archive: { yes: [local(), pub()], no: [pack(), stream()] },
    unarchive: { yes: [], no: [local(), pub()] },
    copy: { yes: [local(), stream(), pack(), pub()], no: [] },
    export: { yes: [local({}, { live: live() }), stream()], no: [local(), stream({ totalSize: 0 }), pack()] },
  }

  it('covers the whole table', () => {
    expect(Object.keys(cases).sort()).toEqual(rowActions.map(a => a.id).sort())
  })
  it.each(Object.entries(cases))('%s', (id, { yes, no }) => {
    yes.forEach((r, i) => expect(offers(id as ActionId, r), `yes ${i}`).toBe(true))
    no.forEach((r, i) => expect(offers(id as ActionId, r), `no ${i}`).toBe(false))
  })
})

describe('views and roles', () => {
  const done = local({ status: 'completed' })
  it('gives guests nothing that changes state', () => {
    expect(ids([done], context({ guest: true }))).toEqual(['play', 'openLocal', 'save', 'copy'])
    expect(ids([pack({ running: 1, seedRequested: 1, cancelled: 1 })], context({ guest: true }))).toEqual(['copy'])
  })
  it('gives an archived item what its card gives', () => {
    const c = context({}, [], true)
    expect(ids([done], c)).toEqual(['remove', 'openLocal', 'save', 'unarchive', 'copy'])
    expect(ids([pub({ archivedAt: 'x', seedRequested: true })], c)).toEqual(['seedStop', 'save', 'openGoogle', 'unarchive', 'copy'])
    expect(ids([done], context({ guest: true }, [], true))).toEqual(['play', 'openLocal', 'save', 'copy'])
  })
  it('hides archiving when the page does not wire it, and the stream drop from non-admins', () => {
    const c = context({ admin: false })
    expect(offers('archive', done, { ...c, content: { ...c.content, onArchiveMany: undefined } })).toBe(false)
    expect(offers('remove', row({ live: live() }), c)).toBe(false)
    expect(offers('remove', done, c)).toBe(true)
  })
})

describe('several rows', () => {
  const active = local({}, { id: 'x' })
  const paused = local({ id: 2, status: 'paused' }, { id: 'y' })
  it('keeps every action valid for at least one row, with just those rows', () => {
    const plan = new Map(planActions([active, paused, pack()], context()).map(p => [p.action.id, p.rows.length]))
    expect([...plan]).toEqual([['resume', 1], ['pause', 1], ['remove', 2], ['priority', 2], ['seed', 1], ['verify', 2], ['archive', 2], ['copy', 3]])
  })
  it('acts on the selection when opened on a selected row or from the toolbar', () => {
    const visible = [active, paused]
    expect(menuRows(undefined, visible, visible)).toEqual([])
    expect(menuRows({}, visible, [paused])).toEqual([paused])
    expect(menuRows({ id: 'x' }, visible, visible)).toEqual(visible)
    expect(menuRows({ id: 'x' }, visible, [paused])).toEqual([active])
    expect(menuRows({ id: 'gone' }, visible, [])).toEqual([])
  })
  it('reports a priority only when every row shares it', () => {
    const high = local({ priority: 'high' })
    expect(commonPriority([active])).toBe('normal')
    expect(commonPriority([high, high])).toBe('high')
    expect(commonPriority([high, active])).toBeUndefined()
    expect(commonPriority([row({ live: live({ priority: 'low' }) })])).toBe('low')
  })
})

describe('targets inside a row', () => {
  const files = [
    file({ id: 10, filePath: '/data/S/E10.mkv', status: 'completed' }), file({ id: 2, filePath: '/data/S/E2.mkv', status: 'completed', keepSeeding: true }),
    file({ id: 1, filePath: '/data/S/E1.mkv', bytesDownloaded: 0 }), file({ id: 3, filePath: '/data/S/E3.mkv', archivedAt: 'x' }),
  ]
  it('plays the first file, in natural order, that has data', () => {
    expect(playable(row({ files }))?.id).toBe(2)
    expect(playable(row())).toBeUndefined()
  })
  it('opens the first completed file that lives under a mount', () => {
    const asked: number[] = []
    const open = () => {}
    expect(localOpener(row({ files }), { openLocalFor: d => { asked.push(d.id); return d.id === 2 ? open : undefined } })).toBe(open)
    expect(asked).toEqual([10, 2])
  })
  it('promotes completed files but never a Drive seed', () => {
    expect(promotableFiles(row({ files })).map(d => d.id)).toEqual([10])
  })
})

describe('copied values', () => {
  it('lists one value per row and drops blanks and duplicates', () => {
    const rows = [local(), row({ id: '2', name: 'S', hash: '' }), local()]
    expect(copyValues(rows, 'name')).toEqual(['R', 'S'])
    expect(copyValues(rows, 'hash')).toEqual([hash])
    expect(copyValues(rows, 'path')).toEqual(['/data/F.mkv'])
  })
  it('never copies an indexer link nor the trackers of the live swarm', () => {
    const bare = `magnet:?xt=urn:btih:${hash}&dn=R%20%26%20S`
    const named = { name: 'R & S', live: live({ trackers: ['https://t.test/passkey'] }) }
    expect(copyValues([local({ magnet: 'http://jackett:9117/dl/x?apikey=1' }, named)], 'magnet')).toEqual([bare])
    expect(copyValues([row(named)], 'magnet')).toEqual([bare])
    expect(copyValues([local({ magnet: 'magnet:?xt=own' })], 'magnet')).toEqual(['magnet:?xt=own'])
    expect(copyValues([row({ hash: '' })], 'magnet')).toEqual([])
  })
  it('uses the folder every file of a group shares', () => {
    expect(copyValues([row({ files: [file({ filePath: '/d/S/a/1' }), file({ filePath: '/d/S/b/2' })] })], 'path')).toEqual(['/d/S'])
    expect(sharedDir([file({ filePath: '/d/x' }), file({ filePath: 'bare' })])).toBe('')
    expect(sharedDir([file({ filePath: String.raw`C:\S\1` })])).toBe('C:/S')
    expect(copyValues([local({ filePath: undefined })], 'path')).toEqual([])
  })
})
