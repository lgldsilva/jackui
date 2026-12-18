import { useState, type PointerEvent } from 'react'
import { ArrowDown, ArrowUp, Cloud, File, Folder, Info, ShieldAlert } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { usePersistedState } from '../../../lib/storage'
import { formatBytes, formatRate, formatDurationShort } from '../../../lib/format'
import type { Row } from './queue'

const defaults = { name: 140, state: 108, size: 90, progress: 116, down: 100, up: 100, ratio: 64, eta: 78 }
type Column = keyof typeof defaults
const columns = Object.keys(defaults) as Column[]
type Props = {
  rows: Row[]
  active?: string
  selected: Set<string>
  select: (ids: Set<string>) => void
  inspect: (r: Row) => void
  menu: (r: Row, x: number, y: number) => void
  disabled: boolean
}

export function speed(v?: number) {
  return v === undefined ? '—' : formatRate(v)
}

function cell(row: Row, col: Column) {
  switch (col) {
    case 'name': return <>{row.nodes ? <Cloud size={16}/> : row.files.length === 1 ? <File size={15}/> : <Folder size={16}/>}
      <span className="truncate">{row.name}</span>{row.risk && <ShieldAlert className="dm-risk" size={15} aria-label="H&R"/>}</>
    case 'size': return row.size > 0 ? formatBytes(row.size) : '—'
    case 'progress': return <><progress value={row.progress} max={100}/>{Math.floor(row.progress)}%</>
    case 'down': return speed(row.down)
    case 'up': return speed(row.up)
    case 'eta': return row.eta ? formatDurationShort(row.eta) : '—'
    case 'ratio': return row.ratio?.toFixed(2) ?? '—'
  }
}

function startResize(event: PointerEvent, size: number, change: (width: number) => void) {
  const x = event.clientX
  const element = event.currentTarget as HTMLElement
  element.setPointerCapture(event.pointerId)
  element.onpointermove = e => change(Math.max(68, Math.min(580, size + e.clientX - x)))
  element.onlostpointercapture = () => { element.onpointermove = null }
}

function compare(a: Row, b: Row, key: Column) {
  const x = a[key], y = b[key]
  if (typeof x === 'string') return x.localeCompare(String(y), undefined, { numeric: true })
  return (x ?? -1) - Number(y ?? -1)
}

export function ManagerTable(p: Readonly<Props>) {
  const { t } = useTranslation()
  const [saved, setSizes] = usePersistedState('downloads.widths', defaults)
  const sizes = { ...defaults, ...saved }
  const [preferences, hide] = usePersistedState<Column[]>('downloads.hidden', [])
  const hidden = Array.isArray(preferences) ? preferences : []
  const [sort, setSort] = useState<{ key: Column; dir: number }>()
  const shown = columns.filter(c => c === 'name' || !hidden.includes(c))
  const template = shown.map(c => c === 'name' ? `minmax(${sizes.name}px,1fr)` : sizes[c]+'px').join(' ')
  const sorted = sort ? [...p.rows].sort((a,b) => sort.dir * compare(a,b,sort.key)) : p.rows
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
        {shown.map(c => <div key={c} className={'dm-label dm-'+c}>
          <button onClick={() => setSort({ key: c, dir: sort?.key === c ? -sort.dir : 1 })}>
            {t(`manager.${c}`)} {sort?.key === c && (sort.dir > 0 ? <ArrowUp size={12}/> : <ArrowDown size={12}/>)}
          </button>
          <span className="dm-handle" onPointerDown={e => startResize(e, e.currentTarget.parentElement?.offsetWidth ?? sizes[c], n => width(c,n))}/>
        </div>)}
        <ColumnOptions hidden={hidden} hide={hide} reset={() => { setSizes(defaults); hide([]); setSort(undefined) }}/>
      </div>
      {sorted.map(r => <div key={r.id} className="dm-row" data-active={p.active === r.id} data-checked={p.selected.has(r.id)}>
        <input type="checkbox" aria-label={r.name} disabled={p.disabled} checked={p.selected.has(r.id)}
          onChange={() => toggle(r)}/>
        {shown.map(c => <div key={c} className={'dm-'+c} title={c === 'name' ? r.name : undefined}>
          {c === 'state' ? <span data-state={r.state}>{t(`manager.${r.state}`)}</span> : cell(r,c)}
        </div>)}
        <span className="dm-mobile">{Math.floor(r.progress)}% · {t(`manager.${r.state}`)} · {speed(r.down || r.up)}</span>
        <button className="dm-hit" onClick={() => p.inspect(r)}
          onContextMenu={e => { e.preventDefault(); p.menu(r,e.clientX,e.clientY) }}
          aria-label={t('manager.details')+' '+r.name}><Info size={16}/></button>
      </div>)}
    </div>
    {!sorted.length && <p className="p-5 text-center">{t('manager.empty')}</p>}
  </div>
}

function ColumnOptions({hidden,hide,reset}: Readonly<{hidden: Column[]; hide: (v: Column[]) => void; reset: () => void}>) {
  const { t } = useTranslation()
  return <details className="dm-columns">
    <summary aria-label={t('manager.columns')} title={t('manager.columns')}>•••</summary>
    <div>{columns.slice(1).map(c => <label key={c}>
      <input type="checkbox" checked={!hidden.includes(c)} onChange={() => hide(hidden.includes(c) ? hidden.filter(x => x !== c) : [...hidden,c])}/>
      {t(`manager.${c}`)}</label>)}
      <button onClick={reset}>{t('manager.reset')}</button>
    </div>
  </details>
}
