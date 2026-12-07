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
  return { open, setOpen, toggle, close, ref }
}
