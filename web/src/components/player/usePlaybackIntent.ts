import { useEffect, useRef, useState } from 'react'
import { api } from '../../api/http'

type Status = { status: string; mode?: string; encoder?: string }
type Intent = Status & { source: string; id: string }

function nonce() {
  const bytes = globalThis.crypto.getRandomValues(new Uint8Array(16))
  return Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')
}

function control(path: string, playback: string, action: string) {
  return api.post<Status>(path, null, { params: { action, playback }, timeout: 5000 })
}

// The local wildcard is relayed to the primary. Torrent processing stays on the edge.
// Registration never reserves an encoder. Only a media request can consume capacity.
export function usePlaybackIntent(source: string, authenticated: boolean, hls: boolean, failed: boolean, userPlay = false) {
  const path = source.startsWith('local-') ? '/local/playback' : '/stream/playback'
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
    const release = () => { void control(path, playback, 'release').catch(() => {}) }
    const action = explicit.current || userPlay ? 'start' : 'passive'
    explicit.current = false
    void control(path, playback, action).then(({ data }) => {
      if (disposed) release()
      else setState({ ...data, source: key, id: playback })
    }).catch(err => {
      if (disposed) return
      const code = err?.response?.status
      setState(code === 404 || code === 405 ? legacy : { source: key, id: playback, status: 'unavailable' })
    })
    return () => { disposed = true; release() }
  }, [source, key, path, authenticated, userPlay])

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
        const { data } = await control(path, id, 'status')
        if (!stopped) setState(prev => prev?.id === id && prev.status !== 'busy' && prev.status !== 'replaced' ? { ...prev, ...data,
          status: data.status === 'unknown' ? 'replaced' : data.status } : prev)
      } catch { /* A transient network error is not a revocation. */ }
      if (!stopped) timer = setTimeout(check, 4000)
    }
    timer = setTimeout(check, failed ? 0 : 1200)
    return () => { stopped = true; clearTimeout(timer) }
  }, [id, hls, blocked, path, failed])

  return { id, mode: current?.mode, encoder: current?.encoder, blocked, status: current?.status,
    resume() { explicit.current = true; setAttempt(n => n + 1) } }
}
