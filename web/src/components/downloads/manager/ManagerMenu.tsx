import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type RefObject } from 'react'
import { Check, ChevronDown, ChevronRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { panels, type Panel } from './Details'
import { commonPriority, copyKinds, copyValues, type ActionId, type Planned } from './rowActions'
import { countRows } from './filters'
import type { Row } from './queue'
import './menu.css'

/** `id` is the row it was opened on; without one it acts on the selection. */
export type Menu = { id?: string; x: number; y: number; opener: HTMLElement }
type Choice = { value: string; label: string; checked?: boolean }

const ITEMS = '[role^=menuitem]'

function choicesOf({ action, rows }: Planned): Choice[] | undefined {
  if (action.id === 'copy') return copyKinds.filter(k => copyValues(rows, k).length).map(k => ({ value: k, label: `manager.menu.copy_${k}` }))
  if (action.id !== 'priority') return undefined
  const current = commonPriority(rows)
  return (['low', 'normal', 'high'] as const).map(v => ({
    value: v, checked: v === current, label: 'downloads.page.priority' + v[0].toUpperCase() + v.slice(1),
  }))
}

/** Arrow keys (wrapping), Home and End between the visible items. */
function moveFocus(root: HTMLElement, key: string): boolean {
  const items = [...root.querySelectorAll<HTMLElement>(ITEMS)]
  const at = items.indexOf(document.activeElement as HTMLElement)
  const next: Record<string, number> = { ArrowDown: (at + 1) % items.length, ArrowUp: at > 0 ? at - 1 : items.length - 1, Home: 0, End: items.length - 1 }
  if (!(key in next)) return false
  items[next[key]].focus()
  return true
}

/** Keeps the menu inside the viewport, also when a submenu makes it taller. */
function usePlacement(menu: Menu, box: RefObject<HTMLDivElement>, expanded: string) {
  const [place, setPlace] = useState({ left: menu.x, top: menu.y })
  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    setPlace({
      left: Math.max(0, Math.min(menu.x, innerWidth - el.offsetWidth)),
      top: Math.max(0, Math.min(menu.y, innerHeight - el.offsetHeight)),
    })
  }, [menu.x, menu.y, box, expanded])
  return place
}

function ActionItem({ planned, multiple, expanded, toggle, pick }: Readonly<{
  planned: Planned; multiple: boolean; expanded: boolean
  toggle: () => void; pick: (value?: string) => void
}>) {
  const { t } = useTranslation()
  const { action, rows } = planned
  const name = t(action.label)
  const label = multiple ? t('manager.menu.counted', { action: name, count: countRows(rows) }) : name
  const choices = choicesOf(planned)
  if (!choices) return <button role="menuitem" tabIndex={-1} title={action.hint && t(action.hint)} onClick={() => pick()}>{label}</button>
  const Icon = expanded ? ChevronDown : ChevronRight
  return <>
    <button role="menuitem" tabIndex={-1} aria-haspopup="menu" aria-expanded={expanded} data-submenu={action.id} onClick={toggle}>
      {label}<Icon size={14} aria-hidden/>
    </button>
    {expanded && <div role="menu" className="dm-submenu" aria-label={name}>
      {choices.map(c => <button key={c.value} tabIndex={-1} role={c.checked === undefined ? 'menuitem' : 'menuitemradio'}
        aria-checked={c.checked} onClick={() => pick(c.value)}>{t(c.label)}{c.checked && <Check size={14} aria-hidden/>}</button>)}
    </div>}
  </>
}

/** Submenus open in place, so they work the same by keyboard, mouse and touch. */
function useMenuKeys(box: RefObject<HTMLDivElement>, leave: () => void) {
  const [expanded, setExpanded] = useState('')
  const parent = (id: string) => box.current?.querySelector<HTMLElement>(`[data-submenu="${id}"]`)
  // After expanding (keyboard or pointer) the first choice takes the focus.
  useEffect(() => {
    if (expanded) box.current?.querySelector<HTMLElement>(`.dm-submenu ${ITEMS}`)?.focus()
  }, [expanded, box])
  function collapse() {
    parent(expanded)?.focus()
    setExpanded('')
  }
  function onKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    const own = (e.target as HTMLElement).dataset.submenu
    if (e.key === 'Tab') leave()
    else if (e.key === 'ArrowRight' && own) setExpanded(own)
    else if ((e.key === 'ArrowLeft' || e.key === 'Escape') && expanded) collapse()
    else if (!moveFocus(e.currentTarget, e.key)) return
    e.preventDefault()
  }
  return { expanded, onKeyDown, toggle: (id: string) => expanded === id ? collapse() : setExpanded(id) }
}

/** title: the menu acts on what a filter lists, not on the selection. */
export function ManagerMenu({ menu, rows, planned, title, run, open, close }: Readonly<{
  menu: Menu; rows: readonly Row[]; planned: readonly Planned[]; title?: string
  run: (id: ActionId, rows: Row[], value?: string) => void
  open?: (id: string, p: Panel) => void; close: () => void
}>) {
  const { t } = useTranslation()
  const dialog = useRef<HTMLDialogElement>(null)
  const box = useRef<HTMLDivElement>(null)
  // The dialog leaves the top layer BEFORE the action runs: while it is modal
  // everything else is inert, including the clipboard fallback's textarea.
  function leave() {
    dialog.current?.close?.()
    menu.opener.focus({ preventScroll: true })
    close()
  }
  // Before the placement: a closed dialog has no size to measure.
  useLayoutEffect(() => {
    dialog.current?.showModal()
    box.current?.querySelector<HTMLElement>(ITEMS)?.focus()
  }, [])
  const keys = useMenuKeys(box, leave)
  const place = usePlacement(menu, box, keys.expanded)
  const multiple = !!title || rows.length > 1
  const label = title ?? (multiple ? t('manager.selected', { total: rows.length }) : rows[0].name)
  return <dialog ref={dialog} onCancel={leave} onContextMenu={e => e.preventDefault()} className="dm-context">
    <button className="dm-overlay" tabIndex={-1} aria-label={t('manager.close')} onClick={leave}/>
    <div ref={box} role="menu" tabIndex={-1} aria-label={label} className="dm-menu" style={place} onKeyDown={keys.onKeyDown}>
      {multiple && <p role="presentation">{label}</p>}
      {planned.map((p, i) => <div key={p.action.id} role="presentation">
        {i > 0 && planned[i - 1].action.section !== p.action.section && <hr/>}
        <ActionItem planned={p} multiple={multiple} expanded={keys.expanded === p.action.id}
          toggle={() => keys.toggle(p.action.id)} pick={value => { leave(); run(p.action.id, p.rows, value) }}/>
      </div>)}
      {!planned.length && title && <button role="menuitem" tabIndex={-1} aria-disabled onClick={leave}>{t('manager.filterMenu.nothing')}</button>}
      {!multiple && <>
        <hr/>
        {panels.map(p => <button key={p} role="menuitem" tabIndex={-1} onClick={() => { leave(); open?.(rows[0].id, p) }}>{t(`manager.${p}`)}</button>)}
      </>}
    </div>
  </dialog>
}
