import { columnOf, isColumn, type Column } from './columns'
import type { Row } from './queue'

/** The column clicked last first, then the one before it, which breaks ties. */
export type Sort = readonly { id: Column; dir: 1 | -1 }[]

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

/** Clicking a column: its own first direction, then the other one. */
export function nextSort(sort: Sort, id: Column): Sort {
  const [current] = sort
  if (current?.id === id) return [{ id, dir: current.dir === 1 ? -1 : 1 }, ...sort.slice(1)]
  return [{ id, dir: columnOf(id).desc ? -1 : 1 }, ...sort.slice(0, 1)]
}

/** What the browser kept may come from another version, or be edited. */
export function validSort(saved: unknown): Sort {
  if (!Array.isArray(saved)) return []
  return saved.filter(s => isColumn(s?.id) && (s.dir === 1 || s.dir === -1)).slice(0, 2)
}

function compare(a: Row, b: Row, { id, dir }: Sort[number]): number {
  const { value } = columnOf(id)
  const x = value(a), y = value(b)
  if (x === undefined || y === undefined) return Number(x === undefined) - Number(y === undefined)
  return dir * (typeof x === 'string' ? collator.compare(x, String(y)) : x - Number(y))
}

/** Unknown values stay last in both directions; ties end at the name. Without
 * a sort the rows keep the order of the queue. */
export function sortRows(rows: readonly Row[], sort: Sort): readonly Row[] {
  if (!sort.length) return rows
  return [...rows].sort((a, b) => {
    for (const s of sort) {
      const by = compare(a, b, s)
      if (by) return by
    }
    return collator.compare(a.name, b.name)
  })
}
