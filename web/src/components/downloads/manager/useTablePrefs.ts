import { useMemo } from 'react'
import { load, usePersistedState } from '../../../lib/storage'
import { columnOf, columns, defaultWidths, isColumn, type Column } from './columns'
import { nextSort, validSort, type Sort } from './sort'

export type Look = { zebra: boolean; colors: boolean; hideZeros: boolean; compact: boolean }
export const defaultLook: Look = { zebra: false, colors: true, hideZeros: false, compact: false }
type Layout = { order: readonly Column[]; hidden: readonly Column[] }

const ids = columns.map(c => c.id)
const defaults: Layout = { order: ids, hidden: columns.filter(c => c.optional).map(c => c.id) }

/** `order` names every column the browser has seen. One added by a later
 * version goes after its neighbour of the default order, hidden if optional. */
export function restoreLayout(saved: unknown): Layout {
  const { order: kept, hidden: off } = (saved ?? {}) as { order?: unknown; hidden?: unknown }
  if (!Array.isArray(kept)) return defaults
  const order = [...new Set(kept.filter(isColumn))]
  const hidden: Column[] = (Array.isArray(off) ? off : []).filter(isColumn).filter(id => id !== 'name')
  ids.forEach((id, i) => {
    if (order.includes(id)) return
    order.splice(i ? order.indexOf(ids[i - 1]) + 1 : 0, 0, id)
    if (columnOf(id).optional) hidden.push(id)
  })
  return { order, hidden: [...new Set(hidden)] }
}

/** The first layouts kept only what was hidden, under another key. */
function firstLayout(): Layout {
  const old = load<unknown>('downloads.hidden', [])
  const hidden = Array.isArray(old) ? old.filter(isColumn).filter(id => id !== 'name') : []
  return { order: ids, hidden: [...new Set([...hidden, ...defaults.hidden])] }
}

/** Puts `id` where `target` is, pushing it to the side `id` came from. */
export function moveColumn(order: readonly Column[], id: Column, target: Column): Column[] {
  const to = order.indexOf(target)
  const rest = order.filter(c => c !== id)
  rest.splice(to, 0, id)
  return rest
}

export type TablePrefs = ReturnType<typeof useTablePrefs>

/** Columns, widths, sort and look of the transfers table, kept in the browser. */
export function useTablePrefs() {
  const [savedLayout, setLayout] = usePersistedState<Layout>('downloads.columns', firstLayout())
  const [savedWidths, setWidths] = usePersistedState<Partial<Record<Column, number>>>('downloads.widths', {})
  const [savedSort, setSort] = usePersistedState<Sort>('downloads.sort', [])
  const [savedLook, setLook] = usePersistedState<Partial<Look>>('downloads.look', {})
  const layout = useMemo(() => restoreLayout(savedLayout), [savedLayout])
  const sort = useMemo(() => validSort(savedSort), [savedSort])
  const widths = { ...defaultWidths, ...savedWidths }
  const { order, hidden } = layout
  const shown = order.filter(id => !hidden.includes(id))
  return {
    shown: shown.map(columnOf), widths, sort, look: { ...defaultLook, ...savedLook },
    template: shown.map(id => id === 'name' ? `minmax(${widths.name}px,1fr)` : widths[id] + 'px').join(' '),
    resize: (sizes: Partial<Record<Column, number>>) => setWidths(prev => ({ ...prev, ...sizes })),
    sortBy: (id: Column) => setSort(nextSort(sort, id)),
    toggle: (id: Column) => setLayout({ order, hidden: hidden.includes(id) ? hidden.filter(x => x !== id) : [...hidden, id] }),
    move: (id: Column, target: Column) => setLayout({ order: moveColumn(order, id, target), hidden }),
    toggleLook: (key: keyof Look) => setLook(prev => ({ ...defaultLook, ...prev, [key]: !{ ...defaultLook, ...prev }[key] })),
    reset: () => { setLayout(defaults); setWidths({}); setSort([]) },
  }
}
