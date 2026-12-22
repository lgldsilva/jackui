import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode, type RefObject } from 'react'
import { useTranslation } from 'react-i18next'
import './menu.css'

/** Where a menu opens, and what gets the focus back when it closes. */
export type MenuPoint = { x: number; y: number; opener: HTMLElement }

const ITEMS = '[role^=menuitem]'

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
function usePlacement(menu: MenuPoint, box: RefObject<HTMLDivElement>, expanded: string) {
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

type Controls = {
  /** The submenu open now, by its `data-submenu`. */
  expanded: string
  toggle: (id: string) => void
  leave: () => void
}

/** The popup shell of the manager's menus: top layer, focus, keys, placement.
 * The items are the caller's, each with a role that starts with "menuitem". */
export function MenuDialog({ menu, label, close, children }: Readonly<{
  menu: MenuPoint; label: string; close: () => void; children: (c: Controls) => ReactNode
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
  const { expanded, onKeyDown, toggle } = useMenuKeys(box, leave)
  const place = usePlacement(menu, box, expanded)
  return <dialog ref={dialog} onCancel={leave} onContextMenu={e => e.preventDefault()} className="dm-context">
    <button className="dm-overlay" tabIndex={-1} aria-label={t('manager.close')} onClick={leave}/>
    <div ref={box} role="menu" tabIndex={-1} aria-label={label} className="dm-menu" style={place} onKeyDown={onKeyDown}>
      {children({ expanded, toggle, leave })}
    </div>
  </dialog>
}
