import { useEffect } from 'react'
import { clientLog } from '../../lib/diag'

// Past this the wait is a dead torrent, not a slow one: stop spending battery.
export const WAKE_LOCK_MAX_MS = 5 * 60_000

// useScreenWakeLock keeps the screen on while `active`. iOS only holds the
// display itself once media is PLAYING, so a slow start used to hit auto-lock.
// The OS drops the lock whenever the page is hidden, so it is taken again on
// return. Unsupported (Safari < 16.4, Home Screen apps < 18.4, plain HTTP) or
// refused → only a log line: playback never depends on it.
export function useScreenWakeLock(active: boolean, maxMs = WAKE_LOCK_MAX_MS): void {
  useEffect(() => {
    if (!active || !navigator.wakeLock) return
    let done = false
    let requesting = false
    let returned = false // became visible while a request was in flight
    let sentinel: WakeLockSentinel | null = null

    const acquire = async () => {
      if (requesting) returned = true
      if (done || requesting || document.hidden || (sentinel && !sentinel.released)) return
      requesting = true
      returned = false
      try {
        const lock = await navigator.wakeLock.request('screen')
        sentinel = lock
        if (done) lock.release().catch(() => {})
      } catch (e) {
        clientLog('warn', 'player', 'screen wake lock refused', { err: String(e) })
      } finally {
        requesting = false
      }
      if (returned) void acquire()
    }
    const onVisibility = () => { void acquire() }
    const stop = () => {
      if (done) return
      done = true
      clearTimeout(timer)
      document.removeEventListener('visibilitychange', onVisibility)
      sentinel?.release().catch(() => {})
    }
    const timer = setTimeout(stop, maxMs)
    document.addEventListener('visibilitychange', onVisibility)
    void acquire()
    return stop
  }, [active, maxMs])
}
