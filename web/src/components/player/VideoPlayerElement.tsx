import { usePlaybackTiming } from './playbackTiming'
import { useEffect, useLayoutEffect, useState, useRef } from 'react'
import { Volume2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { TorrentInfo, streamArtworkURL, streamArtURL, resolveArt, isLocalHash, parseLocalHash, localAudioCoverURL, isIOS } from '../../api/client'
import { clientLog } from '../../lib/diag'
import { useAirPlay } from './playerHooks'
import { canPlayNativeHls, audioElementKey } from './playerFormat'
import { shouldShowStartOverlay, shouldShowStartAudioOverlay } from './playerOverlay'
import { kickPastStartGap } from './mediaUrls'
import type { PlaybackFailure } from './playbackFailure'
import { useNativeTokenRecovery } from './useTokenRenewal'
import { useHlsJs } from './useHlsJs'
import { useSeamlessAudio } from './useSeamlessAudio'
import { usePersistedVolume } from './usePersistedVolume'
import { usePendingPlay } from './usePendingPlay'
import { useScreenWakeLock } from './useScreenWakeLock'
import { ResumePrompt, PlayerLoadingOverlay, TranscodingBadge, AirPlayButton, StartAudioOverlay } from './PlayerOverlays'
import { PlayerExperienceOverlays } from './PlayerExperienceOverlays'
import { HlsQualityMenu } from './HlsQualityMenu'
import type { MediaChapter } from '../../api/stream-types'

type VideoPlayerElementProps = {
  readonly videoRef: React.RefObject<HTMLVideoElement | null>
  readonly streamURL: string
  // engineActive: the gapless engine took over the audio (plays on its own <audio> elements). The
  // <video> then stays WITHOUT src and muted (the cover remains), so the audio isn't doubled.
  readonly engineActive?: boolean
  // disableNativeAutoplay: iOS-audio NOT yet started. Apple forbids play() of
  // audio-bearing media outside a gesture, so we do NOT fire non-gesture autoplay/nudge
  // (it would wedge the element at readyState 1, AbortError loop). We show the
  // "Play" overlay; the tap starts it. Flips false after the 1st play (blessed) → auto-advance.
  readonly disableNativeAutoplay?: boolean
  // onPlaybackStarted: fired on the element's 1st 'playing' event. On iOS it marks
  // "blessed" (user started via gesture) → unlocks auto-advance for the following tracks.
  readonly onPlaybackStarted?: () => void
  // suppressStartOverlay: there was already a track in this instance (music track
  // switch, not a cold open). Suppresses the "loading" spinner at the start of the
  // new track — the cover/seekbar stay; without this the spinner flashed on every switch.
  readonly suppressStartOverlay?: boolean
  readonly audioMode: boolean
  readonly subtitleVttURL: string
  readonly subtitleLoaded?: (cues: TextTrackCueList | null) => void
  // Phase 8 (multi-audio HLS master): ABSOLUTE index of the track chosen via the
  // SEAMLESS switch (null = default). Applied by hls.audioTrack / video.audioTracks without
  // recreating the player. Only takes effect when the master exposes >1 rendition; otherwise
  // the switch goes through the legacy ?audio=N path (streamURL) and this stays null.
  readonly seamlessAudioIndex?: number | null
  // probeAudioTracks: probe tracks (in order) to map absolute index →
  // position in the hls.js/WebKit rendition list. See hlsAudioTracks.ts.
  readonly probeAudioTracks?: readonly { index: number }[]
  // onHlsAudioCount reports how many audio tracks the engine exposed (hls.js or
  // native AudioTrackList) so the parent can decide seamless × reload. 0 when there's no HLS.
  readonly onHlsAudioCount?: (n: number) => void
  readonly videoError: boolean
  // The stream session failed (add/token): no URL will ever come for this file.
  readonly sessionFailed?: boolean
  readonly serverReady: boolean
  readonly currentTime: number
  readonly bufferedEnd: number
  readonly info: TorrentInfo | null
  readonly selectedFile: number
  readonly showResumePrompt: boolean
  readonly resumePosition: number | null
  readonly isTranscoded: boolean
  readonly progressive?: boolean
  readonly transcodeFallbackAttempted: boolean
  // Honest loading-overlay copy: codecIncompatFallback is probe-backed
  // (needsTranscode); slowSourceFallback marks a fallback that engaged despite
  // a browser-safe codec (stall-driven). See transcodeHintKey.
  readonly codecIncompatFallback: boolean
  readonly slowSourceFallback: boolean
  readonly mediaToken: string
  readonly renderVideoError: () => React.ReactNode
  readonly formatTime: (s: number) => string
  readonly onVideoError: () => void
  readonly onPlaybackFailure?: (failure: PlaybackFailure) => void
  readonly onTimeUpdate: () => void
  readonly onVideoEnded: () => void
  readonly onVideoCanPlay: () => void
  readonly videoDiagnostic: () => Record<string, unknown>
  readonly onResumeContinue: (pos: number) => void
  readonly onResumeRestart: () => void
  readonly duration?: number
  readonly chapters?: readonly MediaChapter[]
  readonly hasNext?: boolean
  readonly nextLabel?: string
  readonly onNext?: () => void
}

// Album cover shown behind the audio player (audio mode only). Extracted with
// its own audioMode/info guard so VideoPlayerElement's JSX loses the inline
// `audioMode && info &&` conditional → keeps its cognitive complexity under the
// gate. (The <track> elements stay inline in the <video> so the captions-track
// accessibility rule S4084 sees a literal child.)
// audioCoverURL picks the art source: a local file serves its EMBEDDED cover
// (the dedicated route, headerless via ?token=); a torrent uses the per-file
// extracted artwork. Both 204 when there's no picture (the <img> onError hides).
function audioCoverURL(info: TorrentInfo, selectedFile: number, mediaToken: string): string {
  if (isLocalHash(info.infoHash)) {
    const loc = parseLocalHash(info.infoHash)
    if (loc) return localAudioCoverURL(loc.mount, loc.path, mediaToken || undefined)
  }
  return streamArtworkURL(info.infoHash, selectedFile, mediaToken || undefined)
}

function AudioCoverArt({ audioMode, info, selectedFile, mediaToken }: {
  readonly audioMode: boolean
  readonly info: TorrentInfo | null
  readonly selectedFile: number
  readonly mediaToken: string
}) {
  // Fallback when the file has NO embedded picture: for torrents, kick the
  // server-side art chain (embedded → TMDB → WEB SEARCH, music-aware via the AI
  // MusicQuery) and show whatever it resolves — so an album with no cover tag
  // still gets art off the web instead of an empty box. Local files resolve the
  // web fallback server-side, so here they just hide on miss.
  const [fallbackSrc, setFallbackSrc] = useState('')
  const [hidden, setHidden] = useState(false)
  useEffect(() => { setFallbackSrc(''); setHidden(false) }, [info?.infoHash, selectedFile])
  if (!audioMode || !info) return null

  const handleError = async () => {
    if (fallbackSrc || isLocalHash(info.infoHash)) { setHidden(true); return }
    const src = await resolveArt(info.infoHash, -1, info.name).catch(() => null)
    if (src) setFallbackSrc(streamArtURL(info.infoHash))
    else setHidden(true)
  }

  const url = fallbackSrc || audioCoverURL(info, selectedFile, mediaToken)
  return (
    <div className="absolute inset-0 flex items-center justify-center bg-gradient-to-br from-gray-800 to-gray-900 pointer-events-none">
      <Volume2 className="absolute w-12 h-12 text-text-muted" />
      {!hidden && (
        <img
          key={url}
          src={url}
          alt=""
          className="relative max-h-full max-w-full object-contain rounded shadow-2xl"
          onError={handleError}
        />
      )}
    </div>
  )
}

// shouldAttachHlsJs: use hls.js (MSE) for this src? Only for HLS (.m3u8) in a browser
// that does NOT play HLS natively (Chrome/Firefox/Edge) and supports MSE. Safari/iOS
// play the .m3u8 natively; direct sources go straight into <video src>. Extracted out
// of the component to keep VideoPlayerElement's cognitive complexity
// well below the gate (the && chain weighed on the component body).
function shouldAttachHlsJs(streamURL: string): boolean {
  return !!streamURL && streamURL.includes('.m3u8') && !canPlayNativeHls()
}

// audioPreload: iOS/Safari (WebKit) doesn't fetch direct-play audio data without a gesture
// when preload is the mobile default ('metadata') → the 'canplay' event never fires
// and autoplay (tied to onCanPlay) wedges the element at readyState 2. 'auto' in the
// WebKit-audio case forces the fetch. Video and Chrome/Firefox keep the default. (Helper outside
// the component to keep VideoPlayerElement's cognitive complexity at the limit.)
function audioPreload(audioMode: boolean): 'auto' | undefined {
  return audioMode && canPlayNativeHls() ? 'auto' : undefined
}

// handleMetaLoaded: 'loadedmetadata' ALWAYS fires (iOS included). On WebKit
// (iOS/Safari) a stalled direct video parks at readyState 2 and 'canplay'
// (readyState ≥3) NEVER arrives → autoplay was never triggered and the video "loaded
// but didn't play" (confirmed in the logs: loadedmetadata → stalled rs2 → no 'autoplay
// try'). We call the kick here (= onVideoCanPlay, idempotent via autoplayTriedRef +
// seek/resume): the play()→muted-fallback unlocks rs2. Desktop/Chrome keep going on
// 'canplay' (which fires normally there, so the kick here is an idempotent no-op).
function handleMetaLoaded(v: HTMLVideoElement, onTimeUpdate: () => void, kickAutoplay: () => void, disableNativeAutoplay: boolean) {
  clientLog('info', 'player', 'loadedmetadata', { duration: v.duration, videoWidth: v.videoWidth, videoHeight: v.videoHeight, currentSrc: v.currentSrc?.split('?')[0] })
  onTimeUpdate()
  if (canPlayNativeHls() && !disableNativeAutoplay) kickAutoplay()
}

function playerShellClass(audioMode: boolean): string {
  const base = 'bg-black relative w-full mx-auto flex items-center justify-center '
  // Audio: contained cover (max-w-xl). Video: 16:9 aspect via style.
  return base + (audioMode ? 'h-44 sm:h-56 lg:h-72 xl:h-80 max-w-xl' : 'max-h-[70dvh] sm:max-h-[58dvh]')
}

function videoSrcAttr(iosNative: boolean, engineActive: boolean, useHlsJs: boolean, streamURL: string): string | undefined {
  if (iosNative || engineActive || useHlsJs) return undefined
  return streamURL || undefined
}

function nudgeOnGap(
  videoRef: React.RefObject<HTMLVideoElement | null>,
  suppressNudge: boolean,
  label: string,
): void {
  const v = videoRef.current
  if (!v || suppressNudge) return
  if (kickPastStartGap(v)) clientLog('info', 'player', label, { currentTime: v.currentTime })
}

export function VideoPlayerElement({
  videoRef,
  streamURL,
  engineActive = false,
  disableNativeAutoplay = false,
  onPlaybackStarted,
  suppressStartOverlay = false,
  audioMode,
  subtitleVttURL,
  subtitleLoaded,
  seamlessAudioIndex = null,
  probeAudioTracks,
  onHlsAudioCount,
  videoError,
  sessionFailed = false,
  serverReady,
  currentTime,
  bufferedEnd,
  info,
  selectedFile,
  showResumePrompt,
  resumePosition,
  isTranscoded,
  progressive = false,
  transcodeFallbackAttempted,
  codecIncompatFallback,
  slowSourceFallback,
  mediaToken,
  renderVideoError,
  formatTime,
  onVideoError,
  onPlaybackFailure,
  onTimeUpdate,
  onVideoEnded,
  onVideoCanPlay,
  videoDiagnostic,
  onResumeContinue,
  onResumeRestart,
  duration = 0,
  chapters,
  hasNext = false,
  nextLabel,
  onNext,
}: VideoPlayerElementProps) {
  const { t } = useTranslation()
  // HLS (.m3u8) plays natively only on WebKit. Chrome/Firefox/Edge use hls.js.
  // With the gapless engine the <video> has no src → hls.js never attaches.
  const timing = usePlaybackTiming()
  const viaHlsJs = !engineActive && shouldAttachHlsJs(streamURL)
  const { hlsRef, hlsInstance } = useHlsJs({
    videoRef, streamURL, enabled: viaHlsJs, paused: videoError, onHlsAudioCount,
    fileProgress: info?.files[selectedFile]?.progress ?? 0, onFailure: onPlaybackFailure,
  })

  useSeamlessAudio({ videoRef, hlsRef, hlsInstance, elementGone: videoError, engineActive, useHlsJs: viaHlsJs, streamURL, seamlessAudioIndex, probeAudioTracks, onHlsAudioCount })
  // Restore mute/volume onto this element — a new one is mounted on every
  // file/mode switch (see the `key` below), which used to reset both.
  usePersistedVolume({ mediaRef: videoRef, forceMuted: engineActive, elementKey: `${audioElementKey(audioMode, isTranscoded)}:${videoError}` })
  const airplay = useAirPlay(videoRef, streamURL)

  const suppressNudge = disableNativeAutoplay && !isTranscoded
  const iosNative = isIOS() && !engineActive && !viaHlsJs
  const attachedSrcRef = useRef('')
  useEffect(() => {
    const v = videoRef.current
    if (!v || !iosNative || !streamURL || disableNativeAutoplay) return
    if (attachedSrcRef.current === streamURL) return
    attachedSrcRef.current = streamURL
    v.src = streamURL
  }, [videoRef, iosNative, streamURL, disableNativeAutoplay])

  const fileKey = `${info?.infoHash ?? ''}:${selectedFile}`
  const pendingPlay = usePendingPlay({
    videoRef, streamURL, attachedSrcRef, fileKey,
    failed: videoError || sessionFailed, ownsSrc: iosNative, autoStart: !disableNativeAutoplay, promptOpen: showResumePrompt,
  })
  const native = useNativeTokenRecovery({
    videoRef, fileKey, progressive, replay: pendingPlay.replay, token: viaHlsJs ? '' : mediaToken, onFailure: onPlaybackFailure,
  })
  const needsTap = disableNativeAutoplay || pendingPlay.refused
  const showStartAudioOverlay = shouldShowStartAudioOverlay({
    disableNativeAutoplay: needsTap, pendingPlay: pendingPlay.pending, videoError: videoError || sessionFailed,
    showResumePrompt, currentTime: pendingPlay.refused ? 0 : currentTime,
  })

  const showLoading = shouldShowStartOverlay({
    videoError, engineActive, suppressStartOverlay, disableNativeAutoplay: needsTap, currentTime, bufferedEnd,
    pendingPlay: pendingPlay.pending && !showResumePrompt,
  })
  const showResume = showResumePrompt && resumePosition !== null
  // The resume prompt waits for the USER, so the phone may lock normally there.
  useScreenWakeLock(isIOS() && !showResumePrompt && pendingPlay.pending)

  return (
    <div className={playerShellClass(audioMode)} style={audioMode ? undefined : { aspectRatio: '16 / 9' }}>
      <AudioCoverArt audioMode={audioMode} info={info} selectedFile={selectedFile} mediaToken={mediaToken} />
      {showResume && (
        <ResumePrompt
          resumePosition={resumePosition!}
          formatTime={formatTime}
          onContinue={(pos) => { pendingPlay.arm(pos); onResumeContinue(pos) }}
          onRestart={() => { pendingPlay.arm(0); onResumeRestart() }}
        />
      )}
      {showLoading && (
        <PlayerLoadingOverlay
          serverReady={serverReady}
          resumePosition={resumePosition}
          info={info}
          selectedFile={selectedFile}
          isTranscoded={isTranscoded}
          codecIncompatFallback={codecIncompatFallback}
          slowSourceFallback={slowSourceFallback}
          formatTime={formatTime}
        />
      )}
      {showStartAudioOverlay && <StartAudioOverlay onPlay={pendingPlay.start} />}
      <TranscodingBadge attempted={transcodeFallbackAttempted} videoError={videoError} />
      <AirPlayButton airplay={airplay} videoError={videoError} />
      <HlsQualityMenu hls={hlsInstance} />
      <PlayerExperienceOverlays
        videoRef={videoRef}
        chapters={chapters}
        currentTime={currentTime}
        duration={duration}
        hasNext={hasNext}
        nextLabel={nextLabel}
        audioMode={audioMode}
        videoError={videoError}
        showResumePrompt={showResume}
        onNext={onNext}
      />
      {!videoError && (
        <video
          key={audioElementKey(audioMode, isTranscoded)}
          ref={videoRef}
          src={videoSrcAttr(iosNative, engineActive, viaHlsJs, streamURL)}
          muted={engineActive}
          controls={!audioMode}
          autoPlay={!disableNativeAutoplay && !native.paused}
          preload={iosNative ? 'none' : audioPreload(audioMode)}
          playsInline
          {...{ 'webkit-playsinline': 'true', 'x-webkit-airplay': 'allow' } as any}
          className={`max-h-full max-w-full${audioMode ? ' w-full h-full' : ''}`}
          onError={() => { if (!native.recover() && !pendingPlay.absorbError()) onVideoError() }}
          onLoadStart={() => { timing.load(); clientLog('info', 'player', 'loadstart', { src: streamURL.split('?')[0] }) }}
          onPlay={native.onPlay}
          onPause={() => { native.onPause(); timing.pause(); pendingPlay.onPause() }}
          onStalled={() => {
            native.onWait()
            clientLog('warn', 'player', 'stalled', videoDiagnostic())
            nudgeOnGap(videoRef, suppressNudge, 'start-gap nudge (stalled)')
          }}
          onWaiting={() => {
            native.onWait()
            timing.wait(videoRef.current?.paused ?? true)
            clientLog('info', 'player', 'waiting (buffering)', { readyState: videoRef.current?.readyState })
            nudgeOnGap(videoRef, suppressNudge, 'start-gap nudge (waiting)')
          }}
          onTimeUpdate={() => { pendingPlay.onTimeUpdate(); onTimeUpdate() }}
          onLoadedMetadata={(e) => {
            handleMetaLoaded(e.currentTarget, onTimeUpdate, onVideoCanPlay, disableNativeAutoplay)
            pendingPlay.onLoadedMetadata()
          }}
          onProgress={() => {
            nudgeOnGap(videoRef, suppressNudge, 'start-gap nudge (progress)')
            onTimeUpdate()
          }}
          onEnded={onVideoEnded}
          onCanPlay={() => { onVideoCanPlay(); pendingPlay.onCanPlay() }}
          onPlaying={() => { pendingPlay.onPlaying(); timing.play(streamURL); onPlaybackStarted?.() }}
        >
          <PlayerSubtitleTrack
            key={JSON.stringify([info?.infoHash, selectedFile, subtitleVttURL])}
            subtitleVttURL={subtitleVttURL}
            subtitleLoaded={subtitleLoaded}
          />
          <track kind="captions" srcLang="pt" label={t('player.video.captionsTrackLabel')} />
        </video>
      )}
      {videoError && renderVideoError()}
    </div>
  )
}

function PlayerSubtitleTrack({ subtitleVttURL, subtitleLoaded }: Pick<VideoPlayerElementProps, 'subtitleVttURL' | 'subtitleLoaded'>) {
  const { t } = useTranslation()
  const ref = useRef<HTMLTrackElement>(null)
  // Track load does not bubble to React's delegated listener.
  useLayoutEffect(() => {
    const el = ref.current
    if (!el || !subtitleVttURL || !subtitleLoaded) return
    const loaded = () => subtitleLoaded(el.track.cues)
    el.addEventListener('load', loaded)
    return () => el.removeEventListener('load', loaded)
  }, [subtitleVttURL, subtitleLoaded])
  return (
    <track
      ref={ref}
      kind={subtitleVttURL ? 'subtitles' : 'metadata'}
      src={subtitleVttURL || ''}
      srcLang={subtitleVttURL ? 'pt' : ''}
      label={subtitleVttURL ? t('player.video.subtitleTrackLabel') : ''}
      default
    />
  )
}
