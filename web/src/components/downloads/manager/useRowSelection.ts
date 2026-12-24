import { useRef, type KeyboardEvent, type RefObject } from 'react'
import type { Row } from './queue'
import { rangeBetween, toggled } from './selection'

type Options = {
  grid: RefObject<HTMLElement | null>
  rows: readonly Row[]
  selected: ReadonlySet<string>
  select: (ids: Set<string>) => void
  inspect: (r: Row) => void
  disabled: boolean
}
type Keys = Pick<MouseEvent, 'ctrlKey' | 'metaKey' | 'shiftKey'>

const last = (rows: readonly unknown[]) => rows.length - 1
const moves: Record<string, (i: number, rows: readonly unknown[]) => number> = {
  ArrowUp: i => Math.max(0, i - 1), ArrowDown: (i, rows) => Math.min(last(rows), i + 1),
  Home: () => 0, End: (_, rows) => last(rows),
}

/** Rows picked the way a file manager does it. A plain click still opens the
 * details; a range starts at the row clicked, toggled or reached last. */
export function useRowSelection({ grid, rows, selected, select, inspect, disabled }: Options) {
  const anchor = useRef<string>()
  /** Where the last range ended: going on from there extends it. */
  const end = useRef<string>()
  const startAt = (id: string) => { anchor.current = end.current = id }

  function range(to: string) {
    // The start may have been removed, or filtered out.
    if (!rows.some(r => r.id === anchor.current)) startAt(to)
    end.current = to
    select(new Set(rangeBetween(rows.map(r => r.id), anchor.current, to)))
  }

  function toggle(r: Row, extend = false) {
    if (extend && anchor.current !== undefined) return range(r.id)
    startAt(r.id)
    select(toggled(selected, r.id))
  }

  function click(r: Row, keys: Keys) {
    if (!disabled && keys.shiftKey) return range(r.id)
    if (!disabled && (keys.ctrlKey || keys.metaKey)) return toggle(r)
    startAt(r.id)
    inspect(r)
  }

  /** Arrows, Home and End walk the rows; with Shift they also select. */
  function key(r: Row, e: KeyboardEvent<HTMLElement>) {
    if (!moves[e.key] || e.ctrlKey || e.metaKey || e.altKey) return
    e.preventDefault()
    const to = moves[e.key](rows.indexOf(r), rows)
    grid.current?.querySelectorAll<HTMLElement>('.dm-hit')[to]?.focus()
    if (!e.shiftKey || disabled) return startAt(rows[to].id)
    const goesOn = end.current === r.id && anchor.current !== undefined && selected.has(anchor.current)
    if (!goesOn || !rows.some(row => row.id === anchor.current)) startAt(r.id)
    range(rows[to].id)
  }

  return { toggle, click, key }
}
export type RowSelection = ReturnType<typeof useRowSelection>
