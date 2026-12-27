import { describe, expect, it, vi } from 'vitest'
import type { DownloadEntry, TorrentInfo } from '../../../../api/client'
import type { Publication } from '../../../../api/publication'
import { ownsFile } from '../../../../lib/saveToDevice'
import type { FileRow } from '../files'
import { fileNotes, openAction, planFileActions, playEntry, type FileActionContext } from './fileActions'

const hash = 'a'.repeat(40)
const entry = (extra: Partial<DownloadEntry> = {}) => ({
  id: 7, userId: 1, infoHash: hash, fileIndex: 0, filePath: 'Show/a.mkv', fileSize: 100, name: 'Show', magnet: 'magnet:?x',
  status: 'downloading', bytesDownloaded: 50, progress: 0.5, ...extra,
}) as DownloadEntry
const row = (d: DownloadEntry | undefined, extra: Partial<FileRow> = {}): FileRow => ({
  id: 'local:7:0', kind: 'local', name: 'a.mkv', parentName: 'Show', hash, state: d?.status ?? 'downloading', size: 100, progress: 50,
  downloaded: 50, fileIndex: 0, sourcePath: 'Show/a.mkv', parent: 'file', files: d ? [d] : [], ...extra,
})
const live = { infoHash: hash, name: 'Show', status: 'downloading', progress: 0.5, files: [{}, {}] } as TorrentInfo
const whole = (extra: Partial<DownloadEntry> = {}) => row(entry({ fileIndex: -2, ...extra }), { parent: 'torrent', live })
const stream = (extra: Partial<TorrentInfo> = {}) => row(undefined, { kind: 'stream', parent: 'torrent', live: { ...live, ...extra } })
const pub = (extra: Partial<Publication> = {}) => row(undefined, {
  kind: 'drive', parent: 'pack', pub: { id: 'p', state: 'publishing', sourceMode: 'swarm', contentSize: 100, ...extra } as Publication,
})

const context = (extra: Partial<FileActionContext> = {}): FileActionContext => ({
  content: { activeTab: 'all', onArchiveMany: vi.fn(), openLocalFor: () => vi.fn() }, readonly: false, files: 3,
  publishable: d => d.status === 'completed', seedable: () => true, savable: () => false, opensInGoogle: () => false, ...extra,
})
const ids = (r: FileRow, c = context()) => planFileActions(r, c).map(a => a.id)
const whom = (r: FileRow, c = context()) => Object.fromEntries(planFileActions(r, c).map(a => [a.id, a.target]))

describe('saving to this device', () => {
  const c = context({ readonly: true, savable: d => !d || ownsFile(d, 1), opensInGoogle: p => p.state === 'remote_verified' })
  const saves = (r: FileRow) => ids(r, c).includes('save')
  it.each([
    ['a finished download', row(entry({ status: 'completed' }), { progress: 100 }), true],
    ['one still arriving', row(entry()), false],
    ['a whole file of an unfinished torrent', whole(), false],
    ['the same file once complete', { ...whole(), progress: 100, fileIndex: 1 }, true],
    ['a complete file without a download', { ...stream(), progress: 100 }, true],
    ['a file whose place in the torrent is unknown', { ...stream(), progress: 100, fileIndex: undefined }, false],
    ['a failed one', row(entry({ status: 'failed' }), { progress: 100 }), false],
    ['another user\'s', row(entry({ status: 'completed', userId: 2 }), { progress: 100 }), false],
    ['one read back from Drive', row(entry({ status: 'completed', keepSeeding: true }), { progress: 100 }), false],
    ['a published one', pub({ state: 'remote_verified' }), true],
    ['one still being sent', pub(), false],
  ])('%s', (_, r, expected) => expect(saves(r)).toBe(expected))
  it('is offered by what the user may do', () => {
    const none = context({ savable: () => false })
    expect(ids(row(entry({ status: 'completed' }), { progress: 100 }), none)).not.toContain('save')
    expect(ids(pub({ state: 'remote_verified' }), c)).toEqual(['save', 'openGoogle', 'copy'])
  })
})

