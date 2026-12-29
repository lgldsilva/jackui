// Magnets that reached the app before a page could show them: a magnet: link
// that launched the desktop app, or one a browser opened while logged out. They
// wait here (sessionStorage: this tab only, survives the login redirect and the
// OAuth round-trip) until the Downloads page opens the add dialog.
import { useEffect, useRef, useSyncExternalStore } from 'react'
import { isSessionEpochCurrent, storedAccountEpoch } from '../auth/sessionLock'
import { notify } from '../components/Toast'
import type { ElectronAPI } from '../electron'
import i18n from './i18n'
import { MAX_INCOMING_SOURCES, parseMagnet } from './incomingTorrent'

const KEY = 'jackui.incomingMagnets'
const HELD_RETRY_MS = 500
const listeners = new Set<() => void>()
let pending: readonly string[] | undefined
// Only links received before sign-in may follow the first login redirect.
let owner: string | null = null

function readStored(): readonly string[] {
  try {
    const stored = sessionStorage.getItem(KEY)
    if (!stored) return []
    const raw = JSON.parse(stored) as { owner?: unknown; magnets?: unknown } | null
    // An old unscoped array cannot prove which session received it.
    if (!Array.isArray(raw?.magnets) || (raw.owner !== null && raw.owner !== storedAccountEpoch())) {
      sessionStorage.removeItem(KEY)
      return []
    }
    owner = raw.owner as string | null
    return raw.magnets.map(parseMagnet).filter(m => m !== null).slice(0, MAX_INCOMING_SOURCES)
  } catch { return [] }
}

function update(next: readonly string[]): void {
  pending = next
  try {
    if (next.length > 0) sessionStorage.setItem(KEY, JSON.stringify({ owner, magnets: next }))
    else sessionStorage.removeItem(KEY)
  } catch { /* storage blocked: memory still holds it until a reload */ }
  listeners.forEach(listener => listener())
}

function current(): readonly string[] {
  pending ??= readStored()
  return pending
}

// Called before the new account's routes (including Downloads) can mount.
export function setIncomingSession(epoch: string | null): void {
  const waiting = current()
  if (owner === epoch) return
  const keep = owner === null
  owner = epoch
  if (waiting.length) update(keep ? waiting : [])
}

// receiveMagnet queues an untrusted value, or says it is not a usable magnet.
export function receiveMagnet(value: unknown): void {
  const magnet = parseMagnet(value)
  if (!magnet) { notify(i18n.t('incoming.invalidMagnet'), 'error'); return }
  const waiting = current()
  owner ??= storedAccountEpoch()
  if (!waiting.includes(magnet) && waiting.length < MAX_INCOMING_SOURCES) update([...waiting, magnet])
}

export function takeIncoming(): readonly string[] {
  const taken = current()
  if (taken.length > 0) update([])
  return owner === null || isSessionEpochCurrent(owner) ? taken : []
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

export const usePendingIncoming = () => useSyncExternalStore(subscribe, current)

// listenDeepLinks runs before React mounts; the desktop shell holds links back
// until it is called.
export function listenDeepLinks(api: Pick<ElectronAPI, 'onDeepLink'> | undefined = globalThis.electronAPI): void {
  api?.onDeepLink?.(receiveMagnet)
}

const EDITABLE = 'input, textarea, select, [contenteditable]:not([contenteditable="false"])'

export const isEditable = (target: EventTarget | null) =>
  target instanceof Element && target.closest(EDITABLE) !== null

export const isDialogOpen = () =>
  document.querySelector('[role="dialog"], [role="alertdialog"], dialog[open]') !== null

// useWhenNoDialog runs `run` once `active`, waiting for any open dialog (or the
// maximized player) so an incoming link never replaces what the user is doing.
export function useWhenNoDialog(active: boolean, run: () => void): void {
  const runRef = useRef(run)
  useEffect(() => { runRef.current = run })
  useEffect(() => {
    if (!active) return
    if (!isDialogOpen()) { runRef.current(); return }
    notify(i18n.t('incoming.held'))
    const id = setInterval(() => {
      if (isDialogOpen()) return
      clearInterval(id)
      runRef.current()
    }, HELD_RETRY_MS)
    return () => clearInterval(id)
  }, [active])
}
