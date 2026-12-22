import { describe, expect, it } from 'vitest'
import type { DownloadEntry, TorrentInfo } from '../../../../api/client'
import type { FileRow } from '../files'
import { flattenTree, type DirNode } from '../../../../lib/fileTree'
import { buildTree, defaultOpen, fileState, folderTotals, sortTree, toggleIds, treePaths } from './model'

const row = (id: number, sourcePath: string | undefined, extra: Partial<FileRow> = {}): FileRow => ({
  id: 'local:' + id, kind: 'local', name: sourcePath?.split('/').pop() ?? 'file ' + id, parentName: 'Show', hash: 'a'.repeat(40),
  state: 'downloading', size: 100, progress: 50, parent: 'file', files: [], sourcePath, ...extra,
})
const everything = { has: () => true } as unknown as Set<string>
const outline = (root: DirNode) => flattenTree(root, everything).map(r => '  '.repeat(r.depth) + r.node.name)
const byName = (a: { name: string }, b: { name: string }) => a.name.localeCompare(b.name, undefined, { numeric: true })

describe('treePaths', () => {
  it('drops a root folder that only repeats the torrent name', () => {
    expect(treePaths([row(1, 'Show/S1/a.mkv'), row(2, 'Show/b.srt')], ['Show'])).toEqual(['S1/a.mkv', 'b.srt'])
  })
  it('keeps a shared root with another name, and a root that not every file has', () => {
    expect(treePaths([row(1, 'Season/a.mkv')], ['Show'])).toEqual(['Season/a.mkv'])
    expect(treePaths([row(1, 'Show/a.mkv'), row(2, 'Extras/b.mkv')], ['Show'])).toEqual(['Show/a.mkv', 'Extras/b.mkv'])
  })
  it('prefers the torrent-relative path over where the file is stored', () => {
    const live = { files: [{ index: 3, path: 'Show/S1/a.mkv' }] } as TorrentInfo
    expect(treePaths([row(1, '/data/bulk/ana/tv/a (renamed).mkv', { fileIndex: 3, live })], ['Show'])).toEqual(['S1/a.mkv'])
  })
  it('never shows storage folders of an absolute path', () => {
    expect(treePaths([row(1, '/data/ana/tv/Show/S1/a.mkv'), row(2, '/cache/Show/S2/b.mkv')], ['Show'])).toEqual(['S1/a.mkv', 'S2/b.mkv'])
    expect(treePaths([row(1, '/data/ana/other/S1/a.mkv'), row(2, '/data/ana/other/S2/b.mkv')], ['Show'])).toEqual(['S1/a.mkv', 'S2/b.mkv'])
    expect(treePaths([row(1, '/data/x/a.mkv'), row(2, '/mnt/y/b.mkv')], ['Show'])).toEqual(['a.mkv', 'b.mkv'])
    // A storage folder with the torrent's name above the torrent's own.
    expect(treePaths([row(1, '/data/Show/tv/Show/S1/a.mkv')], ['Show'])).toEqual(['S1/a.mkv'])
    expect(treePaths([row(1, String.raw`C:\media\Show\S1\a.mkv`)], ['Show'])).toEqual(['S1/a.mkv'])
  })
  it('uses the row name without a path, never splitting it into folders', () => {
    expect(treePaths([row(1, undefined, { name: 'AC/DC live' })], [])).toEqual(['AC∕DC live'])
  })
})

describe('buildTree and sortTree', () => {
  it('lists folders first, in natural order, at every level', () => {
    const paths = ['z.txt', 'S10/a.mkv', 'S2/ep10.mkv', 'S2/ep2.mkv', 'S2/Extras/x.mkv', 'a.txt']
    expect(outline(sortTree(buildTree(paths, ''), byName))).toEqual([
      'S2', '  Extras', '    x.mkv', '  ep2.mkv', '  ep10.mkv', 'S10', '  a.mkv', 'a.txt', 'z.txt',
    ])
  })
  it('does not merge a folder into its only child', () => {
    expect(outline(buildTree(['a/b/c.mkv'], ''))).toEqual(['a', '  b', '    c.mkv'])
  })
  it('keeps the parents of what the filter matches', () => {
    expect(outline(buildTree(['S1/one.mkv', 'S2/two.mkv', 'two.txt'], 'TWO'))).toEqual(['S2', '  two.mkv', 'two.txt'])
  })
})

describe('folderTotals', () => {
  const rows = [
    row(0, undefined, { size: 300, progress: 100 }), row(1, undefined, { size: 100, progress: 0 }), row(2, undefined, { size: 0, progress: 100 }),
  ]
  it('adds up size, bytes done, files and selection of every folder', () => {
    const root = buildTree(['S1/a', 'S1/x/b', 'c'], '')
    const totals = folderTotals(root, rows, new Set(['local:1']))
    expect(totals.get('')).toEqual({ files: 3, size: 400, progress: 75, selected: 1 })
    expect(totals.get('S1')).toEqual({ files: 2, size: 400, progress: 75, selected: 1 })
  })
  it('averages the progress when no size is known', () => {
    const root = buildTree(['a/x', 'a/y'], '')
    const unknown = [row(0, 'x', { size: 0, progress: 100 }), row(1, 'y', { size: 0, progress: 0 })]
    expect(folderTotals(root, unknown, new Set()).get('')?.progress).toBe(50)
    const empty = buildTree([], '')
    expect(folderTotals(empty, [], new Set()).get('')).toEqual({ files: 0, size: 0, progress: 0, selected: 0 })
  })
})

describe('defaultOpen', () => {
  it('opens every folder of a small torrent', () => {
    expect(defaultOpen(buildTree(['a/b/c', 'd/e'], ''), 2)).toEqual(new Set(['a', 'a/b', 'd']))
  })
  it('opens only the leading chain of lone folders of a big one', () => {
    expect(defaultOpen(buildTree(['a/b/c/1', 'a/b/d/2'], ''), 5000)).toEqual(new Set(['a', 'a/b']))
    expect(defaultOpen(buildTree(['a/1', 'b/2'], ''), 5000)).toEqual(new Set())
  })
})

it('toggleIds adds the missing ones, and removes them once all are in', () => {
  const some = toggleIds(new Set(['a', 'z']), ['a', 'b'])
  expect(some).toEqual(new Set(['a', 'z', 'b']))
  expect(toggleIds(some, ['a', 'b'])).toEqual(new Set(['z']))
  expect(toggleIds(new Set(['z']), [])).toEqual(new Set(['z']))
})

it('fileState says only what is true of the file, not of its torrent', () => {
  const state = (s: string, progress: number, files: Partial<DownloadEntry>[] = []) => fileState(row(1, 'a', { state: s, progress, files: files as DownloadEntry[] }))
  expect(state('seeding', 100)).toBe('completed')
  expect(state('paused', 100)).toBe('completed')
  expect(state('complete', 100)).toBe('completed')
  expect(state('paused', 40)).toBe('paused')
  expect(state('failed', 100)).toBe('failed')
  expect(state('moving', 100)).toBe('moving')
  expect(state('something new', 3)).toBe('queued')
})