describe('parity with the per-file cards this menu replaced', () => {
  it.each([
    ['downloading', ['play', 'inspect', 'copy', 'pause', 'priority', 'archive', 'remove']],
    ['queued', ['play', 'inspect', 'copy', 'pause', 'priority', 'archive', 'remove']],
    ['paused', ['play', 'inspect', 'copy', 'resume', 'archive', 'remove']],
    ['failed', ['inspect', 'copy', 'retry', 'archive', 'remove']],
    ['moving', ['play', 'inspect', 'copy', 'archive', 'remove']],
    ['completed', ['play', 'openLocal', 'inspect', 'copy', 'promote', 'publish', 'archive', 'stopRemove', 'remove']],
  ])('offers a %s file its actions', (status, expected) => {
    expect(ids(row(entry({ status: status as DownloadEntry['status'] })))).toEqual(expected)
  })
  it('never promotes a seed read back from Drive, and archives only where the page allows it', () => {
    const c = context({ content: { activeTab: 'all', openLocalFor: () => undefined }, publishable: () => false })
    expect(ids(row(entry({ status: 'completed', keepSeeding: true })), c)).toEqual(['play', 'inspect', 'copy', 'stopRemove', 'remove'])
  })
  it.each([['a.mkv', true], ['a.FLAC', true], ['a.pt-BR.srt', false], ['capa.jpg', false], ['leia-me.txt', false]])('plays only what the player opens: %s', (name, plays) => {
    const own = row(entry(), { name, sourcePath: 'Show/' + name })
    const inWhole = { ...whole(), name, sourcePath: 'Show/' + name, fileIndex: 1 }
    const inStream = { ...stream(), name, sourcePath: 'Show/' + name }
    for (const r of [own, inWhole, inStream]) expect(ids(r).includes('play')).toBe(plays)
  })
  it('keeps play while the file behind the row is not known yet', () => {
    expect(ids(row(entry({ fileIndex: -1 }), { name: 'Show', sourcePath: undefined, fileIndex: undefined }))).toContain('play')
    expect(ids(row(entry(), { name: 'Show', sourcePath: undefined }))).toContain('play')
  })
  it('has nothing to play before the first byte', () => {
    expect(ids(row(entry({ bytesDownloaded: 0 }), { downloaded: 0, progress: 0 }))).not.toContain('play')
  })
})

describe('actions that reach the whole torrent', () => {
  it('are grouped and named as such on a whole-torrent download', () => {
    expect(whom(whole())).toEqual({
      play: 'file', copy: 'file', inspect: 'torrent', pause: 'torrent', priority: 'torrent', archive: 'torrent',
    })
    expect(planFileActions(whole(), context()).find(a => a.id === 'pause')?.label).toBe('downloads.page.pauseTorrent')
  })
  it('never remove the torrent from the menu of one of its files', () => {
    for (const status of ['downloading', 'completed', 'failed'] as const) {
      expect(ids(whole({ status }))).not.toEqual(expect.arrayContaining(['remove']))
      expect(ids(whole({ status }))).not.toEqual(expect.arrayContaining(['stopRemove']))
    }
  })
  it('publish a whole-torrent download only when it has a single file', () => {
    expect(ids(whole({ status: 'completed' }))).not.toContain('publish')
    const single = { ...whole({ status: 'completed' }), live: { ...live, files: [{}] } as TorrentInfo }
    expect(ids(single)).toContain('publish')
  })
  it('include the queue priority of a single file: the queue ranks torrents', () => {
    expect(whom(row(entry())).priority).toBe('torrent')
    expect(whom(row(entry())).pause).toBe('file')
  })
  it('warn that stopping or removing one seeding file also stops the seed of the others', () => {
    const notes = (files: number) => Object.fromEntries(planFileActions(row(entry({ status: 'completed' })), context({ files })).map(a => [a.id, a.note]))
    expect(notes(3)).toMatchObject({ stopRemove: 'manager.tree.stopsSeed', remove: 'manager.tree.mayStopSeed' })
    expect(notes(1).stopRemove).toBeUndefined()
    expect(notes(1).remove).toBeUndefined()
  })
  it('cover a live stream, which has no pause once complete', () => {
    expect(whom(stream())).toEqual({ play: 'file', copy: 'file', pause: 'torrent', priority: 'torrent' })
    expect(ids(stream({ status: 'paused' }))).toEqual(['play', 'copy', 'resume', 'priority'])
    expect(ids(stream({ status: 'complete' }))).toEqual(['play', 'copy', 'priority'])
    expect(ids(stream({ status: undefined }))).toContain('pause')
    expect(ids({ ...stream(), fileIndex: undefined })).toContain('play')
  })
})

describe('Drive publication', () => {
  it('cancels, seeds, stops the seed and archives like its card', () => {
    expect(ids(pub())).toEqual(['copy', 'seedStart', 'archive', 'uploadCancel'])
    expect(ids(pub({ state: 'remote_verified', seedRequested: true }))).toEqual(['copy', 'seedStop', 'archive'])
    expect(ids(pub({ state: 'remote_verified' }), context({ seedable: () => false }))).toEqual(['copy', 'archive'])
  })
})

