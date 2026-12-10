// Gamepad-only TV actions that have no remote key: LB/RB section switching,
// Start ("menu" / play-pause) and LT/RT volume. React-free, like tvNavigation.

import { isHidden } from '../useDialogFocus'
import { activeScope, focusEl, isPlayerShell } from './tvNavigation'

/** Marks a strip of sections (the primary nav) that LB/RB step through. */
export const TV_SECTIONS_ATTR = 'data-tv-sections'
/** Marks one section entry inside a `data-tv-sections` strip. */
export const TV_SECTION_ATTR = 'data-tv-section'
const CURRENT_SECTION = '[aria-current="page"], [aria-current="true"], [aria-selected="true"]'
export const VOLUME_STEP = 0.1

function sectionEntries(strip: HTMLElement): HTMLElement[] {
  return Array.from(strip.querySelectorAll<HTMLElement>(`[${TV_SECTION_ATTR}]`))
}

// A closed mobile drawer is only translated off-screen — not hidden for
// checkVisibility — so the strip must also sit inside the viewport.
function isOnScreen(el: HTMLElement, scope: HTMLElement): boolean {
  if (isHidden(el, scope)) return false
  const r = el.getBoundingClientRect()
  const w = el.ownerDocument.defaultView?.innerWidth || 1920
  return r.width > 0 && r.left + r.width > 0 && r.left < w
}

// The strip LB/RB act on: the one holding focus, else the first on-screen one
// in the top layer (inside a modal: only a strip of that modal, never the page's).
function sectionStrip(doc: Document): HTMLElement | null {
  const scope = activeScope(doc)
  const active = doc.activeElement
  const holding = active instanceof HTMLElement ? active.closest<HTMLElement>(`[${TV_SECTIONS_ATTR}]`) : null
  if (holding !== null && scope.contains(holding) && isOnScreen(holding, scope)) return holding
  const strips = Array.from(scope.querySelectorAll<HTMLElement>(`[${TV_SECTIONS_ATTR}]`))
  return strips.find(s => isOnScreen(s, scope)) ?? null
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

/**
 * Gamepad LT/RT: volume of the expanded player's media. In TV mode Up/Down
 * enter the player's controls, and the native controls' volume slider is out
 * of reach of spatial navigation — a pad has no hardware volume keys.
 */
export function adjustVolume(delta: 1 | -1, doc: Document = document): boolean {
  const scope = activeScope(doc)
  const media = isPlayerShell(scope) ? scope.querySelector<HTMLMediaElement>('video, audio') : null
  if (media === null) return false
  if (delta > 0) media.muted = false
  media.volume = Math.min(1, Math.max(0, Math.round((media.volume + delta * VOLUME_STEP) * 100) / 100))
  return true
}
