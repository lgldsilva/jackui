import { beforeAll, describe, expect, it } from 'vitest'
import { render } from '@testing-library/react'
import type { DownloadEntry } from '../../../api/client'
import i18n from '../../../lib/i18n'
import { columnOf, columns, type Column } from './columns'
import { queue, type Content, type Row, type Scope } from './queue'
import { nextSort, sortRows, validSort, type Sort } from './sort'
import { moveColumn, restoreLayout } from './useTablePrefs'

const row = (name: string, over: Partial<Row> = {}): Row =>
  ({ id: name, name, hash: 'h', state: 'downloading', size: 1000, progress: 25, down: undefined, up: undefined, files: [], ...over })
const file = (over: Partial<DownloadEntry>) => over as DownloadEntry
const cell = (id: Column, r: Row) => render(<>{columnOf(id).render(r, i18n.t)}</>).container.textContent

beforeAll(async () => { await i18n.changeLanguage('en') })

describe('cells', () => {
  it('shows a dash for everything unknown, never a zero', () => {
    const blank = row('a', { size: 0 })
    for (const c of columns.filter(({ id }) => !['name', 'progress', 'state', 'hash'].includes(id))) {
      expect(cell(c.id, blank), c.id).toBe('—')
      expect(c.value(blank), c.id).toBeUndefined()
    }
  })

  it('shows the facts of the whole torrent', () => {
    const r = row('a', {
      files: [file({ filePath: 'pack/s1/a.mkv', category: 'tv/anime', queuePosition: 4 }), file({ filePath: 'pack/s1/b.mkv', queuePosition: 2 })],
      ratio: 9, progress: 99.96,
      stats: {
        connectedSeeds: 3, swarmSeeds: 40, connectedPeers: 0, totalDownloaded: 2048, totalUploaded: 1024, activeSeconds: 7200, seedingSeconds: 3600,
        private: true, addedAt: '2026-12-01T10:00:00Z', lastActivityAt: 'broken',
      },
    })
    expect(['queue', 'seeds', 'peers', 'ratio', 'category', 'path', 'private', 'activeTime'].map(id => cell(id as Column, r)))
      .toEqual(['2', '3 (40)', '0', '0.50', 'tv/anime', 'pack/s1', 'Yes', '2h (seeded for 1h)'])
    expect(cell('progress', r)).toBe('99.9%')
    expect(columnOf('added').value(r)).toBe(Date.parse('2026-12-01T10:00:00Z'))
    expect(columnOf('lastActivity').value(r)).toBeUndefined()
  })

  it('splits the size in done and remaining, and names only the host of a tracker', () => {
    const r = row('a', { files: [file({ magnet: 'magnet:?xt=urn:btih:h&tr=https%3A%2F%2Ft.example%2Fpasskey123%2Fannounce' })] })
    expect(columnOf('done').value(r)).toBe(250)
    expect(columnOf('remaining').value(r)).toBe(750)
    expect(cell('tracker', r)).toContain('t.example')
    expect(cell('tracker', r)).not.toContain('passkey123')
  })
})

it('uses the exact transferred bytes for Drive pack columns and ETA below one percent', () => {
  const mib = 1024 ** 2
  const pack = { infoHash: 'h', folder: 'Show', running: 1, waiting: 0, totalBytes: 102400 * mib,
    verifiedBytes: 800 * mib, progressBytes: 100 * mib, rateBps: mib }
  const content = { activeTab: 'all', tabDownloads: { all: [] }, tabTorrents: { all: [] } } as unknown as Content
  const scope = { torrents: [], drive: { packs: [pack], items: [] }, atRisk: () => false } as unknown as Scope
  const [r] = queue(content, scope, [])
  expect(columnOf('done').value(r)).toBe(900 * mib)
  expect(columnOf('remaining').value(r)).toBe(101500 * mib)
  expect(r.eta).toBe(101500)
  expect(cell('progress', r)).toBe('0.8%')
  pack.progressBytes = pack.totalBytes
  const [full] = queue(content, scope, [])
  expect(columnOf('done').value(full)).toBe(pack.totalBytes)
  expect(columnOf('remaining').value(full)).toBe(0)
  expect(full.eta).toBeUndefined()
})

