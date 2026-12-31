import { useLayoutEffect, useRef, type RefObject } from 'react'
import { playbackURL } from '../../api/stream-urls'
import type { PlaybackProgressStore } from './playbackProgressStore'

type Source = { audioMode: boolean; audioDirectSrc: string; streamURL: string }

// Adding the private flag reloads the native player. At commit time the browser
// may already have reset currentTime and paused, so use the last playback events.
export function usePrivateSource(
  mediaRef: RefObject<HTMLMediaElement | null>, source: Source, progress: PlaybackProgressStore,
) {
  const src = source.audioMode ? source.audioDirectSrc : source.streamURL
  const last = useRef({ src, paused: false })
  useLayoutEffect(() => {
    const previous = last.current
    const current = { src, paused: false }
    last.current = current
    const media = mediaRef.current
    if (!media || !src) return
    const play = () => { current.paused = false }
    const pause = () => { current.paused = true }
    const at = progress.getSnapshot().currentTime
    const restore = () => {
      if (previous.paused) media.pause()
      if (Number.isFinite(at) && at > 0) media.currentTime = at
    }
    if (previous.src && src !== previous.src && src === playbackURL(previous.src, true)) {
      media.addEventListener('loadedmetadata', restore, { once: true })
    }
    media.addEventListener('playing', play)
    media.addEventListener('pause', pause)
    return () => {
      media.removeEventListener('playing', play)
      media.removeEventListener('pause', pause)
      media.removeEventListener('loadedmetadata', restore)
    }
  }, [mediaRef, src, progress])
}
