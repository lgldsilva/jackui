import { useEffect, useRef, useState } from 'react'
import type Hls from 'hls.js'
import { clientLog } from '../../lib/diag'
import { wireHlsAudioSubs } from './hlsAudioTracks'
import { createHlsRecovery, hlsPlaylistPolicies } from './hlsRecovery'
import { tryAutoplayMutedFallback } from './mediaUrls'
import type { PlaybackFailure } from './playbackFailure'

type AttachOptions = {
  readonly onHlsAudioCount: ((n: number) => void) | undefined
  readonly hlsRef: React.MutableRefObject<Hls | null>
  readonly onHls: (hls: Hls | null) => void
  readonly HlsCtor: typeof Hls
  readonly fileProgress: () => number
  readonly onFailure: (failure: PlaybackFailure) => void
}

export function attachHlsJs(video: HTMLVideoElement, streamURL: string, options: AttachOptions): () => void {
  const { onHlsAudioCount, hlsRef, onHls, HlsCtor, fileProgress, onFailure } = options
  // Modest forward buffer: on-demand transcode + seek-restart — requesting
  // fragments far from the transcoder forces an expensive restart.
  const hls = new HlsCtor({
    enableWorker: true,
    lowLatencyMode: false,
    startPosition: 0,
    // Lowest rung first: torrent pieces are still arriving; 1080p/5 Mbps
    // cold-start is the stall users feel. hls.js sorts levels by bitrate.
    startLevel: 0,
    testBandwidth: false,
    maxBufferLength: 20,
    maxMaxBufferLength: 40,
    backBufferLength: 30,
    fragLoadingTimeOut: 60000,
    ...hlsPlaylistPolicies,
  })
  let released = false
  // Drop every reference to this instance exactly once — on an unrecoverable
  // error or on effect cleanup. Keeping a destroyed Hls in hlsRef/state let the
  // quality menu and seamless-audio code call into it (#200).
  const release = () => {
    if (released) return
    released = true
    recovery.stop()
    if (hlsRef.current === hls) hlsRef.current = null
    onHls(null)
    onHlsAudioCount?.(0)
    hls.destroy()
  }
  const recovery = createHlsRecovery({
    hls, streamURL, fileProgress,
    // Releasing puts the element back at zero: the page reads the position first.
    onGiveUp: failure => { onFailure(failure); release() },
  })
  hls.on(HlsCtor.Events.ERROR, (_evt, data) => {
    if (released) return
    // Capacity and revocation belong to the playback control plane. Replaying
    // the manifest from this instance cannot recover either condition.
    const code = data.response?.code
    if (code === 410 || code === 429) {
      if (!data.fatal) return
      release()
      const playback = new URL(streamURL, document.baseURI).searchParams.get('playback')
      if (playback) {
        video.dispatchEvent(new CustomEvent('playback-blocked', { bubbles: true, detail: { code, playback } }))
        return
      }
      onFailure({ reason: 'server', status: code, detail: data.details })
      return
    }
    recovery.onError(data, HlsCtor.ErrorTypes)
  })
  hls.on(HlsCtor.Events.LEVEL_LOADED, recovery.onLevelLoaded)
  hls.on(HlsCtor.Events.FRAG_BUFFERED, (_evt, data) => { if (data.frag.type === 'main') recovery.onVideoBuffered() })
  hls.on(HlsCtor.Events.MANIFEST_PARSED, () => { tryAutoplayMutedFallback(video) })
  wireHlsAudioSubs(hls, onHlsAudioCount)
  hlsRef.current = hls
  onHls(hls)
  hls.loadSource(streamURL)
  hls.attachMedia(video)
  return release
}

// useHlsJs plays an HLS source through hls.js. `paused` is the error screen: it
// replaces the <video>, so leaving it must attach again to the new element even
// though the URL is the same.
export function useHlsJs({ videoRef, streamURL, enabled, paused, onHlsAudioCount, fileProgress, onFailure }: {
  readonly videoRef: React.RefObject<HTMLVideoElement | null>
  readonly streamURL: string
  readonly enabled: boolean
  readonly paused: boolean
  readonly onHlsAudioCount?: (n: number) => void
  readonly fileProgress: number
  readonly onFailure?: (failure: PlaybackFailure) => void
}) {
  const hlsRef = useRef<Hls | null>(null)
  const [hlsInstance, setHlsInstance] = useState<Hls | null>(null)
  const latest = useRef({ fileProgress, onFailure })
  latest.current = { fileProgress, onFailure }

  useEffect(() => {
    const v = videoRef.current
    if (!v || !enabled || !streamURL || paused) return
    let cancelled = false
    let cleanup: (() => void) | undefined
    const fail = (failure: PlaybackFailure) => {
      if (cancelled) return
      clientLog('warn', 'player', 'hls.js gave up', failure)
      latest.current.onFailure?.(failure)
    }
    import('hls.js').then(({ default: HlsCtor }) => {
      if (cancelled) return
      if (!HlsCtor.isSupported()) {
        fail({ reason: 'unsupported' })
        return
      }
      cleanup = attachHlsJs(v, streamURL, {
        onHlsAudioCount, hlsRef, onHls: setHlsInstance, HlsCtor,
        fileProgress: () => latest.current.fileProgress, onFailure: fail,
      })
    }).catch(err => fail({ reason: 'server', detail: String(err) }))
    return () => {
      cancelled = true
      cleanup?.()
    }
  }, [videoRef, streamURL, enabled, paused, onHlsAudioCount])

  return { hlsRef, hlsInstance }
}
