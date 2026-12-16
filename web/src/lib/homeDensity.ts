import { useSyncExternalStore } from 'react'
import { load, save } from './storage'

export type HomeDensity = 'cinematic' | 'minimal' | 'compact'
const key = 'home.density'
const listeners = new Set<() => void>()

function readDensity(): HomeDensity {
  const saved = load<unknown>(key, null)
  return saved === 'compact' || saved === 'minimal' ? saved : 'cinematic'
}

let current = readDensity()

export function chooseDensity(value: HomeDensity) {
  current = value
  save(key, value)
  listeners.forEach(listener => listener())
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

export function useHomeDensity() {
  return useSyncExternalStore(subscribe, () => current)
}
