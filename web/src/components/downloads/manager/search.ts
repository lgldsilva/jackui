import { liveSwarmVisible } from './files'
import { isRisky } from './regexGuard'
import type { Row } from './queue'

export const searchFields = ['any', 'name', 'path', 'hash'] as const
export type SearchField = typeof searchFields[number]
export type Search = { text: string; field: SearchField; regex: boolean }
export const noSearch: Search = { text: '', field: 'any', regex: false }
export type SearchError = 'tooLong' | 'invalid' | 'tooComplex' | 'tooSlow'
/** Child names learned from the details panel, by knownKey. */
export type KnownFiles = ReadonlyMap<string, readonly string[]>

export function knownKey(r: Row) {
  return r.id + '|' + r.hash
}

type Test = (text: string) => boolean
const MAX_PATTERN = 200
const MAX_MS = 300

/** "*" is any text and "?" any one character; the pattern may match anywhere.
 * Not a RegExp: taking the first place each piece fits never backtracks. */
export function wildcard(pattern: string): Test {
  const pieces = pattern.toLowerCase().split('*').filter(Boolean)
  return text => {
    const value = text.toLowerCase()
    let from = 0
    return pieces.every(piece => {
      const at = find(value, piece, from)
      from = at + piece.length
      return at >= 0
    })
  }
}

function find(value: string, piece: string, from: number): number {
  if (!piece.includes('?')) return value.indexOf(piece, from)
  const chars = piece.split('')
  for (let at = from; at + piece.length <= value.length; at++) {
    if (chars.every((c, i) => c === '?' || c === value[at + i])) return at
  }
  return -1
}

export function compileSearch({ text, regex }: Search): { test?: Test; error?: SearchError } {
  const pattern = text.trim()
  if (!pattern) return {}
  if (pattern.length > MAX_PATTERN) return { error: 'tooLong' }
  if (!regex) return { test: wildcard(pattern) }
  try {
    const compiled = new RegExp(pattern, 'i')
    return isRisky(pattern) ? { error: 'tooComplex' } : { test: value => compiled.test(value) }
  } catch {
    return { error: 'invalid' }
  }
}

function matchesPath(r: Row, test: Test, known: KnownFiles) {
  return r.files.some(f => test(f.filePath ?? ''))
    || (liveSwarmVisible(r) && !!r.live?.files?.some(f => test(f.path)))
    || !!known.get(knownKey(r))?.some(test)
}

function matches(r: Row, field: SearchField, test: Test, known: KnownFiles): boolean {
  switch (field) {
    case 'name': return test(r.name)
    case 'hash': return test(r.hash)
    case 'path': return matchesPath(r, test, known)
    default: return test(r.name) || test(r.hash) || r.files.some(f => test(f.name ?? '')) || matchesPath(r, test, known)
  }
}

/** The rows the search leaves. With an error the search does NOT apply: every
 * row stays and the reason comes along, so the list never empties silently. */
export function searchRows(rows: readonly Row[], search: Search, known: KnownFiles, clock = () => performance.now()): { rows: readonly Row[]; error?: SearchError } {
  const { test, error } = compileSearch(search)
  if (!test) return { rows, error }
  const deadline = clock() + MAX_MS
  const found: Row[] = []
  for (const r of rows) {
    if (clock() > deadline) return { rows, error: 'tooSlow' }
    if (matches(r, search.field, test, known)) found.push(r)
  }
  return { rows: found }
}
