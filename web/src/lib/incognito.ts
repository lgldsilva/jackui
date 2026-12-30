// Incognito-mode flag — when ON, the backend records history and library entries
// but marks them with incognito=1. They are visible during this session but
// deleted when the user disables incognito mode or logs out.
//
// Heartbeat: while incognito is active, the frontend sends POST /api/user/incognito/heartbeat
// every HEARTBEAT_INTERVAL ms. The backend resets a per-user TTL; if the TTL
// expires (tab closed / crash), the backend auto-cleans after 1 hour. On a
// server restart the in-memory TTL map is gone, so any leftover incognito rows
// are purged at startup (see StartIncognitoReaper boot sweep).

import { useEffect, useSyncExternalStore } from 'react'
import { load, save, storageKey } from './storage'
import api, { sessionLifecycle } from '../api/client'

const KEY = 'incognito'
const HEARTBEAT_INTERVAL = 5 * 60 * 1000 // 5 min — well within the 1h server TTL

// What this tab shows and what it sends are this one value, never localStorage read
// again: another tab changes that first and tells this one a moment later, and a tab
// that still shows the mask must not send as normal meanwhile.
let current = load<boolean>(KEY, false)
const listeners = new Set<() => void>()

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

function show(next: boolean): void {
  if (next === current) return
  current = next
  listeners.forEach(l => l())
}

const readAgain = () => show(load<boolean>(KEY, false))
// Another tab changed it; a null key means it cleared everything.
globalThis.addEventListener?.('storage', e => {
  if (e.key === null || e.key === storageKey(KEY)) readAgain()
})
// A page brought back by "Back" heard nothing while it was away.
globalThis.addEventListener?.('pageshow', e => { if (e.persisted) readAgain() })

function change(next: boolean): void {
  save(KEY, next)
  show(next)
}

export function isIncognito(): boolean {
  return current
}

/** Clears the client-side incognito flag (does not call the backend). Used on
 *  logout so the next user/session does not inherit "incognito still on". */
export function resetIncognitoFlag(): void {
  change(false)
}

// clearIncognitoData calls the backend to delete all incognito entries for the user.
// Fire-and-forget — UI should not block on this. Marked as session-lifecycle:
// a 401 here (already-dead session) must not trigger refresh→logout (recursion).
export async function clearIncognitoData(): Promise<void> {
  await api.delete('/user/incognito', sessionLifecycle())
}

export function useIncognito(): [boolean, (next: boolean) => void] {
  const on = useSyncExternalStore(subscribe, isIncognito)

  // Heartbeat while incognito is active
  useEffect(() => {
    if (!on) return
    // Immediate ping on activation
    api.post('/user/incognito/heartbeat', undefined, sessionLifecycle()).catch(() => {})
    const id = globalThis.setInterval(() => {
      api.post('/user/incognito/heartbeat', undefined, sessionLifecycle()).catch(() => {})
    }, HEARTBEAT_INTERVAL)
    return () => globalThis.clearInterval(id)
  }, [on])

  const set = (next: boolean) => {
    change(next)
    // When turning OFF: trigger cleanup of incognito data
    if (!next) {
      clearIncognitoData().catch(() => {})
    }
  }
  return [on, set]
}
