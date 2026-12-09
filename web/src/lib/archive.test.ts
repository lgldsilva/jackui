import { describe, expect, it } from 'vitest'
import { archiveTargets, isArchived, splitArchived } from './archive'

describe('isArchived', () => {
  it('is true only for a set archivedAt', () => {
    expect(isArchived({ archivedAt: '2026-12-01T00:00:00Z' })).toBe(true)
    expect(isArchived({ archivedAt: null })).toBe(false)
    expect(isArchived({ archivedAt: '' })).toBe(false)
    expect(isArchived({})).toBe(false)
  })
})

describe('splitArchived', () => {
  it('partitions rows keeping their order', () => {
    const rows = [{ id: 1 }, { id: 2, archivedAt: 'x' }, { id: 3, archivedAt: null }, { id: 4, archivedAt: 'y' }]
    const { live, archived } = splitArchived(rows)
    expect(live.map(r => r.id)).toEqual([1, 3])
    expect(archived.map(r => r.id)).toEqual([2, 4])
  })
  it('handles an empty list', () => {
    expect(splitArchived([])).toEqual({ live: [], archived: [] })
  })
})

describe('archiveTargets', () => {
  const rows = [{ id: 1 }, { id: 2, archivedAt: 'x' }, { id: 3 }, { id: 4, archivedAt: 'y' }]
  const sel = new Set([1, 2, 4])
  it('archives only the selected live rows', () => {
    expect(archiveTargets(rows, sel, true).map(r => r.id)).toEqual([1])
  })
  it('unarchives only the selected archived rows', () => {
    expect(archiveTargets(rows, sel, false).map(r => r.id)).toEqual([2, 4])
  })
  it('ignores rows that are not selected', () => {
    expect(archiveTargets(rows, new Set<number>(), true)).toEqual([])
  })
})
