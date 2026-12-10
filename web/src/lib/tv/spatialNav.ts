// Pure geometry for spatial (D-pad) navigation: given the focused element's
// box and the candidate boxes, pick the one a remote's arrow should land on.
// DOM-free so the scoring is unit-tested without layout.

export type Direction = 'up' | 'down' | 'left' | 'right'

export type Box = {
  readonly left: number
  readonly top: number
  readonly width: number
  readonly height: number
}

export type Candidate<T> = { readonly item: T; readonly box: Box }

const KEY_DIRECTION: Readonly<Record<string, Direction>> = {
  ArrowUp: 'up',
  ArrowDown: 'down',
  ArrowLeft: 'left',
  ArrowRight: 'right',
}

// Weight of the cross-axis offset against the travel distance. Above 1 so that
// a control straight ahead wins over a nearer one far off to the side — the
// way a grid of cards is expected to move row by row, column by column.
const CROSS_AXIS_WEIGHT = 2
// Sub-pixel layouts put neighbours a fraction of a pixel "behind" the edge.
const EDGE_TOLERANCE = 1

export function directionFromKey(key: string): Direction | null {
  return KEY_DIRECTION[key] ?? null
}

type Span = { readonly start: number; readonly end: number }

function spans(box: Box, dir: Direction): { main: Span; cross: Span } {
  const x = { start: box.left, end: box.left + box.width }
  const y = { start: box.top, end: box.top + box.height }
  return dir === 'left' || dir === 'right' ? { main: x, cross: y } : { main: y, cross: x }
}

// Distance travelled along the arrow's axis, or null when `to` is not ahead.
function travel(from: Span, to: Span, dir: Direction): number | null {
  const forward = dir === 'right' || dir === 'down'
  const gap = forward ? to.start - from.end : from.start - to.end
  if (gap >= -EDGE_TOLERANCE) return Math.max(0, gap)
  // Overlapping on the main axis (e.g. a wide header over a card): still ahead
  // when its centre is past ours.
  const fromCentre = (from.start + from.end) / 2
  const toCentre = (to.start + to.end) / 2
  const ahead = forward ? toCentre > fromCentre + EDGE_TOLERANCE : toCentre < fromCentre - EDGE_TOLERANCE
  return ahead ? Math.abs(toCentre - fromCentre) : null
}

// 0 when the two boxes share a row/column, else the gap between them.
function crossOffset(from: Span, to: Span): number {
  if (to.end < from.start) return from.start - to.end
  if (to.start > from.end) return to.start - from.end
  return 0
}

/** Score of moving from `from` to `to` (lower is better); null = not in that direction. */
export function score(from: Box, to: Box, dir: Direction): number | null {
  const a = spans(from, dir)
  const b = spans(to, dir)
  const distance = travel(a.main, b.main, dir)
  if (distance === null) return null
  return distance + CROSS_AXIS_WEIGHT * crossOffset(a.cross, b.cross)
}

/** Best candidate in `dir` from `from`, or null when nothing lies that way. */
export function pickNext<T>(from: Box, candidates: readonly Candidate<T>[], dir: Direction): T | null {
  let best: T | null = null
  let bestScore = Infinity
  for (const c of candidates) {
    const s = score(from, c.box, dir)
    if (s !== null && s < bestScore) {
      best = c.item
      bestScore = s
    }
  }
  return best
}

/** Every candidate in `dir`, best first — lets the caller skip ones that turn out unusable. */
export function rankInDirection<T>(from: Box, candidates: readonly Candidate<T>[], dir: Direction): T[] {
  const scored: { item: T; s: number }[] = []
  for (const c of candidates) {
    const s = score(from, c.box, dir)
    if (s !== null) scored.push({ item: c.item, s })
  }
  return scored.sort((a, b) => a.s - b.s).map(x => x.item)
}