it('a read-only list only opens things, and plays nothing once archived', () => {
  const done = row(entry({ status: 'completed' }))
  expect(ids(done, context({ readonly: true }))).toEqual(['play', 'openLocal', 'inspect', 'copy'])
  const archived = context({ readonly: true })
  expect(ids(row(entry({ status: 'completed', archivedAt: '2026-01-01' })), archived)).toEqual(['openLocal', 'inspect', 'copy'])
  expect(ids(pub(), context({ readonly: true }))).toEqual(['copy'])
})

describe('playEntry', () => {
  it('plays exactly the chosen file of a whole torrent', () => {
    expect(playEntry(row(entry({ fileIndex: -2, filePath: '/data/Show' }), { parent: 'torrent', fileIndex: 5, sourcePath: 'Show/b.mkv' })))
      .toMatchObject({ id: 7, fileIndex: 5, filePath: 'Show/b.mkv', magnet: 'magnet:?x' })
  })
  it('keeps the download as it is for a file of its own, or before the file list is known', () => {
    const d = entry()
    expect(playEntry(row(d))).toBe(d)
    expect(playEntry(row(d, { parent: 'torrent', fileIndex: undefined }))).toBe(d)
  })
  it('builds one for a stream from its hash', () => {
    expect(playEntry(row(undefined, { kind: 'stream', parent: 'torrent', fileIndex: 2 })))
      .toMatchObject({ infoHash: hash, fileIndex: 2, magnet: 'magnet:?xt=urn:btih:' + hash, name: 'Show' })
    expect(playEntry(row(undefined, { fileIndex: undefined }))).toBeUndefined()
  })
})

describe('fileNotes', () => {
  const texts = (r: FileRow) => fileNotes(r).map(n => n.text ?? n.key)
  it('says why a file is not moving', () => {
    expect(texts(row(entry({ status: 'failed', error: 'no peers' })))).toEqual(['no peers'])
    expect(fileNotes(row(entry({ status: 'queued', queuePosition: 4 })))).toEqual([{ key: 'downloads.page.queuePosition', values: { n: 4 } }])
    expect(texts(row(entry({ error: 'old one' })))).toEqual([])
  })
  it('says what happened to a publication and its seed', () => {
    expect(texts(pub({ state: 'failed', failure: 'private tracker: refused' }))).toEqual(['publication.errors.protected'])
    expect(texts(pub({ state: 'failed', failure: 'quota', seedError: 'gone' }))).toEqual(['quota', 'publication.seed.failed'])
    expect(texts(pub({ state: 'failed', failure: 'cancelled' }))).toEqual(['publication.cancelled'])
    expect(texts(pub({ state: 'remote_verified', seedRequested: true }))).toEqual(['publication.seed.waiting'])
    expect(texts(stream())).toEqual([])
  })
})

describe('opening a file', () => {
  const done = (name: string, extra: Partial<FileRow> = {}, d: Partial<DownloadEntry> = {}) =>
    row(entry({ status: 'completed', progress: 1, ...d }), { name, sourcePath: 'Show/' + name, progress: 100, ...extra })
  it.each([['a.mkv', 'play'], ['a.flac', 'play'], ['capa.jpg', 'view'], ['a.srt', 'view'], ['a.pdf', 'view'], ['a.zip', 'view'], ['setup.exe', undefined]])(
    '%s: %s', (name, how) => expect(openAction(done(name))).toBe(how))
  it('plays while it downloads, but only shows what is complete and at rest', () => {
    expect(openAction(row(entry()))).toBe('play')
    expect(openAction(done('capa.jpg', { progress: 99.9 }))).toBeUndefined()
    expect(openAction(done('capa.jpg', {}, { status: 'moving' }))).toBeUndefined()
    expect(openAction(done('capa.jpg', {}, { status: 'failed' }))).toBeUndefined()
  })
  it('needs a real file of the torrent, on this server', () => {
    expect(openAction(done('capa.jpg', { fileIndex: undefined }))).toBe('play') // unknown yet: the server picks it
    expect(openAction(done('capa.jpg', { fileIndex: -2 }))).toBeUndefined()
    expect(openAction(done('capa.jpg', { hash: '' }))).toBeUndefined()
    expect(openAction({ ...pub(), name: 'capa.jpg', sourcePath: 'capa.jpg', progress: 100 })).toBeUndefined()
  })
  it('works on one file of a whole torrent, and for a guest', () => {
    const r = { ...whole(), name: 'capa.jpg', sourcePath: 'Show/capa.jpg', fileIndex: 1, progress: 100 }
    expect(openAction(r)).toBe('view')
    expect(whom(r).view).toBe('file')
    expect(ids(done('capa.jpg'), context({ readonly: true }))).toContain('view')
  })
})
