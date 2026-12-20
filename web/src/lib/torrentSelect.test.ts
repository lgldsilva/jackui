import { expect, it } from 'vitest'
import type { StreamFile } from '../api/client'
import { defaultSelectedFiles, pickInitialSelection } from './torrentSelect'

function file(index: number): StreamFile {
  return { index, path: String(index), size: 10, isVideo: index % 2 === 0, downloaded: 0, progress: 0, priority: 'none' }
}

it('matches the original intersection in file order, including stale or duplicate presets', () => {
  const files = [file(8), file(3), file(1), file(4)]
  const fallback = defaultSelectedFiles(files)
  expect(pickInitialSelection(files)).toEqual(fallback)
  for (let mask = 0; mask < 16; mask++) {
    const chosen = files.filter((_, i) => mask & (1 << i)).map(f => f.index)
    const preset = [42, ...chosen, ...chosen].reverse()
    expect([...pickInitialSelection(files, preset)]).toEqual(chosen.length ? chosen : [...fallback])
  }
  expect(pickInitialSelection(files, [])).toEqual(fallback)
  expect(pickInitialSelection([], [42])).toEqual(new Set())
  expect(pickInitialSelection([file(1), { ...file(3), size: 11 }])).toEqual(new Set([3]))
})

it('keeps a large partial folder selection without adding unselected files', () => {
  const files = Array.from({ length: 190132 }, (_, i) => file(i))
  const chosen = files.filter(f => f.index % 3 !== 0).map(f => f.index)
  const result = pickInitialSelection(files, chosen)
  expect(result.size).toBe(chosen.length)
  expect(chosen.every(index => result.has(index))).toBe(true)
})
