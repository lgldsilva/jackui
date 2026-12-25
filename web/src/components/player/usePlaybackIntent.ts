import { useEffect, useRef, useState } from 'react'
import { api } from '../../api/http'
import { parseLocalHash } from '../../api/local-base'

type Status = { status: string; mode?: string; encoder?: string }
type Intent = Status & { source: string; id: string }

function nonce() {
  const bytes = globalThis.crypto.getRandomValues(new Uint8Array(16))
  return Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')
}

// A secondary server may serve this mount itself: naming it makes the session
// open on the server that will also answer the media requests. The source is the
// hash plus the player's own state after a ':', which no hash contains.
function control(source: string, playback: string, action: string) {
  const local = source.startsWith('local-')
  const mount = local ? parseLocalHash(source.split(':', 1)[0])?.mount : undefined
  return api.post<Status>(local ? '/local/playback' : '/stream/playback', null, {
    params: { action, playback, ...(mount && { sourceMount: mount }) }, timeout: 5000 })
}

// During a seek the last timeupdate is still the old position; the element
// already holds the target.
export function savePlayhead(video: HTMLVideoElement | null, setCurrentTime: (sec: number) => void) {
  if (video && video.currentTime > 0) setCurrentTime(video.currentTime)
}

// The server found out during playback that this file cannot be copied. Ask for
// the same position again, converted: once, because that request does not copy.
export function useCopyFallback(status: string | undefined, mediaKey: string, keepPosition: () => void,
  setCopyFailure: (key: string) => void, setForceH264: (on: boolean) => void) {
  useEffect(() => {
    if (status !== 'copy_failed' || !mediaKey) return
    keepPosition()
    setCopyFailure(mediaKey)
    setForceH264(true)
  }, [status, mediaKey, keepPosition, setCopyFailure, setForceH264])
}

// Registration never reserves an encoder. Only a media request can consume capacity.
export function usePlaybackIntent(source: string, authenticated: boolean, hls: boolean, failed: boolean, userPlay = false) {
  const [attempt, setAttempt] = useState(0)
  const [state, setState] = useState<Intent>()
  const explicit = useRef(false)
  const key = JSON.stringify([source, authenticated, userPlay, attempt])
  const current = state?.source === key ? state : undefined
  const id = current?.id
  const blocked = (hls && current?.status === 'unavailable') || current?.status === 'replaced' || current?.status === 'busy'

  useEffect(() => {
    if (!source) return
    const value = nonce()
    const legacy = { source: key, id: value, status: 'legacy' }
    if (!authenticated) {
      setState(legacy)
      return
    }
    let disposed = false
    const playback = 'p1-' + value
    const release = () => { void control(source, playback, 'release').catch(() => {}) }
    const action = explicit.current || userPlay ? 'start' : 'passive'
    explicit.current = false
    void control(source, playback, action).then(({ data }) => {
      if (disposed) release()
      else setState({ ...data, source: key, id: playback })
    }).catch(err => {
      if (disposed) return
      const code = err?.response?.status
      setState(code === 404 || code === 405 ? legacy : { source: key, id: playback, status: 'unavailable' })
    })
    return () => { disposed = true; release() }
  }, [source, key, authenticated, userPlay])

  useEffect(() => {
    if (!id || blocked) return
    const refused = (event: Event) => {
      const { code, playback } = (event as CustomEvent).detail
      if (playback !== id) return
      setState(prev => prev?.id === id ? { ...prev, status: code === 410 ? 'replaced' : 'busy' } : prev)
    }
    document.addEventListener('playback-blocked', refused)
    return () => document.removeEventListener('playback-blocked', refused)
  }, [id, blocked])

  useEffect(() => {
    if (!id?.startsWith('p1-') || !hls || blocked) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout>
    const check = async () => {
      try {
        const { data } = await control(source, id, 'status')
        if (!stopped) setState(prev => prev?.id === id && prev.status !== 'busy' && prev.status !== 'replaced' ? { ...prev, ...data,
          status: data.status === 'unknown' ? 'replaced' : data.status } : prev)
      } catch { /* A transient network error is not a revocation. */ }
      if (!stopped) timer = setTimeout(check, 4000)
    }
    timer = setTimeout(check, failed ? 0 : 1200)
    return () => { stopped = true; clearTimeout(timer) }
  }, [id, hls, blocked, source, failed])

  return { id, mode: current?.mode, encoder: current?.encoder, blocked, status: current?.status,
    resume() { explicit.current = true; setAttempt(n => n + 1) } }
}
