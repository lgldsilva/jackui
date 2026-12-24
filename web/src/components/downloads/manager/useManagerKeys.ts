import { useEffect, useRef } from 'react'

type Handlers = {
  /** Undefined where the rows cannot be selected or removed. */
  selectAll?: () => void
  remove?: (rowId: string | undefined, files: boolean) => void
  escape: () => void
}

const LAYERS = '[role="dialog"],[role="alertdialog"],dialog[open],[data-player-shell]'
const TYPING = 'textarea,select,[contenteditable],[role="textbox"],input:not([type="checkbox"])'
// The details have lists and keys of their own, the page's rows are not theirs.
const FOREIGN = `${TYPING},.dm-detail`

/** Something is open over the page's rows. */
export const covered = () => document.querySelector(LAYERS) !== null

function find(e: KeyboardEvent) {
  const field = document.querySelector<HTMLInputElement>('.dm-search input')
  // Again, or covered by the details on a phone: the browser's own search.
  if (!field || document.activeElement === field || field.closest('[inert]')) return
  e.preventDefault()
  field.focus()
  field.select()
}

function press(e: KeyboardEvent, on: Handlers) {
  if (e.defaultPrevented || e.isComposing || e.altKey || covered()) return
  const command = e.ctrlKey || e.metaKey
  const key = e.key?.toLowerCase() // autofill sends keydowns without a key
  if (command && !e.shiftKey && key === 'f') return find(e)
  const target = e.target instanceof Element ? e.target : undefined
  if (target?.closest(FOREIGN) || (target && target !== document.body && !target.closest('.dm'))) return
  if (command && !e.shiftKey && key === 'a' && on.selectAll) {
    e.preventDefault()
    on.selectAll()
  } else if (!command && !e.repeat && key === 'delete' && on.remove) {
    e.preventDefault()
    on.remove(target?.closest<HTMLElement>('.dm-row')?.dataset.id, e.shiftKey)
  } else if (!command && key === 'escape') on.escape()
}

/** Keys of the whole manager, wherever the focus is on it, or nowhere. */
export function useManagerKeys(handlers: Handlers) {
  const latest = useRef(handlers)
  latest.current = handlers
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => press(e, latest.current)
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])
}
