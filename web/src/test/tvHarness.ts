// Test-only harness for the per-screen TV-mode suites. jsdom has no layout, so
// spatial navigation would see every control as a 0×0 box and skip it. This
// stacks every focusable control in document order in one 200 px wide column,
// 60 px apart: ArrowDown walks to the next control in DOM order, ArrowUp to the
// previous one — enough to prove a screen is reachable and walkable by remote.

import { fireEvent } from '@testing-library/react'
import { FOCUSABLE_SELECTOR } from '../lib/useDialogFocus'
import { bootstrapTvMode } from '../lib/tv/tvMode'

export const ROW_HEIGHT = 60

/** Installs the column layout; returns the restore function. */
export function installColumnLayout(): () => void {
  const real = Element.prototype.getBoundingClientRect
  Element.prototype.getBoundingClientRect = function (this: Element) {
    const all = Array.from(this.ownerDocument.querySelectorAll(FOCUSABLE_SELECTOR))
    const i = all.indexOf(this)
    const top = i < 0 ? 0 : i * ROW_HEIGHT
    const size = i < 0 ? 0 : 1
    const box = { left: 0, top, width: 200 * size, height: 40 * size }
    return { ...box, right: box.left + box.width, bottom: top + box.height, x: 0, y: top, toJSON: () => box } as DOMRect
  }
  return () => { Element.prototype.getBoundingClientRect = real }
}

/** Turns TV mode on (as `?tv=1` would) with a clean preference store. */
export function enableTvMode(): void {
  localStorage.clear()
  bootstrapTvMode('?tv=1')
}

/** Turns TV mode back off and clears the persisted choice. */
export function resetTvMode(): void {
  localStorage.clear()
  bootstrapTvMode('')
}

/** Presses `key` on whatever has focus (or <body>); returns false when cancelled. */
export function pressKey(key: string, target: Element = document.activeElement ?? document.body): boolean {
  return fireEvent.keyDown(target, { key })
}
