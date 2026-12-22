import { describe, expect, it } from 'vitest'
import type { DownloadEntry } from '../../../api/client'
import type { Publication, PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import {
  categoryOf, categoryTree, countArchived, countRows, facets, filterIds, filterRows, hostsOf, matchesFilter, noFilters,
  type CategoryNode, type Hosts,
} from './filters'
import type { Content, Row } from './queue'
import { states } from './states'

const row = (id: string, extra: Partial<Row> & { category?: string; magnet?: string } = {}) => ({
  id, name: id, hash: id, state: 'downloading', size: 0, progress: 0, down: undefined, up: undefined,
  files: [{ category: extra.category, magnet: extra.magnet } as DownloadEntry], ...extra,
}) as Row
const none: Hosts = () => new Set()

describe('categories', () => {
  it('cleans the path up', () => {
    expect(categoryOf(row('a', { category: ' /tv// anime / ' }))).toBe('tv/anime')
    expect(categoryOf(row('a', { files: [] }))).toBe('')
  })
  it('selects a parent with its children, but not a namesake prefix', () => {
    const rows = [row('a', { category: 'tv' }), row('b', { category: 'tv/anime' }), row('c', { category: 'tvs' }), row('d')]
    const ids = (category?: string) => filterRows(rows, { ...noFilters, category }, none).map(r => r.id)
    expect(ids('tv')).toEqual(['a', 'b'])
    expect(ids('tv/anime')).toEqual(['b'])
    expect(ids('')).toEqual(['d'])
    expect(ids()).toEqual(['a', 'b', 'c', 'd'])
  })
  it('builds the tree with missing parents, and keeps a selection that lost its torrents', () => {
    const { categories } = facets([row('a', { category: 'tv/anime' }), row('b', { category: 'tv/anime/old' }), row('c')], none)
    expect(categoryTree(categories, 'books/gone')).toEqual([
      { path: 'books', name: 'books', count: 0, children: [{ path: 'books/gone', name: 'gone', count: 0, children: [] }] },
      { path: 'tv', name: 'tv', count: 2, children: [{ path: 'tv/anime', name: 'anime', count: 2, children: [{ path: 'tv/anime/old', name: 'old', count: 1, children: [] }] }] },
    ])
    expect(categoryTree(new Map())).toEqual([])
  })
})

describe('trackers', () => {
  it('knows a torrent by host only, with or without a hash', () => {
    const secret = 'magnet:?tr=https://tr.test/passkey123/announce'
    const scope = trackerScope([{ infoHash: 'AA', magnet: secret } as DownloadEntry], [], { items: [], packs: [], reload: async () => {} }, '')
    expect(hostsOf(row('aa'), scope.hosts)).toEqual(['tr.test'])
    expect(hostsOf(row('x', { hash: '', magnet: secret }), scope.hosts)).toEqual(['tr.test'])
    expect(hostsOf(row('x', { hash: '', files: [], pub: { trackerDomains: ['d.test'] } as Publication }), scope.hosts)).toEqual(['d.test'])
    const rows = [row('aa'), row('bb')]
    expect(filterRows(rows, { ...noFilters, tracker: 'tr.test' }, scope.hosts)).toEqual([rows[0]])
    expect(filterRows(rows, { ...noFilters, tracker: '' }, scope.hosts)).toEqual([rows[1]])
    expect([...facets(rows, scope.hosts).trackers]).toEqual([['tr.test', 1], ['', 1]])
  })
})

it('counts a torrent once however many rows it has, and rows without a hash one by one', () => {
  const rows = [row('l', { hash: 'AB' }), row('d', { hash: 'ab', files: [], state: 'uploading' }), row('x', { hash: '' }), row('y', { hash: '' })]
  expect(countRows(rows)).toBe(3)
  expect(facets(rows, none).states.get('downloading')).toBe(3)
})

it('counts the archive: files of one torrent, packs and publications', () => {
  const scope = trackerScope([], [], {
    items: [{ id: 'p', assetId: 'odd', archivedAt: 'x', state: 'remote_verified' }, { id: 'q', assetId: 'odd', state: 'remote_verified' }] as Publication[],
    packs: [{ infoHash: 'c', total: 1, archived: 1 }, { infoHash: 'd', total: 1, archived: 0 }] as PublicationPack[],
    reload: async () => {},
  }, '')
  const tabDownloads = { archived: [{ id: 1, infoHash: 'a' }, { id: 2, infoHash: 'a' }] } as Content['tabDownloads']
  expect(countArchived({ tabDownloads }, scope)).toBe(3)
  expect(countArchived({ tabDownloads: {} as Content['tabDownloads'] }, scope)).toBe(2)
})

describe('for any queue', () => {
  // Small deterministic generator (mulberry32): a failure reproduces.
  function random(seed: number) {
    return (n: number) => {
      seed = (seed + 0x6d2b79f5) | 0
      let t = Math.imul(seed ^ (seed >>> 15), 1 | seed)
      t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
      return ((t ^ (t >>> 14)) >>> 0) % n
    }
  }
  const categories = ['', 'tv', 'tv/anime', 'tv/anime/old', 'movies', 'movies/4k']
  const hosts: Hosts = hash => new Set([[], ['a.test'], ['a.test', 'b.test']][Number(hash) % 3])
  const queues = Array.from({ length: 60 }, (_, seed) => {
    const next = random(seed)
    return Array.from({ length: next(40) }, (_, i) => row(String(i), {
      hash: String(next(30)), risk: next(2) === 0, up: next(3), category: categories[next(categories.length)],
      files: [{ displayState: [...Object.keys(states), undefined][next(15)], category: categories[next(6)] } as DownloadEntry],
      state: ['downloading', 'uploading', 'paused', 'odd'][next(4)],
    }))
  })

  it('every count equals the torrents its filter lists', () => {
    for (const rows of queues) {
      const f = facets(rows, hosts)
      const listed = (change: object) => countRows(filterRows(rows, { ...noFilters, ...change }, hosts))
      for (const state of filterIds) expect(f.states.get(state) ?? 0).toBe(listed({ state }))
      for (const category of categories) expect(f.categories.get(category) ?? 0).toBe(listed({ category }))
      for (const tracker of ['', 'a.test', 'b.test']) expect(f.trackers.get(tracker) ?? 0).toBe(listed({ tracker }))
    }
  })
  it('active and inactive split the queue, and no live row is without a state filter', () => {
    const groups = ['all', 'running', 'active', 'inactive', 'risk']
    for (const r of queues.flat().filter(r => r.files[0].displayState as string !== 'archived')) {
      expect(matchesFilter(r, 'active')).toBe(!matchesFilter(r, 'inactive'))
      expect(filterIds.filter(f => !groups.includes(f) && matchesFilter(r, f))).toHaveLength(1)
    }
  })
  it('combining filters is the intersection of each', () => {
    for (const rows of queues) {
      const both = filterRows(rows, { state: 'running', category: 'tv', tracker: 'a.test', server: '' }, hosts)
      const each = [{ state: 'running' as const }, { category: 'tv' }, { tracker: 'a.test' }].map(c => filterRows(rows, { ...noFilters, ...c }, hosts))
      expect(both).toEqual(rows.filter(r => each.every(list => list.includes(r))))
    }
  })
  it('lists every counted category exactly once in the tree', () => {
    const flat = (nodes: CategoryNode[]): string[] => nodes.flatMap(n => [n.path, ...flat(n.children)])
    for (const rows of queues) {
      const counts = facets(rows, hosts).categories
      expect(flat(categoryTree(counts)).sort()).toEqual([...counts.keys()].filter(Boolean).sort())
    }
  })
})
