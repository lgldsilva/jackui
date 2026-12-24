import { useState, type DragEvent, type PointerEvent, type ReactNode } from 'react'
import { ArrowDown, ArrowUp, MoreHorizontal } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import type { Column } from './columns'
import { clampWidth } from './fitColumns'
import type { TableMenuAt } from './TableMenu'
import type { TablePrefs } from './useTablePrefs'

function startResize(event: PointerEvent, size: number, change: (width: number) => void) {
  const x = event.clientX
  const element = event.currentTarget as HTMLElement
  element.setPointerCapture(event.pointerId)
  element.onpointermove = e => change(clampWidth(size + e.clientX - x))
  element.onlostpointercapture = () => { element.onpointermove = null }
}

/** Dragging a header over another one shows where it lands. */
function useColumnDrag(move: TablePrefs['move']) {
  const [drag, setDrag] = useState<{ id: Column; over?: Column }>()
  return (id: Column) => ({
    'data-over': drag?.over === id && drag.id !== id,
    onDragStart: (e: DragEvent) => { e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', ''); setDrag({ id }) },
    onDragOver: (e: DragEvent) => {
      if (!drag) return // a file or a magnet: the page takes it
      e.preventDefault(); e.stopPropagation()
      if (drag.over !== id) setDrag({ ...drag, over: id })
    },
    onDrop: (e: DragEvent) => {
      if (!drag) return
      e.preventDefault(); e.stopPropagation()
      if (drag.id !== id) move(drag.id, id)
      setDrag(undefined)
    },
    onDragEnd: () => setDrag(undefined),
  })
}

export function TableHead({ prefs, fit, openMenu, children }: Readonly<{
  prefs: TablePrefs; fit: (ids: readonly Column[]) => void; openMenu: (at: TableMenuAt) => void; children: ReactNode
}>) {
  const { t } = useTranslation()
  const dragging = useColumnDrag(prefs.move)
  const [sort] = prefs.sort
  return <div className="dm-head">
    {children}
    {prefs.shown.map(({ id, label }) => <div key={id} className={'dm-label dm-' + id} {...dragging(id)}>
      <button draggable title={t(label)} onClick={() => prefs.sortBy(id)}
        onContextMenu={e => { e.preventDefault(); openMenu({ x: e.clientX, y: e.clientY, opener: e.currentTarget, column: id }) }}>
        {t(label)} {sort?.id === id && (sort.dir > 0 ? <ArrowUp size={12}/> : <ArrowDown size={12}/>)}
      </button>
      <span className="dm-handle" onDoubleClick={() => fit([id])}
        onPointerDown={e => startResize(e, e.currentTarget.parentElement?.offsetWidth || prefs.widths[id], n => prefs.resize({ [id]: n }))}/>
    </div>)}
    <button type="button" className="dm-columns" aria-haspopup="menu" aria-label={t('manager.columns')} title={t('manager.columns')} onClick={e => {
      const box = e.currentTarget.getBoundingClientRect()
      openMenu({ x: box.left, y: box.bottom, opener: e.currentTarget })
    }}><MoreHorizontal size={17} aria-hidden/></button>
  </div>
}
