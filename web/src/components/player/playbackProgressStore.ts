import { useSyncExternalStore } from 'react'

export type PlaybackProgressSnapshot = {
  readonly currentTime: number
  readonly duration: number
  readonly bufferedEnd: number
  readonly bufferedRanges: Array<[number, number]>
}

const INITIAL_SNAPSHOT: PlaybackProgressSnapshot = {
  currentTime: 0,
  duration: 0,
  bufferedEnd: 0,
  bufferedRanges: [],
}

export type PlaybackProgressStore = {
  getSnapshot: () => PlaybackProgressSnapshot
  subscribe: (listener: () => void) => () => void
  setCurrentTime: (v: number | ((prev: number) => number)) => void
  setDuration: (v: number | ((prev: number) => number)) => void
  setBufferedEnd: (v: number | ((prev: number) => number)) => void
  setBufferedRanges: (v: Array<[number, number]> | ((prev: Array<[number, number]>) => Array<[number, number]>)) => void
  reset: () => void
}

function rangesEqual(a: readonly [number, number][], b: readonly [number, number][]): boolean {
  if (a === b) return true
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    if (a[i][0] !== b[i][0] || a[i][1] !== b[i][1]) return false
  }
  return true
}

/**
 * External store isolating ~4 Hz media `timeupdate` state from PlayerModal so
 * FilePickerSidebar, PlayerHeader and sibling trees don't re-render on every tick.
 */
export function createPlaybackProgressStore(): PlaybackProgressStore {
  let snap: PlaybackProgressSnapshot = INITIAL_SNAPSHOT
  const listeners = new Set<() => void>()

  const emit = () => {
    for (const l of listeners) l()
  }

  return {
    getSnapshot: () => snap,
    subscribe: (listener) => {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    setCurrentTime: (v) => {
      const next = typeof v === 'function' ? v(snap.currentTime) : v
      if (next === snap.currentTime) return
      snap = { ...snap, currentTime: next }
      emit()
    },
    setDuration: (v) => {
      const next = typeof v === 'function' ? v(snap.duration) : v
      if (next === snap.duration) return
      snap = { ...snap, duration: next }
      emit()
    },
    setBufferedEnd: (v) => {
      const next = typeof v === 'function' ? v(snap.bufferedEnd) : v
      if (next === snap.bufferedEnd) return
      snap = { ...snap, bufferedEnd: next }
      emit()
    },
    setBufferedRanges: (v) => {
      const next = typeof v === 'function' ? v(snap.bufferedRanges) : v
      if (rangesEqual(snap.bufferedRanges, next)) return
      snap = { ...snap, bufferedRanges: next }
      emit()
    },
    reset: () => {
      if (snap === INITIAL_SNAPSHOT) return
      snap = INITIAL_SNAPSHOT
      emit()
    },
  }
}

export function usePlaybackProgressSnapshot(store: PlaybackProgressStore): PlaybackProgressSnapshot {
  return useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot)
}
