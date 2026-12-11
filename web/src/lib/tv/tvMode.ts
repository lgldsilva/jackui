// "TV mode": remote / D-pad / gamepad navigation. Off by default on desktop
// and mobile; on by default on a TV browser. `?tv=1` / `?tv=0` and the Settings
// toggle persist an explicit choice; a connected gamepad turns it on for the
// session only. Mirrors theme.ts: a class on <html> drives the CSS and a tiny
// store feeds React via useSyncExternalStore.

import { useSyncExternalStore } from 'react'
import { load, save } from '../storage'

export type TvPreference = 'auto' | 'on' | 'off'

const KEY = 'tvMode'
export const TV_CLASS = 'tv-mode'

// Smart-TV and streaming-stick browsers: Tizen (Samsung), webOS (LG), Android
// TV / Google TV, Fire TV ("AFT…"), Chromecast, Hisense VIDAA, generic SmartTV.
const TV_UA = /\b(smart-?tv|tizen|web0s|webos|android tv|googletv|aft[a-z]{1,3}\b|crkey|vidaa|hbbtv|bravia)/i

export function isTvUserAgent(ua: string): boolean {
  return TV_UA.test(ua)
}

/** Explicit choice carried by `?tv=`, or null when the URL says nothing. */
export function preferenceFromQuery(search: string): TvPreference | null {
  const raw = new URLSearchParams(search).get('tv')
  if (raw === '1' || raw === 'on' || raw === 'true') return 'on'
  if (raw === '0' || raw === 'off' || raw === 'false') return 'off'
  return null
}

export function resolveTvMode(pref: TvPreference, tvBrowser: boolean, padSeen: boolean): boolean {
  if (pref !== 'auto') return pref === 'on'
  return tvBrowser || padSeen
}

function readPreference(): TvPreference {
  const raw = load<string>(KEY, 'auto')
  return raw === 'on' || raw === 'off' ? raw : 'auto'
}

type State = { readonly pref: TvPreference; readonly padSeen: boolean; readonly enabled: boolean }

const listeners = new Set<() => void>()
let state: State = { pref: 'auto', padSeen: false, enabled: false }

function userAgent(): string {
  return globalThis.navigator?.userAgent ?? ''
}

function commit(pref: TvPreference, padSeen: boolean): void {
  const enabled = resolveTvMode(pref, isTvUserAgent(userAgent()), padSeen)
  state = { pref, padSeen, enabled }
  if (typeof document !== 'undefined') document.documentElement.classList.toggle(TV_CLASS, enabled)
  for (const l of listeners) l()
}

/** Synchronous boot (main.tsx, before render) so the first paint has the right focus styling. */
export function bootstrapTvMode(search: string = globalThis.location?.search ?? ''): void {
  const fromQuery = preferenceFromQuery(search)
  if (fromQuery !== null) save(KEY, fromQuery)
  commit(fromQuery ?? readPreference(), false)
}

export function setTvPreference(pref: TvPreference): void {
  save(KEY, pref)
  commit(pref, state.padSeen)
}

/**
 * A gamepad connected: in 'auto' this turns TV mode on until reload. Returns
 * true only when this call is what turned it on (so the caller can confirm it
 * once); false when it was already on, is explicitly off, or a pad was seen.
 */
export function noteGamepadSeen(): boolean {
  if (state.padSeen) return false
  const wasEnabled = state.enabled
  commit(state.pref, true)
  return !wasEnabled && state.enabled
}

export function getTvState(): State {
  return state
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

export function useTvMode(): State & { readonly setPreference: (p: TvPreference) => void } {
  const snapshot = useSyncExternalStore(subscribe, getTvState, getTvState)
  return { ...snapshot, setPreference: setTvPreference }
}
