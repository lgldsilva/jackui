import { usePersistedState } from '../../../../lib/storage'
import { columns, defaultWidths, optional, type Column } from './columns'

export type ColumnPrefs = ReturnType<typeof useColumnPrefs>

/** Widths and hidden columns of the file list, kept in the browser. */
export function useColumnPrefs() {
  const [saved, setWidths] = usePersistedState<Partial<Record<Column, number>>>('downloads.tree.widths', {})
  const [preference, setHidden] = usePersistedState<Column[]>('downloads.tree.hidden', [...optional])
  const widths = { ...defaultWidths, ...saved }
  const hidden = Array.isArray(preference) ? preference : optional
  const shown = columns.map(c => c.id).filter(id => id === 'name' || !hidden.includes(id))
  return {
    widths, shown,
    template: shown.map(id => id === 'name' ? `minmax(${widths.name}px,1fr)` : widths[id] + 'px').join(' '),
    resize: (id: Column, width: number) => setWidths(prev => ({ ...prev, [id]: width })),
    toggle: (id: Column) => setHidden(hidden.includes(id) ? hidden.filter(x => x !== id) : [...hidden, id]),
    reset: () => { setWidths({}); setHidden([...optional]) },
  }
}
