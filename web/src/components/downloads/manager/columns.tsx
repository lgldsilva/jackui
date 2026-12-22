import type { ReactNode } from 'react'
import type { TFunction } from 'i18next'
import { Cloud, File, Folder, ShieldAlert } from 'lucide-react'
import { formatBytes, formatRate, formatDurationShort } from '../../../lib/format'
import { StateLabel } from './StateLabel'
import { stateRank } from './states'
import type { Row } from './queue'

/** Persisted in the hidden-columns and widths preferences: never rename one. */
export type Column = 'name' | 'state' | 'size' | 'progress' | 'down' | 'up' | 'ratio' | 'eta'
export type ColumnDef = {
  id: Column
  label: string
  width: number
  /** Sort value; undefined sorts as the lowest number. */
  value: (r: Row) => string | number | undefined
  render: (r: Row, t: TFunction) => ReactNode
  title?: (r: Row) => string
}

export function speed(v?: number) {
  return v === undefined ? '—' : formatRate(v)
}

function icon(r: Row) {
  if (r.nodes) return <Cloud size={16}/>
  return r.files.length === 1 ? <File size={15}/> : <Folder size={16}/>
}

/** Every column of the queue, in display order. */
export const columns: readonly ColumnDef[] = [
  {
    id: 'name', label: 'manager.name', width: 140, value: r => r.name, title: r => r.name,
    render: r => <>{icon(r)}
      <span className="truncate">{r.name}</span>{r.risk && <ShieldAlert className="dm-risk" size={15} aria-label="H&R"/>}</>,
  },
  {
    id: 'state', label: 'manager.state', width: 108, value: stateRank,
    render: r => <StateLabel row={r}/>,
  },
  { id: 'size', label: 'manager.size', width: 90, value: r => r.size, render: r => r.size > 0 ? formatBytes(r.size) : '—' },
  {
    id: 'progress', label: 'manager.progress', width: 116, value: r => r.progress,
    render: r => <><progress value={r.progress} max={100}/>{Math.floor(r.progress)}%</>,
  },
  { id: 'down', label: 'manager.down', width: 100, value: r => r.down, render: r => speed(r.down) },
  { id: 'up', label: 'manager.up', width: 100, value: r => r.up, render: r => speed(r.up) },
  { id: 'ratio', label: 'manager.ratio', width: 64, value: r => r.ratio, render: r => r.ratio?.toFixed(2) ?? '—' },
  { id: 'eta', label: 'manager.eta', width: 78, value: r => r.eta, render: r => r.eta ? formatDurationShort(r.eta) : '—' },
]

export const defaultWidths = Object.fromEntries(columns.map(c => [c.id, c.width])) as Record<Column, number>

export function compareRows(a: Row, b: Row, { value }: ColumnDef) {
  const x = value(a), y = value(b)
  if (typeof x === 'string') return x.localeCompare(String(y), undefined, { numeric: true })
  return (x ?? -1) - Number(y ?? -1)
}
