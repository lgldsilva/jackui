import { useCallback, useEffect, useRef, useState } from 'react'

// usePopover drives a small anchored menu: open state, a ref for the wrapper
// (anchor + panel), close on pointer-down outside it and on Escape. Escape is
// caught in the CAPTURE phase on document and stopped, so it closes only the
// popover — not the player shell behind it (whose Escape minimizes).
export function usePopover() {
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!open) return
    const onDown = (e: PointerEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.stopPropagation()
      setOpen(false)
      // Hand focus back to the trigger (first button in the wrapper) instead of
      // letting it fall to <body>.
      ref.current?.querySelector<HTMLElement>('button')?.focus()
    }
    document.addEventListener('pointerdown', onDown)
    document.addEventListener('keydown', onKey, true)
    return () => {
      document.removeEventListener('pointerdown', onDown)
      document.removeEventListener('keydown', onKey, true)
    }
  }, [open])

  const toggle = useCallback(() => setOpen(o => !o), [])
  const close = useCallback(() => setOpen(false), [])
  // closeAndFocus: for item handlers — the chosen item unmounts with the panel,
  // so hand focus back to the trigger instead of letting it fall to <body>.
  const closeAndFocus = useCallback(() => {
    setOpen(false)
    ref.current?.querySelector<HTMLElement>('button')?.focus()
  }, [])
  return { open, setOpen, toggle, close, closeAndFocus, ref }
}
