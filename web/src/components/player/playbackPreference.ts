import { useSyncExternalStore } from 'react'
import { load, save } from '../../lib/storage'

export type PlaybackPreference = 'auto' | 'direct' | 'compatibility'
const key = 'player.videoPreference'

function read(): PlaybackPreference {
  const value = load<string>(key, 'auto')
  return value === 'direct' || value === 'compatibility' ? value : 'auto'
}

function subscribe(update: () => void) {
  globalThis.addEventListener(key, update)
  return () => globalThis.removeEventListener(key, update)
}

export function usePlaybackPreference() {
  return useSyncExternalStore(subscribe, read, () => 'auto' as const)
}

export function changePreference(mode: PlaybackPreference) {
  save(key, mode)
  globalThis.dispatchEvent(new Event(key))
}
