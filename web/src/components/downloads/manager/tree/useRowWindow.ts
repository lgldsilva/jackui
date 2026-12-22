import { useCallback, useLayoutEffect, useRef, useState } from 'react'

/** Lists up to this long are simply rendered whole. */
export const WHOLE_LIST = 120
const OVERSCAN = 12
// Before the first measure (and where nothing is laid out, like jsdom).
const GUESS = { row: 32, view: 640 }

/** The slice of rows worth rendering in a scroller whose rows all have the
 * same height: what is on screen plus a margin, moved in steps. */
export function visibleRange(count: number, scrollTop: number, view: number, row: number): { start: number; end: number } {
  if (count <= WHOLE_LIST) return { start: 0, end: count }
  const first = Math.floor(scrollTop / row / OVERSCAN) * OVERSCAN
  const start = Math.max(0, Math.min(first, count - 1) - OVERSCAN)
  return { start, end: Math.min(count, first + Math.ceil(view / row) + 2 * OVERSCAN) }
}

/** Windowed rows of a scroller with a sticky header. Attach `scroller` to it,
 * and mark each row with data-i. */
export function useRowWindow(count: number) {
  const scroller = useRef<HTMLDivElement>(null)
  const [size, setSize] = useState(GUESS)
  const [range, setRange] = useState(() => visibleRange(count, 0, GUESS.view, GUESS.row))

  const measure = useCallback(() => {
    const el = scroller.current
    if (!el) return
    const row = el.querySelector<HTMLElement>('[data-i]')?.offsetHeight || GUESS.row
    const view = el.clientHeight || GUESS.view
    setSize(s => s.row === row && s.view === view ? s : { row, view })
    const next = visibleRange(count, el.scrollTop, view, row)
    setRange(r => r.start === next.start && r.end === next.end ? r : next)
  }, [count])

  useLayoutEffect(measure, [measure])
  useLayoutEffect(() => {
    if (typeof ResizeObserver === 'undefined' || !scroller.current) return
    const observer = new ResizeObserver(measure)
    observer.observe(scroller.current)
    return () => observer.disconnect()
  }, [measure])

  /** Scrolls just enough to show the row, below the sticky header. */
  const reveal = (i: number) => {
    const el = scroller.current
    if (!el) return
    const header = el.querySelector<HTMLElement>('[role=row]:not([data-i])')?.offsetHeight ?? 0
    const top = i * size.row
    const room = size.view - header
    if (top < el.scrollTop) el.scrollTop = top
    else if (top + size.row > el.scrollTop + room) el.scrollTop = top + size.row - room
    measure()
  }

  // The list can shrink (filter, collapse) before the next measure.
  const { start, end } = range.start < count || !count ? range : visibleRange(count, 0, size.view, size.row)
  return {
    scroller, reveal, onScroll: measure, start, end: Math.min(count, end),
    page: Math.max(1, Math.floor(size.view / size.row) - 2),
    before: start * size.row, after: Math.max(0, count - end) * size.row,
  }
}
