import { useRef } from 'react'
import { fetchMediaToken } from '../../api/client'
import type { PlaybackFailure } from './playbackFailure'

// A token refused again this soon was not refused for being old.
const RENEWAL_GAP_MS = 60_000

// useTokenRenewal answers a 401 on the stream with a new media token, once. It
// resolves to true when the stream URL is about to change, false when the
// failure has to be shown.
export function useTokenRenewal(mediaToken: string, setMediaToken: (token: string) => void) {
  const renewedAt = useRef(-Infinity)
  const current = useRef(mediaToken)
  current.current = mediaToken
  return async (failure: PlaybackFailure): Promise<boolean> => {
    if (failure.status !== 401 || Date.now() - renewedAt.current < RENEWAL_GAP_MS) return false
    renewedAt.current = Date.now()
    const token = await fetchMediaToken().catch(() => '')
    if (!token || token === current.current) return false
    setMediaToken(token)
    return true
  }
}