it('finds the stats of a torrent on a row listed under another tab, only for the same user', () => {
  const f = (id: number, userId: number, status: string, torrentStats?: object) =>
    ({ id, userId, status, infoHash: 'h' + userId, name: 'n', magnet: '', fileSize: 1, progress: 1, torrentStats }) as unknown as DownloadEntry
  const done = f(2, 1, 'completed'), other = f(3, 2, 'completed')
  const lists = { all: [f(1, 1, 'downloading', { addedAt: 'x' }), done, other], completed: [done, other] }
  const content = { activeTab: 'completed', tabDownloads: lists, tabTorrents: { completed: [] } } as unknown as Content
  const scope = { torrents: [], drive: { packs: [], items: [] }, risk: () => false, atRisk: () => false } as unknown as Scope
  expect(queue(content, scope, []).map(r => r.stats?.addedAt)).toEqual(['x', undefined])
})

describe('sort', () => {
  const list = [row('b', { up: 5, down: 1 }), row('a10', { up: 5 }), row('c', { up: undefined }), row('a9', { up: 7, down: 2 })]
  const by = (...sort: Sort) => sortRows(list, sort).map(r => r.name)
  it('keeps unknown values last in both directions and breaks ties by name', () => {
    expect(by({ id: 'up', dir: -1 })).toEqual(['a9', 'a10', 'b', 'c'])
    expect(by({ id: 'up', dir: 1 })).toEqual(['a10', 'b', 'a9', 'c'])
    expect(by({ id: 'name', dir: 1 })).toEqual(['a9', 'a10', 'b', 'c'])
    expect(by()).toEqual(['b', 'a10', 'c', 'a9'])
  })
  it('breaks ties by the column sorted before, then by name', () => {
    expect(by({ id: 'up', dir: 1 }, { id: 'down', dir: 1 })).toEqual(['b', 'a10', 'a9', 'c'])
  })
  it('starts with the biggest, flips on the second click and keeps one previous column', () => {
    let s = nextSort([], 'size')
    expect(s).toEqual([{ id: 'size', dir: -1 }])
    s = nextSort(nextSort(s, 'size'), 'name')
    expect(s).toEqual([{ id: 'name', dir: 1 }, { id: 'size', dir: 1 }])
    expect(nextSort(s, 'up')).toEqual([{ id: 'up', dir: -1 }, { id: 'name', dir: 1 }])
  })
  it('ignores a damaged preference', () => {
    expect(validSort('x')).toEqual([])
    expect(validSort([null, { id: 'gone', dir: 1 }, { id: 'up', dir: 3 }, { id: 'up', dir: 1 }])).toEqual([{ id: 'up', dir: 1 }])
  })
})

describe('layout', () => {
  it('places a column the browser has not seen after its neighbour, hidden when optional', () => {
    const known = columns.map(c => c.id).filter(id => !['size', 'hash', 'queue'].includes(id)).reverse()
    const { order, hidden } = restoreLayout({ order: [...known, 'gone', known[0]], hidden: ['name', 'eta', 'gone'] })
    expect([...order].sort()).toEqual(columns.map(c => c.id).sort())
    expect(order[order.indexOf('name') + 1]).toBe('size')
    expect(order[0]).toBe('queue')
    expect(hidden).toEqual(['eta', 'hash'])
  })
  it('falls back to the defaults and moves both ways', () => {
    expect(restoreLayout(null).hidden).toContain('hash')
    expect(moveColumn(['queue', 'name', 'size', 'up'], 'queue', 'size')).toEqual(['name', 'size', 'queue', 'up'])
    expect(moveColumn(['queue', 'name', 'size', 'up'], 'up', 'name')).toEqual(['queue', 'up', 'name', 'size'])
  })
})
