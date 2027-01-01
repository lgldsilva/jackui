import { useLayoutEffect, useRef } from 'react'

// A bar at the bottom of a screen says how much room it takes, so the minimized
// player stays above it instead of covering it. gap = the bar's distance from the bottom.
export function useBottomBar<T extends HTMLElement>(gap = 0) {
  const ref = useRef<T>(null)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const root = document.documentElement
    const reserve = () => root.style.setProperty('--bottom-bar-h', `${el.offsetHeight + gap}px`)
    reserve()
    const watch = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(reserve)
    watch?.observe(el)
    return () => {
      watch?.disconnect()
      root.style.setProperty('--bottom-bar-h', '0px')
    }
  }, [gap])
  return ref
}
