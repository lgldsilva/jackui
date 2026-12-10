// DOM side of TV mode: which layer an arrow/Back press belongs to, moving focus
// spatially inside the top layer, and closing that layer on Back. React-free;
// TvNavigation.tsx wires it to keydown and the gamepad loop.

import { FOCUSABLE_SELECTOR, isHidden } from '../useDialogFocus'
import { PLAYER_SHELL_ATTR } from '../keyboardLayering'
import { directionFromKey, rankInDirection, type Box, type Candidate, type Direction } from './spatialNav'

export type TvKeyAction =
  | { readonly kind: 'move'; readonly dir: Direction }
  | { readonly kind: 'back' }
  | { readonly kind: 'open' }
  | { readonly kind: 'cycle'; readonly delta: 1 | -1 }

/** Opt-out marker: arrows inside this subtree keep their native/own meaning. */
export const TV_NATIVE_ARROWS_ATTR = 'data-tv-arrows'

// Layers that trap the arrows (focus never leaves them)…
const MODAL_LAYER = '[role="dialog"][aria-modal="true"], [role="alertdialog"][aria-modal="true"], dialog[open]'
// …and every layer Back must close before it may leave the page.
const OVERLAY = '[role="dialog"], [role="alertdialog"], dialog[open], [role="menu"]'
// Role-less popovers are found through their trigger's ARIA state.
const OPEN_POPUP_TRIGGER = '[aria-expanded="true"][aria-haspopup]:not([aria-haspopup="false"])'
// Hardware Back on TV remotes: key values plus Tizen (10009) / webOS (461) keyCodes.
const BACK_KEYS = new Set(['GoBack', 'BrowserBack', 'Back'])
const BACK_KEY_CODES = new Set([10009, 461])
const TEXT_INPUT_TYPES = new Set(['', 'text', 'search', 'email', 'url', 'tel', 'password', 'number'])
const EDITABLE = '[contenteditable]:not([contenteditable="false"])'
const SLIDER = '[role="slider"], input[type="range"]'
// Native controls whose click() is exactly what OK/Enter does.
const NATIVE_ACTIVATABLE = 'button, a[href], summary, input'
const ARIA_WIDGET = ['button', 'link', 'menuitem', 'menuitemcheckbox', 'menuitemradio', 'option', 'tab', 'checkbox', 'switch', 'radio', 'treeitem', 'gridcell', 'row']
  .map(r => `[role="${r}"]`).join(', ')
// Viewports around the screen worth scoring; farther controls can't be "next".
const SEARCH_BAND = 2

function topVisible(doc: Document, selector: string): HTMLElement | null {
  const layers = Array.from(doc.querySelectorAll<HTMLElement>(selector))
  for (let i = layers.length - 1; i >= 0; i--) {
    if (!isHidden(layers[i], doc.body)) return layers[i]
  }
  return null
}

/** Topmost modal layer (later in DOM = stacked above), or the whole document. */
export function activeScope(doc: Document = document): HTMLElement {
  return topVisible(doc, MODAL_LAYER) ?? doc.body
}

function isTextInput(el: Element): el is HTMLInputElement {
  return el instanceof HTMLInputElement && TEXT_INPUT_TYPES.has(el.type)
}

function isTypingTarget(el: Element): boolean {
  return isTextInput(el) || el instanceof HTMLTextAreaElement || el.matches(EDITABLE)
}

function isHorizontal(dir: Direction): boolean {
  return dir === 'left' || dir === 'right'
}

// A field keeps the arrows it needs for its caret/value; the others leave it,
// which is the only way out of a field with a remote (no Tab key).
function fieldOwnsArrow(el: Element, dir: Direction): boolean {
  if (isTextInput(el)) return isHorizontal(dir)
  if (el instanceof HTMLTextAreaElement) {
    if (isHorizontal(dir)) return true
    const caret = el.selectionStart ?? 0
    return dir === 'up' ? el.value.lastIndexOf('\n', caret - 1) >= 0 : el.value.indexOf('\n', caret) >= 0
  }
  const slider = el.closest(SLIDER)
  if (slider) return slider.getAttribute('aria-orientation') === 'vertical' ? !isHorizontal(dir) : isHorizontal(dir)
  return el.closest(`${EDITABLE}, [${TV_NATIVE_ARROWS_ATTR}="native"]`) !== null
}

