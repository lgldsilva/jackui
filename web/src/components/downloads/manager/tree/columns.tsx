import type { TFunction } from 'i18next'
import type { TreeNode } from '../../../../lib/fileTree'
import { formatBytes, formatDate, formatDurationShort, formatRate } from '../../../../lib/format'
import type { FileRow } from '../files'
import { fileState, type Totals } from './model'

/** Persisted in the hidden-columns and widths preferences: never rename one. */
export type Column = 'name' | 'size' | 'progress' | 'state' | 'rate' | 'eta'
export type Line = { node: TreeNode; row?: FileRow; totals?: Totals }
type ColumnDef = {
  id: Column
  label: string
  width: number
  value: (l: Line) => number | string
  /** Undefined leaves the cell empty: a folder has no state of its own. */
  render: (l: Line, t: TFunction) => React.ReactNode
}

const stateOrder = ['failed', 'moving', 'downloading', 'uploading', 'queued', 'paused', 'completed', 'archived']
const size = ({ row, totals }: Line) => row?.size ?? totals?.size ?? 0
export const percent = ({ row, totals }: Line) => row?.progress ?? totals?.progress ?? 0
/** A Drive upload has its rate on `up`; no file has both. */
const rate = ({ row }: Line) => row?.down ?? row?.up
/** Empty while nothing moves. */
export const rateText = (l: Line) => rate(l) ? (l.row?.down ? '↓ ' : '↑ ') + formatRate(rate(l)!) : ''
export const sizeText = (l: Line) => size(l) > 0 ? formatBytes(size(l)) : '—'

function finish({ row }: Line, t: TFunction) {
  if (row?.completedAt) return <span title={row.completedAt}>{formatDate(row.completedAt)}</span>
  if (!row?.eta) return row && '—'
  const when = row.predictedAt && formatDate(new Date(row.predictedAt).toISOString())
  return <span title={when ? t('manager.predicted', { when }) : undefined}>{formatDurationShort(row.eta)}</span>
}

/** Every column but the name, which the row draws itself. */
export const columns: readonly ColumnDef[] = [
  { id: 'name', label: 'manager.name', width: 180, value: l => l.node.name, render: () => null },
  { id: 'size', label: 'manager.size', width: 90, value: size, render: sizeText },
  {
    id: 'progress', label: 'manager.progress', width: 130, value: percent,
    render: l => <><progress value={percent(l)} max={100} aria-hidden/><span>{Math.floor(percent(l))}%</span></>,
  },
  {
    id: 'state', label: 'manager.state', width: 110, value: ({ row }) => row ? stateOrder.indexOf(fileState(row)) : -1,
    render: ({ row }, t) => row && <span data-state={fileState(row)}>{t(`manager.tree.states.${fileState(row)}`)}</span>,
  },
  { id: 'rate', label: 'manager.tree.rate', width: 100, value: l => rate(l) ?? -1, render: l => l.row && (rate(l) ? formatRate(rate(l)!) : '—') },
  { id: 'eta', label: 'manager.eta', width: 90, value: l => l.row?.eta ?? -1, render: finish },
]
export const optional: readonly Column[] = ['rate', 'eta']
export const defaultWidths = Object.fromEntries(columns.map(c => [c.id, c.width])) as Record<Column, number>

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

/** Ties (and folders, which have no state or rate) fall back to the name. */
export function compareLines(a: Line, b: Line, id: Column, dir: number): number {
  const { value } = columns.find(c => c.id === id)!
  const x = value(a), y = value(b)
  const names = collator.compare(a.node.name, b.node.name)
  if (typeof x === 'string') return dir * names
  return dir * (x - Number(y)) || names
}
