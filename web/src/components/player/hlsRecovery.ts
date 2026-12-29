import type Hls from 'hls.js'
import type { ErrorData, HlsConfig } from 'hls.js'
import { hlsFatalAction } from './playerHooks'
import { readPlaylistAnswer, type PlaybackFailure } from './playbackFailure'

// The server holds a playlist request for up to 2 min (plus the probe) while
// the first segment is made, then says why it was not. Hang up earlier and the
// reason is lost.
const PLAYLIST_WAIT_MS = 160_000
// How long nothing may arrive, neither video nor bytes of the file, before
// giving up. Below the server's own 2 min, so its verdict is the last word.
const STALLED_MS = 100_000
// A torrent still downloading gets much longer, but not forever.
const DOWNLOADING_MS = 10 * 60_000
// Answers faster than this are refusals, not waits: they are counted instead.
const FAST_MS = 10_000
const MAX_FAST = 3
// An encoder that quits by itself is not cured by more pieces: a few extra
// attempts while the torrent moves, not the whole DOWNLOADING_MS.
const MAX_FAST_CONVERSIONS = 7
const MAX_MEDIA_RECOVERIES = 3
const MEDIA_WINDOW_MS = 30_000

// In a background tab nobody is waiting: a few spaced attempts, enough for a
// video still being listened to, then none until the tab is shown again.
const HIDDEN_RETRY_MS = 30_000
const MAX_HIDDEN = 6

const retryDelay = (n: number) => document.hidden ? HIDDEN_RETRY_MS : Math.min(2000 * 2 ** n, 8000)

// Retries of the first playlist are ours (loadSource). Those of a rendition's
// playlist stay with hls.js, which then tries another quality; only when it runs
// out of them (fatal) does the failure count here.
export const hlsPlaylistPolicies: Partial<HlsConfig> = {
  manifestLoadPolicy: { default: {
    maxTimeToFirstByteMs: PLAYLIST_WAIT_MS, maxLoadTimeMs: PLAYLIST_WAIT_MS, timeoutRetry: null, errorRetry: null,
  } },
  playlistLoadPolicy: { default: {
    maxTimeToFirstByteMs: PLAYLIST_WAIT_MS, maxLoadTimeMs: PLAYLIST_WAIT_MS,
    timeoutRetry: { maxNumRetry: 2, retryDelayMs: 0, maxRetryDelayMs: 0 },
    errorRetry: { maxNumRetry: 2, retryDelayMs: 1000, maxRetryDelayMs: 8000 },
  } },
}

// What went wrong since the last time video arrived. since and progressAt count
// only the time the page was visible; lastAt is wall time.
type Trouble = { since: number; progressAt: number; lastAt: number; progress: number; grew: boolean; fast: number; retries: number; hidden: number }

// visibleClock stands still while the tab is hidden: the browser suspends it,
// and the page stops hearing about the torrent.
function visibleClock(onReturn: () => void) {
  let hiddenAt = document.hidden ? Date.now() : null
  let hiddenMs = 0
  const change = () => {
    if (document.hidden) { hiddenAt ??= Date.now(); return }
    if (hiddenAt === null) return
    hiddenMs += Date.now() - hiddenAt
    hiddenAt = null
    onReturn()
  }
  document.addEventListener('visibilitychange', change)
  return {
    now: () => (hiddenAt ?? Date.now()) - hiddenMs,
    stop: () => document.removeEventListener('visibilitychange', change),
  }
}

const PLAYLIST_ERRORS = new Set(['levelLoadError', 'levelLoadTimeOut', 'audioTrackLoadError', 'audioTrackLoadTimeOut'])

function classify(data: ErrorData): PlaybackFailure {
  const status = data.response?.code
  const detail = data.details
  const { reason } = readPlaylistAnswer(data.networkDetails)
  if (reason) return { reason, status, detail }
  // A segment that was not made in time comes back as 404.
  const waited = status === 504 || /timeout$/i.test(detail) || (detail === 'fragLoadError' && status === 404)
  return { reason: waited ? 'timeout' : 'server', status, detail }
}

