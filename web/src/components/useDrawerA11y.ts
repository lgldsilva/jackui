import { useEffect, useRef, useState, type RefObject } from 'react'

const DESKTOP = '(min-width: 768px)'

// Tracks the md breakpoint so the layout renders each control once (one
// notifications bell) and only the mobile drawer becomes inert while closed.
export function useIsDesktop(): boolean {
  const [desktop, setDesktop] = useState(() => globalThis.matchMedia?.(DESKTOP).matches ?? false)
  useEffect(() => {
    const mq = globalThis.matchMedia?.(DESKTOP)
    if (!mq) return
    const apply = () => setDesktop(mq.matches)
    apply()
    mq.addEventListener?.('change', apply)
    return () => mq.removeEventListener?.('change', apply)
  }, [])
  return desktop
}

// Moves focus into the drawer when it opens, closes it on Escape and gives the
// focus back to whatever opened it (WAI-ARIA dialog pattern).
export function useDrawerFocus(open: boolean, close: () => void, panel: RefObject<HTMLElement>) {
  const opener = useRef<HTMLElement | null>(null)
  useEffect(() => {
    if (!open) return
    opener.current = document.activeElement as HTMLElement | null
    panel.current?.querySelector<HTMLElement>('button, a[href]')?.focus()
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') close() }
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('keydown', onKey)
      const back = opener.current
      opener.current = null
      if (back?.isConnected) back.focus()
    }
  }, [open, close, panel])
}
