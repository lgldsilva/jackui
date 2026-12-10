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
const NON_MODAL_POPUP = '[role="dialog"]:not([aria-modal="true"])'
/** Marks a strip of sections (the primary nav) that LB/RB step through. */
export const TV_SECTIONS_ATTR = 'data-tv-sections'
/** Marks one section entry inside a `data-tv-sections` strip. */
export const TV_SECTION_ATTR = 'data-tv-section'
const CURRENT_SECTION = '[aria-current="page"], [aria-current="true"], [aria-selected="true"]'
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

function isVisibleIn(el: Element | null, scope: HTMLElement): el is HTMLElement {
  return el instanceof HTMLElement && scope.contains(el) && !isHidden(el, scope)
}

// The popup a focused, expanded trigger opened: by aria-controls, else the
// popover rendered next to it (PlayerSettingsMenu: trigger + panel in one wrapper).
function popupOf(trigger: HTMLElement, scope: HTMLElement): HTMLElement | null {
  if (!trigger.matches(OPEN_POPUP_TRIGGER)) return null
  const id = trigger.getAttribute('aria-controls')
  const byId = id ? trigger.ownerDocument.getElementById(id) : null
  if (isVisibleIn(byId, scope)) return byId
  const sibling = trigger.parentElement?.querySelector(NON_MODAL_POPUP) ?? null
  return isVisibleIn(sibling, scope) && !sibling.contains(trigger) ? sibling : null
}

/**
 * Where arrows walk: the top modal layer, narrowed to a non-modal popover
 * (the player's ⚙ settings: role=dialog without aria-modal) while focus is in
 * it or on the trigger that opened it — so the arrows enter the popover and
 * cannot wander back over the controls behind it until Back closes it.
 */
export function navigationScope(doc: Document = document): HTMLElement {
  const scope = activeScope(doc)
  const active = doc.activeElement
  if (!(active instanceof HTMLElement) || active === scope || !scope.contains(active)) return scope
  const inside = active.closest<HTMLElement>(NON_MODAL_POPUP)
  if (inside !== null && inside !== scope && scope.contains(inside)) return inside
  return popupOf(active, scope) ?? scope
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

function isPlayerShell(scope: HTMLElement): boolean {
  return scope.hasAttribute(PLAYER_SHELL_ATTR)
}

// Focus on the shell or the video (or nowhere) = "watching": the player keeps
// Left/Right (seek ±10 s); Up/Down enter its controls — a remote has no Tab key
// and volume lives on its own hardware keys. When no control lies that way
// moveFocus fails and the key still reaches the player (volume).
function playerOwnsArrow(scope: HTMLElement, target: Element | null, dir: Direction): boolean {
  if (!isPlayerShell(scope) || !isHorizontal(dir)) return false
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
  if (playerOwnsArrow(activeScope(doc), target, dir)) return null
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

// Where a step starts from: the focused control, or — focus on the player shell
// itself — its video, so Up lands on the header and Down on the toolbar.
function stepOrigin(scope: HTMLElement, doc: Document): HTMLElement | null {
  const active = doc.activeElement
  if (!(active instanceof HTMLElement) || active === doc.body || !scope.contains(active)) return null
  if (active !== scope) return active
  return isPlayerShell(scope) ? scope.querySelector<HTMLElement>('video, audio') : null
}

/** Moves focus one step in `dir` inside the top layer; false when nothing lies that way. */
export function moveFocus(dir: Direction, doc: Document = document): boolean {
  const scope = navigationScope(doc)
  const cands = navigable(scope, doc)
  const origin = stepOrigin(scope, doc)
  const active = doc.activeElement
  const ranked = origin === null
    ? readingOrder(cands, doc)
    : rankInDirection(toBox(origin), cands.filter(c => c.item !== origin && c.item !== active), dir)
  const next = ranked.find(el => !isHidden(el, scope))
  if (next === undefined) return false
  focusEl(next)
  return true
}

// The synthetic Escape is aimed at one overlay. Overlay closers act on the key
// itself, wherever they listen (React, document or window); page-level
// handlers (Local's "Escape clears the selection") honour defaultPrevented —
// the repo's "another layer already handled it" signal. So the event is
// cancelled before anyone sees it (window capture runs first): the overlay
// closes, the page behind it doesn't also react.
function escapeTo(target: HTMLElement): void {
  const ev = new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', bubbles: true, cancelable: true })
  const win = target.ownerDocument.defaultView
  const claim = (e: Event) => { if (e === ev) e.preventDefault() }
  win?.addEventListener('keydown', claim, true)
  try {
    target.dispatchEvent(ev)
  } finally {
    win?.removeEventListener('keydown', claim, true)
  }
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

function sectionEntries(strip: HTMLElement): HTMLElement[] {
  return Array.from(strip.querySelectorAll<HTMLElement>(`[${TV_SECTION_ATTR}]`))
}

// The strip LB/RB act on: the one holding focus, else the first visible one in
// the top layer (inside a modal: only a strip of that modal, never the page's).
function sectionStrip(doc: Document): HTMLElement | null {
  const scope = activeScope(doc)
  const active = doc.activeElement
  const holding = active instanceof HTMLElement ? active.closest<HTMLElement>(`[${TV_SECTIONS_ATTR}]`) : null
  if (holding !== null && scope.contains(holding)) return holding
  const strips = Array.from(scope.querySelectorAll<HTMLElement>(`[${TV_SECTIONS_ATTR}]`))
  return strips.find(s => !isHidden(s, scope)) ?? strips[0] ?? null
}

/** Gamepad LB/RB: activate the previous/next section (wrapping); false when there is no strip. */
export function switchSection(delta: 1 | -1, doc: Document = document): boolean {
  const strip = sectionStrip(doc)
  const entries = strip === null ? [] : sectionEntries(strip)
  if (entries.length === 0) return false
  const current = entries.findIndex(el => el.matches(CURRENT_SECTION))
  const from = current < 0 ? (delta === 1 ? -1 : 0) : current
  const next = entries[(from + delta + entries.length) % entries.length]
  next.click()
  focusEl(next)
  return true
}

/**
 * Gamepad Start. In the expanded player: play/pause (the shell's Space). On a
 * page: jump to the current section of the primary navigation — the app's
 * "menu". Under any other modal layer it does nothing.
 */
export function openMenu(doc: Document = document): boolean {
  const scope = activeScope(doc)
  if (isPlayerShell(scope)) {
    scope.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', code: 'Space', bubbles: true, cancelable: true }))
    return true
  }
  if (scope !== doc.body) return false
  const strip = sectionStrip(doc)
  const entries = strip === null ? [] : sectionEntries(strip)
  const target = entries.find(el => el.matches(CURRENT_SECTION)) ?? entries[0]
  if (target === undefined) return false
  focusEl(target)
  return true
}
