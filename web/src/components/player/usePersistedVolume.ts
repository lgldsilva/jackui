import {
  PrivateAudio,
  MUTED_KEY,
  VOLUME_KEY,
  clampVolume,
  readPersistedAudio,
  writePersistedAudio,
} from './playerSettings'
import { useContext, useEffect, useRef, type RefObject } from 'react'

// Mute/volume are per-USER preferences, not per-media: the <video> is recreated
// on every file/mode switch (audioElementKey drives its `key`), so a brand-new
// element used to come back unmuted at volume 1 and the user had to mute again
// on every play. Persisted under the shared "jackui:" namespace, same as the
// playback speed.
export { MUTED_KEY, VOLUME_KEY, clampVolume, readPersistedAudio, writePersistedAudio }

// usePersistedVolume restores mute+volume onto the current media element and
// records every user change. Listening to `volumechange` covers BOTH input
// paths: the native controls (the <video> renders `controls`) and the M/arrow
// keyboard shortcuts, which mutate the element directly (playerHooks.ts).
//
// The ref is an HTMLMediaElement so the same hook serves the <video> and the
// gapless engine's <audio>.
export function usePersistedVolume({ mediaRef, forceMuted = false, elementKey }: {
  readonly mediaRef: RefObject<HTMLMediaElement | null>
  /**
   * The gapless engine plays audio through its own <audio>, so the <video> MUST
   * stay silent while it's active. That silence is engine-driven, never a user
   * preference — so it's applied but not recorded.
   */
  readonly forceMuted?: boolean
  /** Changes whenever the element is remounted, re-running the restore. */
  readonly elementKey?: string
}): void {
  const privateAudio = useContext(PrivateAudio)
  const audioRef = useRef(privateAudio?.value)
  audioRef.current = privateAudio?.value

  useEffect(() => {
    const el = mediaRef.current
    if (!el) return

    const apply = () => {
      const { muted, volume } = privateAudio ? audioRef.current! : readPersistedAudio()
      el.volume = volume
      el.muted = forceMuted || muted
    }
    apply()

    const onVolumeChange = () => {
      if (forceMuted) return
      if (!privateAudio) {
        writePersistedAudio(el.muted, el.volume)
        return
      }
      const next = { muted: el.muted, volume: clampVolume(el.volume) }
      const prev = audioRef.current
      if (prev && prev.muted === next.muted && prev.volume === next.volume) return
      audioRef.current = next
      privateAudio.set(next)
    }
    // `loadstart` re-applies when only the src swaps (no remount, so no new key).
    el.addEventListener('volumechange', onVolumeChange)
    el.addEventListener('loadstart', apply)
    return () => {
      el.removeEventListener('volumechange', onVolumeChange)
      el.removeEventListener('loadstart', apply)
    }
  }, [mediaRef, forceMuted, elementKey, privateAudio])
}