function isMedia(el: Element): boolean {
  return el instanceof HTMLMediaElement
}

// The expanded player owns the arrows (seek / volume) while focus sits on the
// shell or the video; once on one of its controls, arrows walk the controls.
function playerOwnsArrow(scope: HTMLElement, target: Element | null): boolean {
  if (!scope.hasAttribute(PLAYER_SHELL_ATTR)) return false
  return target === null || target === scope || isMedia(target) || !scope.contains(target)
}

function isBackKey(e: KeyboardEvent, target: Element | null): boolean {
  if (BACK_KEYS.has(e.key) || BACK_KEY_CODES.has(e.keyCode)) return true
  return e.key === 'Backspace' && (target === null || !isTypingTarget(target))
}

// A closed <select>: OK opens it, Left/Right step its value (works without
// showPicker on older TV engines), Up/Down leave it.
function selectAction(key: string, dir: Direction | null): TvKeyAction | null {
  if (key === 'Enter') return { kind: 'open' }
  if (dir === 'left' || dir === 'right') return { kind: 'cycle', delta: dir === 'right' ? 1 : -1 }
  return null
}

/** What TV mode should do with this key press, or null to leave it alone. */
export function interpretTvKey(e: KeyboardEvent, doc: Document = document): TvKeyAction | null {
  if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey || e.isComposing) return null
  const target = e.target instanceof Element ? e.target : null
  if (isBackKey(e, target)) return e.repeat ? null : { kind: 'back' }
  const dir = directionFromKey(e.key)
  const onSelect = target instanceof HTMLSelectElement ? selectAction(e.key, dir) : null
  if (onSelect !== null) return onSelect
  if (dir === null) return null
  if (target !== null && fieldOwnsArrow(target, dir)) return null
  if (playerOwnsArrow(activeScope(doc), target)) return null
  return { kind: 'move', dir }
}

function toBox(el: Element): Box {
  const r = el.getBoundingClientRect()
  return { left: r.left, top: r.top, width: r.width, height: r.height }
}

function inBand(box: Box, view: { readonly w: number; readonly h: number }): boolean {
  return box.top > -SEARCH_BAND * view.h && box.top < (SEARCH_BAND + 1) * view.h
    && box.left > -SEARCH_BAND * view.w && box.left < (SEARCH_BAND + 1) * view.w
}

// Cheap filters only (attribute + one rect read; display:none gives a 0×0 box).
// The costlier visibility check runs lazily on the ranked winners.
function navigable(scope: HTMLElement, doc: Document): Candidate<HTMLElement>[] {
  const win = doc.defaultView
  const view = { w: win?.innerWidth || 1920, h: win?.innerHeight || 1080 }
  const out: Candidate<HTMLElement>[] = []
  for (const el of scope.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)) {
    if (el.getAttribute('tabindex') === '-1') continue
    const box = toBox(el)
    if (box.width > 0 && box.height > 0 && inBand(box, view)) out.push({ item: el, box })
  }
  return out
}

function focusEl(el: HTMLElement): void {
  // focusVisible: show the ring even when focus came from a gamepad, not a key.
  el.focus({ preventScroll: true, focusVisible: true } as FocusOptions)
  el.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
}

// Entry point when nothing in the layer has focus: what the user sees first,
// then the rest of the band.
function readingOrder(cands: Candidate<HTMLElement>[], doc: Document): HTMLElement[] {
  const h = doc.defaultView?.innerHeight || 1080
  const onScreen = (b: Box) => b.top + b.height > 0 && b.top < h
  return [...cands]
    .sort((a, b) => Number(onScreen(b.box)) - Number(onScreen(a.box)) || a.box.top - b.box.top || a.box.left - b.box.left)
    .map(c => c.item)
}

