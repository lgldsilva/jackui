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
  // This hook owns the element's src (iOS). Elsewhere React or hls.js does, and
  // no wait may be armed: it would unload or replace their source.
  readonly ownsSrc: boolean
  // Identity of the file: another file is another request, so the tap expires.
  readonly fileKey: string
  // Nothing left to wait for: media error, or the stream session itself failed.
  readonly failed: boolean
  // The element was already unlocked (blessed): a new file starts by itself, so
  // the wait is armed without a tap. The autoplay path issues the first play().
  readonly autoStart: boolean
  // The resume prompt is up: returning to the page must not play behind it.
  readonly promptOpen: boolean
  // Last URL put on the element, shared with the post-gesture auto-advance path.
  readonly attachedSrcRef: React.MutableRefObject<string>
}

export type PendingPlay = {
  // The user asked to play and the media has not started yet.
  readonly pending: boolean
  // iOS refused the play: only another tap can start it.
  readonly refused: boolean
  // Call synchronously from the tap.
  readonly start: () => void
  readonly replay: () => void
  // The caller plays by itself from `position` (resume prompt); only wait for it.
  readonly arm: (position: number) => void
  readonly onPlaying: () => void
  readonly onTimeUpdate: () => void
  readonly onLoadedMetadata: () => void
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
export function usePendingPlay({ videoRef, streamURL, ownsSrc, fileKey, failed, autoStart, promptOpen, attachedSrcRef }: Options): PendingPlay {
  const [pending, setPending] = useState(false)
  const [refused, setRefused] = useState(false)
  // Mirrors `pending` for DOM/promise callbacks that outlive a render.
  const wanted = useRef<'tap' | 'auto' | null>(null)
  const attempt = useRef(0)
  const pauseTimer = useRef<ReturnType<typeof setTimeout>>()
  // Where a reload during the wait has to come back to.
  const startAt = useRef(0)
  const suspended = useRef({ broken: false, returnedAt: 0 })

  const clearPauseCheck = () => {
    clearTimeout(pauseTimer.current)
    pauseTimer.current = undefined
  }

  const setWanted = (kind: 'tap' | 'auto' | null) => {
    clearPauseCheck()
    wanted.current = kind
    startAt.current = 0
    if (!kind) attempt.current++
    setPending(kind !== null)
    setRefused(false)
  }

  // Gives up unless the element is playing again (or failing) a moment later.
  const checkPausedSoon = () => {
    clearPauseCheck()
    pauseTimer.current = setTimeout(() => {
      pauseTimer.current = undefined
      const v = videoRef.current
      if (v?.paused && !v.error) setWanted(null)
    }, PAUSE_SETTLE_MS)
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
        // canplay/return; an unsupported source goes through onError. A refusal
        // while locked is retried on return.
        if (!ownsSrc || name !== 'NotAllowedError' || document.hidden) return
        setWanted(null)
        setRefused(true)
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
    if (!v || !ownsSrc) return
    clientLog('info', 'player', 'tap "Play" (gesture) → src+play()', { readyState: v.readyState, hasURL: !!streamURL })
    suspended.current = { broken: false, returnedAt: 0 }
    setWanted('tap')
    // After a refusal the source may be loaded and mid-file: keep its position.
    if (attachedSrcRef.current !== streamURL || v.readyState === 0 || v.error) attach(v)
    tryPlay(v)
  }

  // A refreshed URL is already attached. Only iOS needs the pending gesture.
  const replay = () => {
    const v = videoRef.current
    if (!v) return
    if (ownsSrc) setWanted('tap')
    tryPlay(v)
  }

  const arm = (position: number) => {
    if (!ownsSrc) return
    setWanted('tap')
    startAt.current = position
  }

  // Removing src alone leaves the old file playing while the next token is pending.
  useEffect(() => () => {
    const v = videoRef.current
    if (!v) return
    const detached = !v.src && v.currentSrc && !v.currentSrc.startsWith('blob:')
    if (!attachedSrcRef.current && !detached) return
    attachedSrcRef.current = ''
    v.removeAttribute('src')
    v.load()
  }, [fileKey, videoRef, attachedSrcRef])

  // Declared before the URL effect: the old wait ends before the new file's URL
  // could be played with it.
  useEffect(() => {
    if (ownsSrc && autoStart && !failed) {
      setWanted('auto')
      // "Try again" mounts a new, empty <video> for the same URL.
      const v = videoRef.current
      if (v && !v.src) attach(v)
    }
    return () => setWanted(null)
    // autoStart flips when the FIRST playback starts; that is not a new wait.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fileKey, failed])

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
    if (!v || !wanted.current || promptOpen) return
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
      if (document.hidden) clearPauseCheck()
      else resumeRef.current()
    }
    document.addEventListener('visibilitychange', onVisibility)
    return () => document.removeEventListener('visibilitychange', onVisibility)
  }, [pending])

  const onPause = () => {
    const v = videoRef.current
    if (!v || !wanted.current || document.hidden || v.error) return
    // Before any data an auto start has no play() to pause: that is the unload.
    if (wanted.current === 'auto' && v.readyState === 0) return
    checkPausedSoon()
  }

  // 'playing' does not fire when a seek lands on buffered data.
  const onTimeUpdate = () => {
    const v = videoRef.current
    if (v && wanted.current && !v.paused && !v.seeking && v.readyState >= 3) setWanted(null)
  }

  // A reload of the source (buffer retry) leaves the element paused without a
  // 'pause' event, and WebKit may never reach 'canplay' on a paused element.
  const onLoadedMetadata = () => {
    const v = videoRef.current
    if (!v || wanted.current !== 'tap') return
    if (startAt.current > 0 && v.currentTime < 1) v.currentTime = startAt.current
    if (v.paused && !document.hidden && !pauseTimer.current) tryPlay(v)
  }

  const onCanPlay = () => {
    const v = videoRef.current
    // A running pause check means the user may just have paused: let it decide.
    if (!v?.paused || !wanted.current || document.hidden || pauseTimer.current) return
    if (wanted.current === 'tap') tryPlay(v)
    // The autoplay path has just tried: refused, or showing the resume prompt.
    else checkPausedSoon()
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

  return {
    pending, refused, start, replay, arm, onPlaying: () => setWanted(null), onTimeUpdate, onLoadedMetadata,
    onPause, onCanPlay, absorbError,
  }
}
