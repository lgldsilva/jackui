import { describe, expect, it } from 'vitest'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { Row } from './queue'
import { isRisky } from './regexGuard'
import { compileSearch, knownKey, noSearch, searchRows, wildcard, type Search } from './search'

const row = (name: string, extra: Partial<Row> = {}) => ({
  id: name, name, hash: 'f0f0', state: 'queued', size: 0, progress: 0, down: undefined, up: undefined, files: [], ...extra,
}) as Row
const none = new Map()
const find = (rows: Row[], search: Partial<Search>) => searchRows(rows, { ...noSearch, ...search }, none)
const names = (rows: Row[], search: Partial<Search>) => find(rows, search).rows.map(r => r.name)

describe('wildcards', () => {
  it.each([
    ['ubuntu', 'Get UBUNTU now', true], ['ub*24', 'ubuntu-22-24', true], ['24*ub', 'ubuntu-24', false], ['s0?e0?', 'Show S01E02', true],
    ['e0?', 'E0', false], ['a.b', 'axb', false], ['[x]', 'a [x] b', true], ['*', '', true], ['a*a', 'a', false], ['?', '', false],
  ])('%s on %s', (pattern, text, expected) => expect(wildcard(pattern)(text)).toBe(expected))

  it('agrees with the equivalent regular expression', () => {
    const letters = ['a', 'b', '*', '?']
    const word = (n: number, base: string[]) => [...n.toString(base.length)].map(d => base[Number(d)]).join('')
    for (let p = 0; p < 256; p++) {
      const pattern = word(p, letters)
      const regex = new RegExp(pattern.replaceAll('?', '.').replaceAll('*', '.*'))
      for (let s = 0; s < 32; s++) expect(wildcard(pattern)(word(s, ['a', 'b'])), `${pattern} ${word(s, ['a', 'b'])}`).toBe(regex.test(word(s, ['a', 'b'])))
    }
  })
  it('stays fast on a pattern that would make a regular expression explode', () => {
    const started = performance.now()
    expect(wildcard('*a'.repeat(90) + '*b')('a'.repeat(2000))).toBe(false)
    expect(performance.now() - started).toBeLessThan(200)
  })
})

describe('fields', () => {
  const file = { name: 'Episode.mkv', filePath: '/data/tv/Episode.mkv', fileIndex: -2 } as DownloadEntry
  const rows = [
    row('Show', { files: [file], live: { files: [{ path: 'extras/Cut.mkv' }] } as TorrentInfo }), row('tv guide', { hash: 'abcd' }),
  ]
  it('looks only where asked, or everywhere', () => {
    expect(names(rows, { text: 'tv', field: 'name' })).toEqual(['tv guide'])
    expect(names(rows, { text: 'tv', field: 'path' })).toEqual(['Show'])
    expect(names(rows, { text: 'cut', field: 'path' })).toEqual(['Show'])
    expect(names(rows, { text: 'ABCD', field: 'hash' })).toEqual(['tv guide'])
    expect(names(rows, { text: 'abcd', field: 'name' })).toEqual([])
    expect(names(rows, { text: 'tv' })).toEqual(['Show', 'tv guide'])
    expect(names(rows, { text: 'episode' })).toEqual(['Show'])
    expect(names(rows, { text: '  ' })).toEqual(['Show', 'tv guide'])
  })
  it('finds children learned from the panel, and copes with a file without a path', () => {
    const r = row('Pack', { files: [{} as DownloadEntry] })
    expect(searchRows([r], { ...noSearch, text: 'inner' }, new Map([[knownKey(r), ['inner.mkv']]])).rows).toEqual([r])
    expect(find([r], { text: 'inner' }).rows).toEqual([])
  })
})

describe('regular expressions', () => {
  const rows = [row('Show S01E02 1080p'), row('Movie 720p')]
  const regex = (text: string) => find(rows, { text, regex: true })
  it('matches without case', () => {
    expect(names(rows, { text: 's\\d+e\\d+.*1080P$', regex: true })).toEqual(['Show S01E02 1080p'])
  })
  it.each([['[a', 'invalid'], ['(a+)+$', 'tooComplex'], ['a'.repeat(201), 'tooLong']])('refuses %s and keeps the whole list', (text, error) => {
    expect(regex(text)).toEqual({ rows, error })
  })
  it('caps a wildcard search too', () => {
    expect(compileSearch({ ...noSearch, text: 'a'.repeat(201) })).toEqual({ error: 'tooLong' })
  })
  it('gives up on the time budget instead of freezing', () => {
    let now = 0
    const clock = () => { now += 200; return now }
    expect(searchRows(rows, { ...noSearch, text: 'movie', regex: true }, none, clock)).toEqual({ rows, error: 'tooSlow' })
  })

  it.each([
    '(a+)+', '(a*)*b', '(a|a)*', '(a|aa)+$', '((a+)b?)+', '(?:a+){2,}', '(a?){20}', '(.*a){12}', 'a*a*a*b', '.*.*.*x', '\\w+\\w+\\d', '[ab]+[ab]+c',
    '(a)\\1', '(?<n>a)\\k<n>', 'a?a?a?a?a?a?a?a?a?a?a?', '.*a.*b.*c.*d.*e', '(?=(a+))+',
  ])('calls %s risky', pattern => {
    new RegExp(pattern)
    expect(isRisky(pattern)).toBe(true)
  })
  it.each([
    's\\d+e\\d+', '^show.*1080p$', '(720|1080)p', '(foo|bar)?', '\\.(mkv|mp4)$', '[+*]+x', '\\(a+\\)+', 'a+?b', '(ab){2}', 'a{2}', 'a{', '\\d+.\\d+', '(?:ab)+', '(?<!x)y', '[)]+(a)',
  ])('accepts %s', pattern => {
    new RegExp(pattern)
    expect(isRisky(pattern)).toBe(false)
  })
})
