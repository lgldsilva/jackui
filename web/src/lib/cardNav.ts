import type { MouseEvent } from 'react'

// swallowClick stops a click on an action control (button) inside a card that is
// itself a <a href> link: preventDefault cancels the card's link navigation
// (otherwise clicking e.g. the "Cliente" button would ALSO open the player
// deep-link), and stopPropagation stops the card's own onClick handler.
export function swallowClick(e: MouseEvent): void {
  e.preventDefault()
  e.stopPropagation()
}

// Helpers for "open a card in a new tab". The app mirrors playback into the URL
// (`/?play=HASH&f=IDX&t=SEC`, read by PlayerProvider on load) and routes are
// plain paths, so a fresh tab opened at the right URL reproduces the click.
//
// Cards are mostly <button>/<div> (not <a>), which do NOT open new tabs natively
// on middle-click. newTabProps adds that: middle-click and ctrl/cmd-click open
// the target in a new tab; a plain left-click runs the in-app action (SPA nav or
// open the player) exactly as before.

// openInNewTab opens a same-origin SPA URL in a background tab.
export function openInNewTab(href: string): void {
  globalThis.open(href, '_blank', 'noopener')
}

// PlayHint carries what a fresh tab can't recover from the bare hash when the
// item isn't in the library: the full magnet (with its `tr=` trackers), the
// display name and the media kind. Emitted as `m`/`n`/`k`; PlayerProvider strips
// them from the URL once playback starts.
export type PlayHint = {
  readonly magnet?: string
  readonly name?: string
  readonly kind?: 'audio' | 'video'
}

// playHref builds the player deep-link. Works for torrents (40-hex info hash)
// and local files (`local-<base64>` pseudo-hash) — both are valid `play` values.
export function playHref(hash: string, fileIdx?: number, seekSec?: number, hint?: PlayHint): string {
  const p = new URLSearchParams({ play: hash })
  if (fileIdx !== undefined && fileIdx >= 0) p.set('f', String(fileIdx))
  if (seekSec && seekSec > 0) p.set('t', String(Math.floor(seekSec)))
  // A bare `magnet:?xt=urn:btih:<hash>` adds nothing the hash doesn't already say.
  if (hint?.magnet && hint.magnet.includes('&')) p.set('m', hint.magnet)
  if (hint?.name && hint.name !== hash) p.set('n', hint.name)
  if (hint?.kind) p.set('k', hint.kind)
  return `/?${p.toString()}`
}

// PLAY_HINT_PARAMS are the transient deep-link params (see PlayHint) that must
// not survive in the address bar or in the persisted last route.
export const PLAY_HINT_PARAMS = ['m', 'n', 'k'] as const

// searchHref builds the "seed the search" deep-link used by trending/history
// cards (`/search?q=QUERY`).
export function searchHref(query: string): string {
  return `/search?q=${encodeURIComponent(query)}`
}

// anchorNavProps is for a REAL <a href> card. A plain left-click runs the in-app
// action (SPA play, no page navigation); a modified click (ctrl/cmd/shift/alt) or
// a middle-click falls through to the browser's NATIVE new-tab — and because it's
// a true anchor, right-click → "Open in new tab" and drag-to-tab-bar work too.
export function anchorNavProps(onActivate: () => void) {
  return {
    onClick: (e: MouseEvent) => {
      if (e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return
      e.preventDefault()
      onActivate()
    },
  }
}

// newTabProps returns { onClick, onAuxClick } to spread on a clickable card.
// `href` is where a new tab should open; `onActivate` is the existing in-app
// action for a plain click. Modified/middle clicks never run onActivate.
export function newTabProps(href: string, onActivate: () => void) {
  return {
    onClick: (e: MouseEvent) => {
      if (e.ctrlKey || e.metaKey || e.shiftKey) {
        e.preventDefault()
        openInNewTab(href)
        return
      }
      // Non-primary buttons (e.g. a stray middle-click that fires `click` too)
      // are handled by onAuxClick — never run the in-app action for them.
      if (e.button !== 0) return
      onActivate()
    },
    onAuxClick: (e: MouseEvent) => {
      if (e.button === 1) {
        e.preventDefault()
        openInNewTab(href)
      }
    },
  }
}

// playHintOf builds the PlayHint of a search-result-shaped item.
export function playHintOf(r: { readonly magnetUri?: string; readonly title?: string; readonly mediaKind?: string }): PlayHint {
  const kind = r.mediaKind === 'audio' || r.mediaKind === 'video' ? r.mediaKind : undefined
  return { magnet: r.magnetUri || undefined, name: r.title || undefined, kind }
}
