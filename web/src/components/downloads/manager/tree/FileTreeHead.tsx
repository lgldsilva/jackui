import type { PointerEvent } from 'react'
import { ArrowDown, ArrowUp } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { columns, type Column } from './columns'
import { ColumnsMenu } from './ColumnsMenu'
import { TriCheckbox } from './FileTreeRow'
import type { Totals } from './model'
import type { ColumnPrefs } from './useColumnPrefs'
import type { Sort } from './useFileTree'

function startResize(event: PointerEvent, size: number, change: (width: number) => void) {
  const x = event.clientX
  const element = event.currentTarget as HTMLElement
  element.setPointerCapture(event.pointerId)
  element.onpointermove = e => change(Math.max(68, Math.min(580, size + e.clientX - x)))
  element.onlostpointercapture = () => { element.onpointermove = null }
}

const direction = (dir: number) => dir > 0 ? 'ascending' : 'descending'

export function FileTreeHead({ prefs, sort, setSort, all, selectAll }: Readonly<{
  prefs: ColumnPrefs; sort: Sort; setSort: (s: Sort) => void
  /** Totals of everything listed; without selectAll there is no checkbox. */
  all: Totals; selectAll?: () => void
}>) {
  const { t } = useTranslation()
  const by = (id: Column) => setSort({ id, dir: sort.id === id ? -sort.dir : 1 })
  return <div role="row" className="dm-head ft-head" aria-rowindex={1}>
    <div role="columnheader" className="ft-check" data-part={selectAll ? 'all' : undefined}>
      {selectAll && <TriCheckbox tabIndex={0} label={t('manager.tree.selectAll')} total={all.files} chosen={all.selected}/>}
    </div>
    {columns.filter(c => prefs.shown.includes(c.id)).map(({ id, label }) => <div key={id} role="columnheader" className={'dm-label dm-' + id}
      aria-sort={sort.id === id ? direction(sort.dir) : 'none'}>
      <button type="button" onClick={() => by(id)}>
        {t(label)} {sort.id === id && (sort.dir > 0 ? <ArrowUp size={12} aria-hidden/> : <ArrowDown size={12} aria-hidden/>)}
      </button>
      <span className="dm-handle" onPointerDown={e => startResize(e, e.currentTarget.parentElement?.offsetWidth || prefs.widths[id], n => prefs.resize(id, n))}/>
    </div>)}
    <div role="columnheader" className="ft-more">
      <ColumnsMenu prefs={prefs} reset={() => { prefs.reset(); setSort({ id: 'name', dir: 1 }) }}/>
    </div>
  </div>
}

