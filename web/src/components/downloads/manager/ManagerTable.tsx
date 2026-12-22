import { useState, type PointerEvent } from 'react'
import { ArrowDown, ArrowUp } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { usePersistedState } from '../../../lib/storage'
import { columns, compareRows, defaultWidths, type Column, type ColumnDef } from './columns'
import { ManagerRow } from './ManagerRow'
import type { Row } from './queue'

type Props = {
  rows: Row[]
  active?: string
  selected: Set<string>
  select: (ids: Set<string>) => void
  inspect: (r: Row) => void
  menu: (r: Row, x: number, y: number) => void
  disabled: boolean
}

function startResize(event: PointerEvent, size: number, change: (width: number) => void) {
  const x = event.clientX
  const element = event.currentTarget as HTMLElement
  element.setPointerCapture(event.pointerId)
  element.onpointermove = e => change(Math.max(68, Math.min(580, size + e.clientX - x)))
  element.onlostpointercapture = () => { element.onpointermove = null }
}

export function ManagerTable(p: Readonly<Props>) {
  const { t } = useTranslation()
  const [saved, setSizes] = usePersistedState('downloads.widths', defaultWidths)
  const sizes = { ...defaultWidths, ...saved }
  const [preferences, hide] = usePersistedState<Column[]>('downloads.hidden', [])
  const hidden = Array.isArray(preferences) ? preferences : []
  const [sort, setSort] = useState<{ column: ColumnDef; dir: number }>()
  const shown = columns.filter(c => c.id === 'name' || !hidden.includes(c.id))
  const template = shown.map(({ id }) => id === 'name' ? `minmax(${sizes.name}px,1fr)` : sizes[id]+'px').join(' ')
  const sorted = sort ? [...p.rows].sort((a,b) => sort.dir * compareRows(a,b,sort.column)) : p.rows
  const all = sorted.length > 0 && sorted.every(r => p.selected.has(r.id))
  const width = (c: Column, n: number) => setSizes(prev => ({ ...prev, [c]: n }))
  const toggle = (r: Row) => {
    const next = new Set(p.selected)
    if (!next.delete(r.id)) next.add(r.id)
    p.select(next)
  }
  return <div className="dm-scroll">
    <div className="dm-grid" style={{ gridTemplateColumns: '30px ' + template + ' 36px' }}>
      <div className="dm-head">
        <input type="checkbox" aria-label={t('manager.selectAll')} disabled={p.disabled || !sorted.length}
          ref={el => { if (el) el.indeterminate = !all && p.selected.size > 0 }}
          checked={all} onChange={() => p.select(new Set(all ? [] : sorted.map(r => r.id)))}/>
        {shown.map(c => <div key={c.id} className={'dm-label dm-'+c.id}>
          <button onClick={() => setSort({ column: c, dir: sort?.column === c ? -sort.dir : 1 })}>
            {t(c.label)} {sort?.column === c && (sort.dir > 0 ? <ArrowUp size={12}/> : <ArrowDown size={12}/>)}
          </button>
          <span className="dm-handle" onPointerDown={e => startResize(e, e.currentTarget.parentElement?.offsetWidth ?? sizes[c.id], n => width(c.id,n))}/>
        </div>)}
        <ColumnOptions hidden={hidden} hide={hide} reset={() => { setSizes(defaultWidths); hide([]); setSort(undefined) }}/>
      </div>
      {sorted.map(r => <ManagerRow key={r.id} row={r} columns={shown} active={p.active === r.id}
        checked={p.selected.has(r.id)} disabled={p.disabled} toggle={toggle} inspect={p.inspect} menu={p.menu}/>)}
    </div>
    {!sorted.length && <p className="p-5 text-center">{t('manager.empty')}</p>}
  </div>
}

function ColumnOptions({hidden,hide,reset}: Readonly<{hidden: Column[]; hide: (v: Column[]) => void; reset: () => void}>) {
  const { t } = useTranslation()
  return <details className="dm-columns">
    <summary aria-label={t('manager.columns')} title={t('manager.columns')}>•••</summary>
    <div>{columns.slice(1).map(({ id, label }) => <label key={id}>
      <input type="checkbox" checked={!hidden.includes(id)} onChange={() => hide(hidden.includes(id) ? hidden.filter(x => x !== id) : [...hidden,id])}/>
      {t(label)}</label>)}
      <button onClick={reset}>{t('manager.reset')}</button>
    </div>
  </details>
}