/** Moves focus one step in `dir` inside the top layer; false when nothing lies that way. */
export function moveFocus(dir: Direction, doc: Document = document): boolean {
  const scope = activeScope(doc)
  const cands = navigable(scope, doc)
  const active = doc.activeElement
  const inScope = active instanceof HTMLElement && active !== scope && active !== doc.body && scope.contains(active)
  const ranked = inScope
    ? rankInDirection(toBox(active), cands.filter(c => c.item !== active), dir)
    : readingOrder(cands, doc)
  const next = ranked.find(el => !isHidden(el, scope))
  if (next === undefined) return false
  focusEl(next)
  return true
}

function escapeTo(target: HTMLElement): void {
  target.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', bubbles: true, cancelable: true }))
}

/** Back: close the top layer through its own Escape handling, else go back in history. */
export function goBack(doc: Document = document): void {
  const overlay = topVisible(doc, OVERLAY)
  const popup = topVisible(doc, OPEN_POPUP_TRIGGER)
  // A popover open inside the top layer (or on the page) closes first.
  if (popup !== null && (overlay === null || overlay.contains(popup))) {
    escapeTo(popup)
    return
  }
  if (overlay === null) {
    doc.defaultView?.history.back()
    return
  }
  const active = doc.activeElement
  const inOverlay = active instanceof HTMLElement && active !== overlay && overlay.contains(active)
  // From a player control, Back first returns to the video (arrows seek again).
  if (overlay.hasAttribute(PLAYER_SHELL_ATTR) && inOverlay && !isMedia(active)) {
    focusEl(overlay)
    return
  }
  escapeTo(inOverlay ? active : overlay)
}

// true only when the native picker really opened (absent on older TV engines;
// throws without user activation, e.g. from a gamepad).
function openSelect(el: HTMLSelectElement): boolean {
  if (typeof el.showPicker !== 'function') return false
  try {
    el.showPicker()
    return true
  } catch {
    return false
  }
}

/** Steps a select to the previous/next enabled option, notifying React like a user change. */
export function cycleSelect(el: HTMLSelectElement, delta: 1 | -1): void {
  const options = Array.from(el.options)
  const n = options.length
  for (let step = 1; step < n; step++) {
    const opt = options[(((el.selectedIndex + delta * step) % n) + n) % n]
    if (opt.disabled) continue
    // The prototype setter bypasses React's value tracker so onChange fires.
    Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set?.call(el, opt.value)
    el.dispatchEvent(new Event('change', { bubbles: true }))
    return
  }
}

/** Gamepad A / remote OK on what has focus — mirrors what Enter does there. */
export function activateFocused(doc: Document = document): void {
  const active = doc.activeElement
  if (!(active instanceof HTMLElement) || active === doc.body) return
  if (active instanceof HTMLSelectElement) {
    if (!openSelect(active)) cycleSelect(active, 1)
    return
  }
  if (isTypingTarget(active)) return
  if (active.matches(NATIVE_ACTIVATABLE)) {
    active.click()
    return
  }
  // ARIA widgets (role=button cards…) act on their own Enter handler, exactly as
  // with a keyboard; a plain container (the player shell) gets Space = play/pause.
  const key = active.matches(ARIA_WIDGET) ? 'Enter' : ' '
  active.dispatchEvent(new KeyboardEvent('keydown', { key, code: key === ' ' ? 'Space' : key, bubbles: true, cancelable: true }))
}

/** Opens a focused <select> (remote OK); false when focus is elsewhere. */
export function openFocusedSelect(doc: Document = document): boolean {
  const active = doc.activeElement
  return active instanceof HTMLSelectElement && openSelect(active)
}

/** Gamepad D-pad/stick: replayed as an arrow key so every layer (player included) sees it. */
export function dispatchArrow(dir: Direction, doc: Document = document): void {
  const key = { up: 'ArrowUp', down: 'ArrowDown', left: 'ArrowLeft', right: 'ArrowRight' }[dir]
  const target = doc.activeElement instanceof HTMLElement ? doc.activeElement : doc.body
  target.dispatchEvent(new KeyboardEvent('keydown', { key, code: key, bubbles: true, cancelable: true }))
}