// createHlsRecovery decides what follows an hls.js error: try again, or tell
// the user. fileProgress is how much of the file (0-1) the page knows about.
export function createHlsRecovery({ hls, streamURL, fileProgress, onGiveUp }: {
  readonly hls: Hls
  readonly streamURL: string
  readonly fileProgress: () => number
  readonly onGiveUp: (failure: PlaybackFailure) => void
}) {
  const clock = visibleClock(() => {
    if (trouble) trouble.hidden = 0
    if (pending) schedule(0)
  })
  const begin = (): Trouble => {
    const at = clock.now()
    return { since: at, progressAt: at, lastAt: Date.now(), progress: fileProgress(), grew: false, fast: 0, retries: 0, hidden: 0 }
  }
  let trouble: Trouble | null = begin()
  let levelLoaded = false
  let started = false
  let mediaErrors: number[] = []
  let pending = false
  let timer: ReturnType<typeof setTimeout> | undefined

  // Records one failed attempt; true when it was the last one allowed.
  const exhausted = (data: ErrorData): boolean => {
    trouble ??= begin()
    const now = clock.now()
    const answer = readPlaylistAnswer(data.networkDetails)
    const quit = answer.reason === 'transcode_failed'
    const progress = Math.max(fileProgress(), answer.fileProgress ?? 0)
    if (progress > trouble.progress) {
      trouble.progress = progress
      trouble.progressAt = now
      trouble.grew = true
      if (!quit) trouble.fast = 0
    }
    const fast = Date.now() - trouble.lastAt < FAST_MS
    trouble.lastAt = Date.now()
    if (document.hidden) return false
    if (now - trouble.progressAt >= STALLED_MS || now - trouble.since >= DOWNLOADING_MS) return true
    // Refusals count once hls.js ran out of qualities, and only before it has
    // played: afterwards there is a buffer to spend. A torrent delivers in
    // bursts, so bytes that arrived a moment ago still count as downloading.
    if (!data.fatal || started) return false
    if (fast) trouble.fast++
    if (!trouble.grew) return trouble.fast >= MAX_FAST
    return quit && trouble.fast >= MAX_FAST_CONVERSIONS
  }

  const schedule = (delay: number) => {
    clearTimeout(timer)
    pending = true
    timer = setTimeout(() => {
      pending = false
      if (trouble) trouble.lastAt = Date.now()
      // startLoad() resumes from a known playlist; it never asks again for one
      // that did not arrive.
      if (levelLoaded) hls.startLoad()
      else hls.loadSource(streamURL)
    }, delay)
  }

  const retryNetwork = () => {
    if (document.hidden && ++trouble!.hidden > MAX_HIDDEN) {
      pending = true
      return
    }
    const n = trouble!.retries++
    schedule(started && n === 0 ? 0 : retryDelay(n))
  }

  const recoverMedia = (data: ErrorData) => {
    const now = Date.now()
    mediaErrors = [...mediaErrors.filter(at => now - at < MEDIA_WINDOW_MS), now]
    if (levelLoaded && mediaErrors.length <= MAX_MEDIA_RECOVERIES) hls.recoverMediaError()
    else onGiveUp({ reason: 'playback', detail: data.details })
  }

  return {
    onLevelLoaded() { levelLoaded = true },
    onVideoBuffered() {
      started = true
      // A segment already on its way can land after the fatal error. Loading is
      // stopped until the pending retry, so that one must still run.
      if (!pending) trouble = null
    },
    onError(data: ErrorData, types: { NETWORK_ERROR: string; MEDIA_ERROR: string }) {
      // The page can renew the token; hls.js asking again with this one (for
      // half a minute before it is fatal) cannot help.
      if (data.response?.code === 401) {
        onGiveUp(classify(data))
        return
      }
      if (!data.fatal) {
        if (!started && PLAYLIST_ERRORS.has(data.details) && exhausted(data)) onGiveUp(classify(data))
        return
      }
      switch (hlsFatalAction(data.type, types)) {
        case 'startLoad':
          if (exhausted(data)) onGiveUp(classify(data))
          else retryNetwork()
          return
        case 'recoverMedia': recoverMedia(data); return
        default: onGiveUp({ reason: 'playback', detail: data.details })
      }
    },
    stop() { clearTimeout(timer); clock.stop() },
  }
}
