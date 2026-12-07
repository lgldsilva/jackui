import { useLayoutEffect, useState, type CSSProperties, type RefObject } from 'react'

const GAP = 8
const EDGE = 12
const MAX_H = 512

type Rect = Pick<DOMRect, 'top' | 'bottom' | 'right'>
type Viewport = { readonly width: number; readonly height: number }

// anchoredPlacement positions a popover with `position: fixed` next to its
// anchor, so a scrolling ancestor (the player's lg:overflow-y-auto column) can't
// clip it. Opens upward (over the video) unless there's clearly more room below;
// maxHeight always fits the chosen side of the viewport.
export function anchoredPlacement(anchor: Rect, vp: Viewport): CSSProperties {
  const above = anchor.top - EDGE - GAP
  const below = vp.height - anchor.bottom - EDGE - GAP
  const right = Math.max(GAP, vp.width - anchor.right)
  if (above >= Math.min(320, below)) {
    return { position: 'fixed', right, bottom: vp.height - anchor.top + GAP, maxHeight: Math.min(MAX_H, Math.max(above, 0)) }
  }
  return { position: 'fixed', right, top: anchor.bottom + GAP, maxHeight: Math.min(MAX_H, Math.max(below, 0)) }
}

function sameStyle(a: CSSProperties, b: CSSProperties): boolean {
  return a.top === b.top && a.bottom === b.bottom && a.right === b.right && a.maxHeight === b.maxHeight
}

// useAnchoredPosition keeps anchoredPlacement in sync with scroll/resize while open.
export function useAnchoredPosition(open: boolean, anchorRef: RefObject<HTMLElement>): CSSProperties | undefined {
  const [style, setStyle] = useState<CSSProperties>()
  useLayoutEffect(() => {
    if (!open) return
    const place = () => {
      const el = anchorRef.current
      if (!el) return
      const next = anchoredPlacement(el.getBoundingClientRect(), { width: globalThis.innerWidth, height: globalThis.innerHeight })
      // Scroll is captured (incl. scrolling inside the popover itself): keep the
      // same object when nothing moved so React skips the re-render.
      setStyle(prev => (prev && sameStyle(prev, next) ? prev : next))
    }
    place()
    globalThis.addEventListener('scroll', place, true)
    globalThis.addEventListener('resize', place)
    return () => {
      globalThis.removeEventListener('scroll', place, true)
      globalThis.removeEventListener('resize', place)
    }
  }, [open, anchorRef])
  return style
}
