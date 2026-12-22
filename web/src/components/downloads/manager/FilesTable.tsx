import { useEffect, useRef, useState, type PointerEvent } from 'react'
import { ArrowDown, ArrowUp, Cloud, File, Info, Radio } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { usePersistedState } from '../../../lib/storage'
import { formatBytes, formatDate, formatRate, formatDurationShort } from '../../../lib/format'
import { fileEta } from './rates'
import type { Row } from './queue'
import type { FileRow } from './files'
import './files.css'

// Flat individual-files table. Mirrors the classic manager table's DOM and
// class names (scroll, selection, sorting, column options and resize all keep
// working — e2e selectors included) and adds per-file specifics: the kind
// icon, the parent torrent sub-label, the file's own estimated rate and the
// ETA cell carrying the predicted finish (or the real completedAt).

const defaults = { name: 140, state: 108, size: 90, progress: 116, down: 100, up: 100, ratio: 64, eta: 78 }
/** Torrent-level upload/ratio live in the DETAILS panel; the per-file columns
 * stay hidden by default (still re-enableable from the column picker). */
const DEFAULT_HIDDEN: Column[] = ['ratio'] // upload stays visible; ratio stays pickable
type Column = keyof typeof defaults
const columns = Object.keys(defaults) as Column[]
const kindIcons = { local: File, stream: Radio, drive: Cloud }
const kindLabels = { local: 'manager.kindLocal', stream: 'manager.kindStream', drive: 'manager.kindDrive' }

type Props = {
  rows: readonly (FileRow & Partial<Row>)[]
  rates?: ReadonlyMap<string, number>
  active?: string
  selected: ReadonlySet<string>
  select: (ids: Set<string>) => void
  inspect: (r: FileRow) => void
  menu: (r: FileRow, x: number, y: number) => void
  disabled: boolean
  /** Show the “of {{parent}}” sub-label under the name. The Details panel
   * already shows the parent as its title — pass false there to avoid
   * repeating it on every row. */
  showParent?: boolean
  /** Offset paging owned by the PARENT (useFilePages): when present, the
   * column sort runs over ALL the rows BEFORE the page slice, so page 2 of a
   * sorted list is the sorted list's true second page — never a re-sorted
   * page. Server-paged callers (Drive packs) omit it and pass exactly one
   * page, which is never re-cut here. Page is 1-based. */
  paging?: { page: number; pageSize: number }
}

function startResize(event: PointerEvent, size: number, change: (width: number) => void) {
  const x = event.clientX
  const element = event.currentTarget as HTMLElement
  element.setPointerCapture(event.pointerId)
  element.onpointermove = e => change(Math.max(68, Math.min(580, size + e.clientX - x)))
  element.onlostpointercapture = () => { element.onpointermove = null }
}

function compare(a: FileRow & Partial<Row>, b: FileRow & Partial<Row>, key: Column) {
  if (key === 'eta') return (a.eta ?? -1) - (b.eta ?? -1)
  const x = a[key], y = b[key]
  if (typeof x === 'string') return x.localeCompare(String(y), undefined, { numeric: true })
  return (x ?? -1) - Number(y ?? -1)
}

function etaCell(r: FileRow & Partial<Row>, predicted: (row: FileRow & Partial<Row>) => string) {
  if (r.completedAt) return <span title={r.completedAt}>{formatDate(r.completedAt)}</span>
  if (r.eta && r.eta > 0) return <span title={predicted(r)}>{formatDurationShort(r.eta)}</span>
  return '—'
}

/** Cell values: the file's OWN download rate and OWN upload only — Drive
 * rateBps is upload (never download), and per-file rows NEVER repeat the
 * torrent's upload/ratio (the details panel owns the shared stats). */
function cells(r: FileRow & Partial<Row>, rates: ReadonlyMap<string, number> | undefined, now: number) {
  const rate = r.down ?? rates?.get(r.id)
  const eta = r.eta ?? fileEta({ size: r.size, downloaded: r.downloaded, state: r.state }, rates?.get(r.id), now)?.eta
  return { rate, eta, up: r.up, ratio: r.ratio }
}

