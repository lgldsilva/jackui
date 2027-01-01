import { useLayoutEffect, useRef, type RefObject } from 'react'

// A bar at the bottom of a screen says how much room it takes, so the minimized
// player stays above it instead of covering it. gap = the bar's distance from the bottom.
export function useBottomBar<T extends HTMLElement>(gap = 0) {
  const ref = useRef<T>(null)
  useLayoutEffect(() => reserveHeight(ref, '--bottom-bar-h', el => el.offsetHeight + gap), [gap])
  return ref
}

// The minimized player says its height too, so a screen can scroll its end out from
// behind it. A card in the corner of a wide screen leaves the content in sight.
export function useMiniPlayerRoom(ref: RefObject<HTMLElement>, minimized: boolean) {
  useLayoutEffect(() => {
    if (!minimized) return
    return reserveHeight(ref, '--mini-player-h', el => (el.offsetWidth * 2 > innerWidth ? el.offsetHeight : 0))
  }, [ref, minimized])
}

function reserveHeight(ref: RefObject<HTMLElement>, name: string, height: (el: HTMLElement) => number) {
  const el = ref.current
  if (!el) return
  const root = document.documentElement
  const reserve = () => root.style.setProperty(name, `${height(el)}px`)
  reserve()
  const watch = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(reserve)
  watch?.observe(el)
  addEventListener('resize', reserve)
  return () => {
    watch?.disconnect()
    removeEventListener('resize', reserve)
    root.style.setProperty(name, '0px')
  }
}
