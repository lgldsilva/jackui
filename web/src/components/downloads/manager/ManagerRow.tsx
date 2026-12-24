import { Info } from 'lucide-react'
import type { KeyboardEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { speed, type ColumnDef } from './columns'
import { stateOf, states } from './states'
import type { Row } from './queue'
import type { RowSelection } from './useRowSelection'

export type OpenMenu = (r: Row, x: number, y: number, opener: HTMLElement) => void
type Props = {
  row: Row
  columns: readonly ColumnDef[]
  hideZeros: boolean
  active: boolean
  checked: boolean
  disabled: boolean
  selection: RowSelection
  menu: OpenMenu
}

export function ManagerRow({ row, columns, hideZeros, active, checked, disabled, selection, menu }: Readonly<Props>) {
  const { t } = useTranslation()
  // Not every browser turns these keys into a contextmenu event.
  function keys(e: KeyboardEvent<HTMLElement>) {
    if (e.key !== 'ContextMenu' && !(e.shiftKey && e.key === 'F10')) return selection.key(row, e)
    e.preventDefault()
    const box = e.currentTarget.parentElement!.getBoundingClientRect()
    menu(row, box.left + 30, box.bottom, e.currentTarget)
  }
  return <div className="dm-row" data-id={row.id} data-active={active} data-checked={checked}>
    <input type="checkbox" aria-label={row.name} disabled={disabled} checked={checked} onKeyDown={keys}
      onChange={e => selection.toggle(row, (e.nativeEvent as MouseEvent).shiftKey)}/>
    {columns.map(c => <div key={c.id} className={'dm-'+c.id} title={c.title?.(row)}>{hideZeros && c.zero && c.value(row) === 0 ? null : c.render(row, t)}</div>)}
    <span className="dm-mobile">{Math.floor(row.progress)}% · {t(states[stateOf(row)].label)} · {speed(row.down || row.up)}</span>
    <button className="dm-hit" onClick={e => selection.click(row, e)} onKeyDown={keys}
      onContextMenu={e => { e.preventDefault(); menu(row,e.clientX,e.clientY,e.currentTarget) }}
      aria-describedby={checked ? 'dm-row-selected' : undefined}
      aria-label={t('manager.details')+' '+row.name}><Info size={16}/></button>
  </div>
}