export function FilesTable(p: Readonly<Props>) {
  const { t } = useTranslation()
  const [saved, setSizes] = usePersistedState('downloads.files.widths', defaults)
  const sizes = { ...defaults, ...saved }
  const [preferences, hide] = usePersistedState<Column[]>('downloads.files.hidden', DEFAULT_HIDDEN)
  const hidden = Array.isArray(preferences) ? preferences : DEFAULT_HIDDEN
  const [sort, setSort] = useState<{ key: Column; dir: number }>()
  const shown = columns.filter(c => c === 'name' || !hidden.includes(c))
  const template = shown.map(c => c === 'name' ? `minmax(${sizes.name}px,1fr)` : sizes[c] + 'px').join(' ')
  // Sort the WHOLE collection first, then cut the page — the parent owns the
  // offset (useFilePages), this component only applies it to the sorted rows.
  const sortedAll = sort ? [...p.rows].sort((a, b) => sort.dir * compare(a, b, sort.key)) : p.rows
  const start = p.paging ? (p.paging.page - 1) * p.paging.pageSize : 0
  const sorted = p.paging ? sortedAll.slice(start, start + p.paging.pageSize) : sortedAll
  // A page turn (or size change) returns the table scroll to the top; the
  // parent scrolling (window/panel) is untouched.
  const scrollRef = useRef<HTMLDivElement>(null)
  const pageKey = p.paging ? p.paging.page + ':' + p.paging.pageSize : undefined
  useEffect(() => {
    if (pageKey !== undefined && scrollRef.current) scrollRef.current.scrollTop = 0
  }, [pageKey])
  const all = sorted.length > 0 && sorted.every(r => p.selected.has(r.id))
  const togglePage = () => {
    const next = new Set(p.selected)
    for (const row of sorted) {
      if (all) next.delete(row.id)
      else next.add(row.id)
    }
    p.select(next)
  }
  const width = (c: Column, n: number) => setSizes(prev => ({ ...prev, [c]: n }))
  const now = Date.now()
  const predicted = (r: FileRow & Partial<Row>) =>
    r.predictedAt ? t('manager.predicted', { when: formatDate(new Date(r.predictedAt).toISOString()) }) : ''
  const toggle = (r: FileRow) => {
    const next = new Set(p.selected)
    if (!next.delete(r.id)) next.add(r.id)
    p.select(next)
  }
  const cell = (r: FileRow & Partial<Row>, c: Column) => {
    const v = cells(r, p.rates, now)
    switch (c) {
      case 'name': {
        const Icon = kindIcons[r.kind]
        return <>
          <Icon size={15} className="dm-kind" aria-label={t(kindLabels[r.kind])}/>
          <span className="truncate">{r.name}</span>
          {p.showParent !== false && r.parentName !== r.name && <span className="dm-file-parent truncate">{t('manager.ofTorrent', { name: r.parentName })}</span>}
        </>
      }
      case 'size': return r.size > 0 ? formatBytes(r.size) : '—'
      case 'progress': return <><progress value={r.progress} max={100}/>{Math.floor(r.progress)}%</>
      case 'down': return v.rate === undefined || v.rate === null ? '—' : formatRate(v.rate)
      case 'up': return v.up === undefined || v.up === null ? '—' : formatRate(v.up)
      case 'eta': return etaCell({ ...r, eta: v.eta }, predicted)
      case 'ratio': return v.ratio?.toFixed(2) ?? '—'
    }
  }
  const cellTitle = (c: Column, r: FileRow & Partial<Row>): string | undefined => {
    if (c === 'name') return r.name
    if (c === 'eta') return predicted(r)
    return undefined
  }
  return <div className="dm-scroll" ref={scrollRef}>
    <div className="dm-grid" style={{ gridTemplateColumns: '30px ' + template + ' 36px' }}>
      <div className="dm-head">
        <input type="checkbox" aria-label={t('manager.selectAll')} disabled={p.disabled || !sorted.length}
          ref={el => { if (el) el.indeterminate = !all && sorted.some(r => p.selected.has(r.id)) }}
          checked={all} onChange={togglePage}/>
        {shown.map(c => <div key={c} className={'dm-label dm-' + c}>
          <button onClick={() => setSort({ key: c, dir: sort?.key === c ? -sort.dir : 1 })}>
            {t(`manager.${c}`)} {sort?.key === c && (sort.dir > 0 ? <ArrowUp size={12}/> : <ArrowDown size={12}/>)}
          </button>
          <span className="dm-handle" onPointerDown={e => startResize(e, e.currentTarget.parentElement?.offsetWidth ?? sizes[c], n => width(c, n))}/>
        </div>)}
        <details className="dm-columns">
          <summary aria-label={t('manager.columns')} title={t('manager.columns')}>•••</summary>
          <div>{columns.slice(1).map(c => <label key={c}>
            <input type="checkbox" checked={!hidden.includes(c)} onChange={() => hide(hidden.includes(c) ? hidden.filter(x => x !== c) : [...hidden, c])}/>
            {t(`manager.${c}`)}</label>)}
            <button onClick={() => { setSizes(defaults); hide([]); setSort(undefined) }}>{t('manager.reset')}</button>
          </div>
        </details>
      </div>
      {sorted.map(r => <div key={r.id} className="dm-row" data-active={p.active === r.id} data-checked={p.selected.has(r.id)}>
        <input type="checkbox" aria-label={r.name} disabled={p.disabled} checked={p.selected.has(r.id)}
          onChange={() => toggle(r)}/>
        {shown.map(c => <div key={c} className={'dm-' + c} title={cellTitle(c, r)}>
          {c === 'state' ? <span data-state={r.state}>{t(`manager.${r.state}`)}</span> : cell(r, c)}
        </div>)}
        <span className="dm-mobile">{Math.floor(r.progress)}% · {t(`manager.${r.state}`)} · {[
          r.down ? '↓ ' + formatRate(r.down) : '',
          r.up ? '↑ ' + formatRate(r.up) : '',
        ].filter(Boolean).join(' ') || '—'}</span>
        <button className="dm-hit" disabled={p.disabled} onClick={() => p.inspect(r)}
          onContextMenu={p.disabled ? undefined : e => { e.preventDefault(); p.menu(r, e.clientX, e.clientY) }}
          aria-label={t('manager.details') + ' ' + r.name}><Info size={16}/></button>
      </div>)}
    </div>
    {!sorted.length && <p className="p-5 text-center">{t('manager.empty')}</p>}
  </div>
}
