import { useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { Column } from './columns'
import { fitColumns } from './fitColumns'
import { ManagerRow, type OpenMenu } from './ManagerRow'
import type { Row } from './queue'
import { inverted } from './selection'
import { sortRows } from './sort'
import { TableHead } from './TableHead'
import { TableMenu, type TableMenuAt } from './TableMenu'
import { useRowSelection } from './useRowSelection'
import { useTablePrefs } from './useTablePrefs'
import './table.css'

type Props = {
  rows: readonly Row[]
  active?: string
  selected: Set<string>
  select: (ids: Set<string>) => void
  inspect: (r: Row) => void
  menu: OpenMenu
  disabled: boolean
}

export function ManagerTable(p: Readonly<Props>) {
  const { t } = useTranslation()
  const prefs = useTablePrefs()
  const { sort, look } = prefs
  const grid = useRef<HTMLDivElement>(null)
  const [menu, setMenu] = useState<TableMenuAt>()
  const sorted = useMemo(() => sortRows(p.rows, sort), [p.rows, sort])
  const all = sorted.length > 0 && sorted.every(r => p.selected.has(r.id))
  const fit = (ids: readonly Column[]) => { if (grid.current) prefs.resize(fitColumns(grid.current, ids)) }
  const selection = useRowSelection({ grid, rows: sorted, selected: p.selected, select: p.select, inspect: p.inspect, disabled: p.disabled })
  const invert = p.disabled || !sorted.length ? undefined : () => p.select(inverted(sorted.map(r => r.id), p.selected))
  return <div className="dm-scroll">
    <span id="dm-row-selected" hidden>{t('manager.rowSelected')}</span>
    <div ref={grid} className="dm-grid" data-zebra={look.zebra} data-colors={look.colors} data-compact={look.compact}
      style={{ gridTemplateColumns: '30px ' + prefs.template + ' 36px' }}>
      <TableHead prefs={prefs} fit={fit} openMenu={setMenu}>
        <input type="checkbox" aria-label={t('manager.selectAll')} disabled={p.disabled || !sorted.length}
          ref={el => { if (el) el.indeterminate = !all && p.selected.size > 0 }}
          checked={all} onChange={() => p.select(new Set(all ? [] : sorted.map(r => r.id)))}/>
      </TableHead>
      {sorted.map(r => <ManagerRow key={r.id} row={r} columns={prefs.shown} hideZeros={look.hideZeros} active={p.active === r.id}
        checked={p.selected.has(r.id)} disabled={p.disabled} selection={selection} menu={p.menu}/>)}
    </div>
    {!sorted.length && <p className="p-5 text-center">{t('manager.empty')}</p>}
    {menu && <TableMenu at={menu} prefs={prefs} fit={fit} invert={invert} close={() => setMenu(undefined)}/>}
  </div>
}
