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
const MAX_FAST_DOWNLOADING = 7
const MAX_MEDIA_RECOVERIES = 3
const MEDIA_WINDOW_MS = 30_000

const retryDelay = (n: number) => Math.min(2000 * 2 ** n, 8000)

// Retries of the first playlist are ours (loadSource). Those of a rendition's
// playlist stay with hls.js, which keeps the same rung; its count is only a
// ceiling, the limits above decide.
export const hlsPlaylistPolicies: Partial<HlsConfig> = {
  manifestLoadPolicy: { default: {
    maxTimeToFirstByteMs: PLAYLIST_WAIT_MS, maxLoadTimeMs: PLAYLIST_WAIT_MS, timeoutRetry: null, errorRetry: null,
  } },
  playlistLoadPolicy: { default: {
    maxTimeToFirstByteMs: PLAYLIST_WAIT_MS, maxLoadTimeMs: PLAYLIST_WAIT_MS,
    timeoutRetry: { maxNumRetry: MAX_FAST_DOWNLOADING, retryDelayMs: 0, maxRetryDelayMs: 0 },
    errorRetry: { maxNumRetry: MAX_FAST_DOWNLOADING, retryDelayMs: 2000, maxRetryDelayMs: 8000 },
  } },
}

// What went wrong since the last time video arrived.
type Trouble = { since: number; progressAt: number; lastAt: number; progress: number; fast: number; retries: number }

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
  const begin = (at: number): Trouble => ({ since: at, progressAt: at, lastAt: at, progress: fileProgress(), fast: 0, retries: 0 })
  let trouble: Trouble | null = begin(Date.now())
  let levelLoaded = false
  let started = false
  let mediaErrors: number[] = []
  let timer: ReturnType<typeof setTimeout> | undefined

  // Records one failed attempt; true when it was the last one allowed.
  const exhausted = (data: ErrorData): boolean => {
    const now = Date.now()
    trouble ??= begin(now)
    const progress = Math.max(fileProgress(), readPlaylistAnswer(data.networkDetails).fileProgress ?? 0)
    const downloading = progress > trouble.progress
    if (downloading) {
      trouble.progress = progress
      trouble.progressAt = now
    }
    if (now - trouble.lastAt < FAST_MS) trouble.fast++
    trouble.lastAt = now
    // Once it has played there is a buffer to spend: only time counts.
    const refused = !started && trouble.fast >= (downloading ? MAX_FAST_DOWNLOADING : MAX_FAST)
    return refused || now - trouble.progressAt >= STALLED_MS || now - trouble.since >= DOWNLOADING_MS
  }

  const retryNetwork = () => {
    const n = trouble!.retries++
    clearTimeout(timer)
    timer = setTimeout(() => {
      if (trouble) trouble.lastAt = Date.now()
      // startLoad() resumes from a known playlist; it never asks again for one
      // that did not arrive.
      if (levelLoaded) hls.startLoad()
      else hls.loadSource(streamURL)
    }, started && n === 0 ? 0 : retryDelay(n))
  }

  const recoverMedia = (data: ErrorData) => {
    const now = Date.now()
    mediaErrors = [...mediaErrors.filter(at => now - at < MEDIA_WINDOW_MS), now]
    if (levelLoaded && mediaErrors.length <= MAX_MEDIA_RECOVERIES) hls.recoverMediaError()
    else onGiveUp({ reason: 'playback', detail: data.details })
  }

  return {
    onLevelLoaded() { levelLoaded = true },
    onVideoBuffered() { started = true; trouble = null; clearTimeout(timer) },
    onError(data: ErrorData, types: { NETWORK_ERROR: string; MEDIA_ERROR: string }) {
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
    stop() { clearTimeout(timer) },
  }
}
