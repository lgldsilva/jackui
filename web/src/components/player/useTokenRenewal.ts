import { useEffect, useLayoutEffect, useRef } from 'react'
import { fetchMediaToken } from '../../api/client'
import { jwtExpiry } from '../../api/jwtExp'
import type { PlaybackProgressStore } from './playbackProgressStore'
import type { PlaybackFailure } from './playbackFailure'

// A token refused again this soon was not refused for being old.
const RENEWAL_GAP_MS = 60_000

export function isTokenFailure(failure?: PlaybackFailure) {
  return failure?.status === 401 || failure?.tokenExpired === true
}

export function isMediaTokenExpired(token: string) {
  const exp = jwtExpiry(token)
  return exp !== null && Date.now() >= exp
}

type Playback = {
  mediaKey: string
  url: string
  videoRef: React.RefObject<HTMLVideoElement | null>
  retryPosition: React.MutableRefObject<number>
  progressStore: PlaybackProgressStore
}

// hls.js detaches immediately. Native playback can still advance or seek to zero.
function capturePosition(playback: Playback, failure: PlaybackFailure) {
  const { videoRef, retryPosition, progressStore } = playback
  const saved = retryPosition.current || progressStore.getSnapshot().currentTime
  return () => {
    // Until the pending seek is applied, a replacement element still reads zero.
    const nativeTime = failure.tokenExpired ? videoRef.current?.currentTime : undefined
    const position = retryPosition.current || (nativeTime ?? saved)
    progressStore.setCurrentTime(position)
    return position
  }
}

export function useTokenRenewal(mediaToken: string, setMediaToken: (token: string) => void, playback?: Playback) {
  const { mediaKey, url, retryPosition } = playback ?? {}
  const nextSeek = useRef<{ token: string; position: number }>()
  // A canplay from the old URL must never consume the new URL's seek.
  useLayoutEffect(() => {
    const seek = nextSeek.current
    if (seek && seek.token === mediaToken && retryPosition) retryPosition.current = seek.position
    nextSeek.current = undefined
  }, [mediaToken, mediaKey, retryPosition])

  const renewedAt = useRef(-Infinity)
  const renewing = useRef<Promise<boolean> | null>(null)
  useEffect(() => { renewedAt.current = -Infinity }, [mediaKey])
  useEffect(() => () => { renewing.current = null }, [mediaKey, url, mediaToken])

  return async (failure: PlaybackFailure): Promise<boolean> => {
    if (!isTokenFailure(failure)) return false
    if (renewing.current) return renewing.current
    if (Date.now() - renewedAt.current < RENEWAL_GAP_MS) return false
    const position = playback && capturePosition(playback, failure)
    const attempt = fetchMediaToken({ fresh: true }).catch(() => '').then(token => {
      if (renewing.current !== attempt) return false
      const seek = position?.() ?? 0
      if (!token || token === mediaToken) return false
      renewedAt.current = Date.now()
      nextSeek.current = { token, position: seek }
      setMediaToken(token)
      return true
    }).finally(() => {
      if (renewing.current === attempt) renewing.current = null
    })
    renewing.current = attempt
    return attempt
  }
}

type NativePlayback = {
  videoRef: React.RefObject<HTMLVideoElement | null>
  token: string
  fileKey: string
  progressive?: boolean
  replay: () => void
  onFailure?: (failure: PlaybackFailure) => void
}

// Native media events hide the HTTP status. Only a known expiry warrants a reload.
export function useNativeTokenRecovery({ videoRef, token, fileKey, progressive = false, onFailure, replay }: NativePlayback) {
  const playing = useRef(false)
  const pending = useRef('')
  useEffect(() => {
    playing.current = false
    pending.current = ''
  }, [fileKey])
  useEffect(() => {
    if (!pending.current || !token || pending.current === token || !playing.current) return
    pending.current = ''
    replay()
  }, [token, replay])

  const recover = (preventive = false) => {
    if (!token || !onFailure || videoRef.current?.error?.code === 1) return false
    if (!isMediaTokenExpired(token)) return false
    pending.current = token
    onFailure({ reason: 'playback', tokenExpired: true, ...(preventive ? { preventive: true } : {}) })
    return true
  }
  return {
    recover,
    onPlay() { playing.current = true; pending.current = '' },
    onPause() { if (!videoRef.current?.error) playing.current = false },
    onWait() { if (playing.current && !progressive) recover(true) },
    paused: !!pending.current && !playing.current,
  }
}
