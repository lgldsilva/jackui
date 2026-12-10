import { describe, expect, it } from 'vitest'
import { directionFromKey, pickNext, rankInDirection, score, type Box, type Candidate } from './spatialNav'

const box = (left: number, top: number, width = 100, height = 100): Box => ({ left, top, width, height })

// 3×3 grid of 100px cards with 20px gaps: id = row*3+col.
const grid: Candidate<number>[] = Array.from({ length: 9 }, (_, i) => ({
  item: i,
  box: box((i % 3) * 120, Math.floor(i / 3) * 120),
}))
const others = (id: number) => grid.filter(c => c.item !== id)

describe('directionFromKey', () => {
  it('maps the four arrows and ignores the rest', () => {
    expect(directionFromKey('ArrowUp')).toBe('up')
    expect(directionFromKey('ArrowDown')).toBe('down')
    expect(directionFromKey('ArrowLeft')).toBe('left')
    expect(directionFromKey('ArrowRight')).toBe('right')
    expect(directionFromKey('Enter')).toBeNull()
  })
})

describe('pickNext on a card grid', () => {
  it('moves one card at a time in every direction from the centre', () => {
    expect(pickNext(grid[4].box, others(4), 'right')).toBe(5)
    expect(pickNext(grid[4].box, others(4), 'left')).toBe(3)
    expect(pickNext(grid[4].box, others(4), 'up')).toBe(1)
    expect(pickNext(grid[4].box, others(4), 'down')).toBe(7)
  })

  it('returns null at the edges', () => {
    expect(pickNext(grid[2].box, others(2), 'right')).toBeNull()
    expect(pickNext(grid[0].box, others(0), 'up')).toBeNull()
    expect(pickNext(grid[6].box, others(6), 'left')).toBeNull()
    expect(pickNext(grid[8].box, others(8), 'down')).toBeNull()
  })

  it('stays in the same column rather than jumping diagonally to a nearer card', () => {
    // Staggered rows: the next-column card starts 20px higher than the one
    // straight down, but sits off to the side.
    const cands = [
      { item: 'diag', box: box(130, 220) },
      { item: 'below', box: box(0, 240) },
    ]
    expect(pickNext(box(0, 0), cands, 'down')).toBe('below')
  })

  it('reaches a wide header overlapping on the main axis when its centre is ahead', () => {
    const header = { item: 'header', box: box(0, 0, 1000, 60) }
    expect(pickNext(box(400, 40, 100, 100), [header], 'up')).toBe('header')
    expect(pickNext(box(400, 40, 100, 100), [header], 'down')).toBeNull()
  })

  it('tolerates sub-pixel overlap between neighbours', () => {
    expect(score(box(0, 0), box(99.5, 0), 'right')).toBe(0)
  })

  it('scores the cross-axis gap twice the travel distance', () => {
    expect(score(box(0, 0), box(150, 150), 'right')).toBe(50 + 2 * 50)
    expect(score(box(150, 150), box(0, 0), 'up')).toBe(50 + 2 * 50)
  })

  it('returns null with no candidates', () => {
    expect(pickNext(box(0, 0), [], 'down')).toBeNull()
  })
})

describe('rankInDirection', () => {
  it('orders every candidate ahead, best first, and drops the ones behind', () => {
    expect(rankInDirection(grid[3].box, others(3), 'right')).toEqual([4, 1, 7, 5, 2, 8])
    expect(rankInDirection(grid[2].box, others(2), 'right')).toEqual([])
  })
})
