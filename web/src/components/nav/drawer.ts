import { useSyncExternalStore } from 'react'

// The phone drawer is opened from the page's top bar and from the tab bar, and
// drawn by the one sidebar above the routes.
let open = false
const listeners = new Set<() => void>()

export function setDrawerOpen(next: boolean): void {
  if (open === next) return
  open = next
  listeners.forEach(listener => listener())
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

export function useDrawerOpen(): boolean {
  return useSyncExternalStore(subscribe, () => open)
}
