import { useEffect, type RefObject } from 'react'

// usePlaybackRate keeps the chosen speed on the media element. Loading a source
// puts it back to normal speed, and the error screen replaces the element.
export function usePlaybackRate(mediaRef: RefObject<HTMLMediaElement | null>, speed: number, elementGone: boolean) {
  useEffect(() => {
    const el = mediaRef.current
    if (!el || elementGone) return
    const apply = () => { el.playbackRate = speed }
    apply()
    el.addEventListener('loadstart', apply)
    return () => el.removeEventListener('loadstart', apply)
  }, [mediaRef, speed, elementGone])
}
