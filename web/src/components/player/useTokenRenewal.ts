import { useEffect, useRef } from 'react'
import { fetchMediaToken } from '../../api/client'
import { jwtExpiry } from '../../api/jwtExp'
import type { PlaybackFailure } from './playbackFailure'

// A token refused again this soon was not refused for being old.
const RENEWAL_GAP_MS = 60_000

export function useTokenRenewal(mediaToken: string, setMediaToken: (token: string) => void, mediaKey = '', url = '') {
  const renewedAt = useRef(-Infinity)
  const renewing = useRef<Promise<boolean> | null>(null)
  useEffect(() => { renewedAt.current = -Infinity }, [mediaKey])
  useEffect(() => () => { renewing.current = null }, [mediaKey, url, mediaToken])

  return async (failure: PlaybackFailure): Promise<boolean> => {
    if (failure.status !== 401 && !failure.tokenExpired) return false
    if (renewing.current) return renewing.current
    if (Date.now() - renewedAt.current < RENEWAL_GAP_MS) return false
    const attempt = fetchMediaToken({ fresh: true }).then(token => {
      if (renewing.current !== attempt || !token || token === mediaToken) return false
      renewedAt.current = Date.now()
      setMediaToken(token)
      return true
    }).catch(() => false).finally(() => {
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
  onFailure?: (failure: PlaybackFailure) => void
}

// Native media events hide the HTTP status. Only a known expiry warrants a reload.
export function useNativeTokenRecovery({ videoRef, token, fileKey, onFailure }: NativePlayback) {
  const playing = useRef(false)
  const pending = useRef(false)
  useEffect(() => {
    playing.current = false
    pending.current = false
  }, [fileKey])
  useEffect(() => {
    if (!pending.current || !token || !playing.current) return
    pending.current = false
    videoRef.current?.play().catch(() => {})
  }, [token, videoRef])

  const recover = () => {
    if (!token || !onFailure || videoRef.current?.error?.code === 1) return false
    const exp = jwtExpiry(token)
    if (exp === null || Date.now() < exp) return false
    pending.current = true
    onFailure({ reason: 'playback', tokenExpired: true })
    return true
  }
  return {
    recover,
    onPlay() { playing.current = true; pending.current = false },
    onPause() { if (!videoRef.current?.error) playing.current = false },
    onWait() { if (playing.current) recover() },
    paused: pending.current && !playing.current,
  }
}
