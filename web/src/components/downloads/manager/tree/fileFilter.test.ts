import { describe, expect, it } from 'vitest'
import type { FileRow } from '../files'
import en from '../../../../locales/en.json'
import pt from '../../../../locales/pt.json'
import { countKinds, isFiltering, kindOf, kinds, noFilters, passing, stages, toggleKind, type Filters } from './fileFilter'
import { compareLines, firstSort, nextSort, validSort } from './columns'
import { buildTree, flatTree } from './model'

const row = (extra: Partial<FileRow>) => ({ state: 'downloading', progress: 50, size: 100, ...extra }) as FileRow

describe('kindOf', () => {
  it.each([
    ['a/b.MKV', 'video'], ['x.flac', 'audio'], ['x.jpg', 'image'], ['x.srt', 'subtitle'], ['x.VTT', 'subtitle'], ['x.sub', 'subtitle'],
    ['x.pdf', 'document'], ['x.nfo', 'document'], ['x.epub', 'document'], ['x.docx', 'document'], ['readme', 'document'],
    ['x.zip', 'other'], ['x.exe', 'other'], ['', 'other'], ['srt', 'other'],
  ])('%s is %s', (path, kind) => expect(kindOf(path)).toBe(kind))
})

describe('passing', () => {
  const rows = [
    row({ state: 'completed', progress: 100, size: 2 << 20 }), row({ size: 0 }), row({ state: 'failed', progress: 100 }),
    row({ state: 'seeding', progress: 100 }), row({ state: 'archived', progress: 100 }), row({ state: 'archived', progress: 3 }),
  ]
  const of = ['video', 'subtitle', 'video', 'audio', 'other', 'other'] as const
  const pass = (f: Partial<Filters>) => passing(rows, of, { ...noFilters, ...f })
  it('lets everything through, without a list to compare, when nothing is chosen', () => {
    expect(pass({})).toBeUndefined()
    expect(isFiltering(noFilters)).toBe(false)
  })
  it('combines the choices', () => {
    expect(pass({ kinds: ['video', 'audio'] })).toEqual([0, 2, 3])
    expect(pass({ stage: 'done' })).toEqual([0, 3, 4])
    expect(pass({ stage: 'pending' })).toEqual([1, 5])
    expect(pass({ stage: 'failed' })).toEqual([2])
    expect(pass({ over: 100 })).toEqual([0, 2, 3, 4, 5])
    expect(pass({ over: 1 << 20, kinds: ['video'], stage: 'done' })).toEqual([0])
  })
  it('counts and toggles kinds', () => {
    expect(countKinds(of)).toEqual({ video: 2, audio: 1, image: 0, subtitle: 1, document: 0, other: 2 })
    expect(toggleKind(toggleKind(noFilters, 'video'), 'audio').kinds).toEqual(['video', 'audio'])
    expect(toggleKind({ kinds: ['video'], over: 1 }, 'video')).toEqual({ kinds: [], over: 1 })
  })
})

describe('order', () => {
  it('starts with the biggest, or with the first letter, then flips', () => {
    expect(firstSort('size').dir).toBe(-1)
    expect(nextSort(firstSort('name'), 'progress')).toEqual({ id: 'progress', dir: -1 })
    expect(nextSort({ id: 'progress', dir: -1 }, 'progress').dir).toBe(1)
    expect(nextSort(firstSort('size'), 'kind').dir).toBe(1)
  })
  it.each([null, undefined, 'x', {}, { id: 'size' }, { id: 'size', dir: 2 }, { id: 'nope', dir: 1 }])('ignores a saved %j', saved =>
    expect(validSort(saved)).toEqual({ id: 'name', dir: 1 }))
  it('keeps a good one', () => expect(validSort({ id: 'size', dir: 1, more: 1 })).toEqual({ id: 'size', dir: 1 }))
  it('orders equal names by path', () => {
    const [a, b] = flatTree(buildTree(['S1/e.mkv', 'S2/e.mkv'], '')).children
    expect(compareLines({ node: a }, { node: b }, 'name', 1)).toBeLessThan(0)
  })
})

it('builds the tree from the positions that passed, keeping them', () => {
  const root = flatTree(buildTree(['a/x', 'b/y', 'z'], '', [1, 2]))
  expect(root.children.map(c => [c.path, c.type === 'file' && c.file.index])).toEqual([['b/y', 1], ['z', 2]])
})

it.each([en, pt])('names every kind and stage', ({ manager: { tree } }) => {
  expect(Object.keys(tree.kinds)).toEqual([...kinds])
  expect(Object.keys(tree.stages)).toEqual([...stages])
})
