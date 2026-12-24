import { useEffect, useRef, useState } from 'react'
import { clientLog } from '../../lib/diag'

// A user pause is only believed after this long: locking the iPhone also fires
// 'pause', sometimes just before the page is reported hidden.
const PAUSE_SETTLE_MS = 400
// Media errors caused by the suspended network can surface right after return.
const RETURN_GRACE_MS = 3000
const MEDIA_ERR_NETWORK = 2
const MEDIA_ERR_SRC_NOT_SUPPORTED = 4

type Options = {
  readonly videoRef: React.RefObject<HTMLVideoElement | null>
  readonly streamURL: string
  // Identity of the file: another file is another request, so the tap expires.
  readonly fileKey: string
  readonly videoError: boolean
  // Last URL put on the element, shared with the post-gesture auto-advance path.
  readonly attachedSrcRef: React.MutableRefObject<string>
}

export type PendingPlay = {
  // The user asked to play and the media has not started yet.
  readonly pending: boolean
  // Call synchronously from the tap.
  readonly start: () => void
  readonly onPlaying: () => void
  readonly onPause: () => void
  readonly onCanPlay: () => void
  // True when the error came from the page being suspended and was handled here.
  readonly absorbError: () => boolean
}

// usePendingPlay remembers a tap on "Play" until the media really starts. On iOS
// the tap may come before the stream URL exists, the URL may change while the
// source loads (direct → HLS), and the phone may lock meanwhile; each of those
// used to lose the tap. play() inside the tap unlocks the ELEMENT, so the later
// programmatic play() must reuse the same <video>.
export function usePendingPlay({ videoRef, streamURL, fileKey, videoError, attachedSrcRef }: Options): PendingPlay {
  const [pending, setPending] = useState(false)
  // Mirrors `pending` for DOM/promise callbacks that outlive a render.
  const wanted = useRef(false)
  const attempt = useRef(0)
  const pauseTimer = useRef<ReturnType<typeof setTimeout>>()
  const suspended = useRef({ broken: false, returnedAt: 0 })

  const setWanted = (on: boolean) => {
    clearTimeout(pauseTimer.current)
    wanted.current = on
    if (!on) attempt.current++
    setPending(on)
  }

  const tryPlay = (v: HTMLVideoElement) => {
    const mine = ++attempt.current
    v.play().then(
      () => clientLog('info', 'player', 'pending play ok', { readyState: v.readyState }),
      (e: unknown) => {
        // A newer attempt (new src) aborts the older one: not a failure.
        if (mine !== attempt.current) return
        const name = (e as { name?: string } | null)?.name
        clientLog('warn', 'player', 'pending play rejected', { name, err: String(e) })
        // Only a policy refusal needs another tap. AbortError is retried on
        // canplay/return; an unsupported source goes through onError.
        if (name === 'NotAllowedError') setWanted(false)
      },
    )
  }

  const attach = (v: HTMLVideoElement) => {
    if (!streamURL) return
    attachedSrcRef.current = streamURL
    v.src = streamURL
  }

  const start = () => {
    const v = videoRef.current
    if (!v) return
    clientLog('info', 'player', 'tap "Play" (gesture) → src+play()', { readyState: v.readyState, hasURL: !!streamURL })
    suspended.current = { broken: false, returnedAt: 0 }
    setWanted(true)
    attach(v)
    tryPlay(v)
  }

  // Declared before the URL effect: a file switch cancels the tap before the new
  // file's URL could be played with it.
  useEffect(() => () => setWanted(false), [fileKey])
  useEffect(() => { if (videoError) setWanted(false) }, [videoError])

  useEffect(() => {
    const v = videoRef.current
    if (!v || !wanted.current || !streamURL || attachedSrcRef.current === streamURL) return
    attach(v)
    tryPlay(v)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [streamURL])

  // Back from the lock screen / another app.
  const resume = () => {
    const v = videoRef.current
    if (!v || !wanted.current) return
    const { broken } = suspended.current
    suspended.current = { broken: false, returnedAt: Date.now() }
    if (broken || v.readyState === 0) attach(v)
    tryPlay(v)
  }
  const resumeRef = useRef(resume)
  resumeRef.current = resume
  useEffect(() => {
    if (!pending) return
    const onVisibility = () => {
      if (document.hidden) clearTimeout(pauseTimer.current)
      else resumeRef.current()
    }
    document.addEventListener('visibilitychange', onVisibility)
    return () => document.removeEventListener('visibilitychange', onVisibility)
  }, [pending])

  const onPause = () => {
    if (!wanted.current || document.hidden) return
    clearTimeout(pauseTimer.current)
    pauseTimer.current = setTimeout(() => {
      if (videoRef.current?.paused) setWanted(false)
    }, PAUSE_SETTLE_MS)
  }

  const onCanPlay = () => {
    const v = videoRef.current
    if (v?.paused && wanted.current && !document.hidden) tryPlay(v)
  }

  const absorbError = () => {
    const v = videoRef.current
    const code = v?.error?.code
    if (!v || !wanted.current || (code !== MEDIA_ERR_NETWORK && code !== MEDIA_ERR_SRC_NOT_SUPPORTED)) return false
    if (document.hidden) {
      suspended.current.broken = true
      return true
    }
    if (Date.now() - suspended.current.returnedAt > RETURN_GRACE_MS) return false
    suspended.current.returnedAt = 0 // one reload per return, then the normal error path
    attach(v)
    tryPlay(v)
    return true
  }

  return { pending, start, onPlaying: () => setWanted(false), onPause, onCanPlay, absorbError }
}
