import { createContext, useContext, useEffect, useMemo, useState } from 'react'
import { load, save } from '../../lib/storage'
import { changePreference, usePlaybackPreference, type PlaybackPreference } from './playbackPreference'

type Mode = { value: PlaybackPreference; change: (next: PlaybackPreference) => void }
export const PrivateSettings = createContext<Mode | null>(null)

// Keep private changes in memory and discard them before another public title
// can persist them, even when React reuses the same player between titles.
function useSessionValue<T>(isPrivate: boolean, read: () => T) {
  const [value, setValue] = useState(read)
  const [wasPrivate, setWasPrivate] = useState(isPrivate)
  if (wasPrivate !== isPrivate) {
    setWasPrivate(isPrivate)
    setValue(read)
  }
  return [value, setValue] as const
}

export function usePlayerSetting<T>(key: string, fallback: T, privatePlayback?: boolean) {
  const settings = useContext(PrivateSettings)
  const isPrivate = privatePlayback ?? (settings !== null)
  const state = useSessionValue(isPrivate, () => load(key, fallback))
  const [value] = state
  useEffect(() => {
    if (!isPrivate) save(key, value)
  }, [isPrivate, key, value])
  return state
}

export function useSidebar(audioMode: boolean, isPrivate: boolean) {
  const key = 'jackui.playerSidebar'
  const state = useSessionValue(isPrivate, () => {
    const stored = localStorage.getItem(key)
    return audioMode || stored === null || stored === '1'
  })
  const [open] = state
  useEffect(() => {
    if (!isPrivate) localStorage.setItem(key, open ? '1' : '0')
  }, [isPrivate, open])
  return state
}

export function useSpeed(isPrivate: boolean) {
  return useSessionValue(isPrivate, () => {
    const speed = Number.parseFloat(localStorage.getItem('jackui.playbackSpeed') || '1')
    return Number.isFinite(speed) && speed > 0 ? speed : 1
  })
}

export function usePlaybackSettings(isPrivate: boolean) {
  const saved = usePlaybackPreference()
  const [value, change] = useSessionValue(isPrivate, () => saved)
  const settings = useMemo(() => isPrivate ? { value, change } : null, [isPrivate, value, change])
  return { settings, preference: settings?.value ?? saved }
}

export function usePlayerMode(): Mode {
  const inherited = useContext(PrivateSettings)
  const saved = usePlaybackPreference()
  return inherited ?? { value: saved, change: changePreference }
}
