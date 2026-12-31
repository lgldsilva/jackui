import { savePlayhead, useCopyFallback, usePlaybackIntent } from './player/usePlaybackIntent'
import { usePlaybackPreference } from './player/playbackPreference'
import { useCallback, useState, useEffect, useRef, lazy, Suspense } from 'react'
import { useTranslation } from 'react-i18next'
import { X, Loader2, AlertCircle, Maximize2 } from 'lucide-react'
import {
  TorrentInfo,
  StreamProbe,
  TranscodeCapabilities,
  isIOS,
  getSubtitleSettings,
  type SubtitleSettings,
} from '../api/client'
import { usePersistedState } from '../lib/storage'
import { useScrollLock } from '../lib/useScrollLock'
import { useSwipe } from '../lib/useSwipe'
import { useIncognito } from '../lib/incognito'
import { useHeldPrivacy } from './player/usePrivatePlayback'
import { useAuth } from '../auth/AuthContext'
import { detectViewerKind } from './viewer/viewerKind'
import { previewRawURL } from '../api/preview'
import { useHoverThumb } from './FileThumbHover'
import { parseEpisodeTag, type FileType } from './player/playerFormat'
import { useSubtitles } from './player/useSubtitles'
import { computeIsTranscoded, computeMediaUrls } from './player/mediaUrls'
import { seamlessAudioAvailable } from './player/hlsAudioTracks'
import { useToast } from './Toast'

const FilePreviewModal = lazy(() => import('./FilePreviewModal'))
const DownloadModal = lazy(() => import('./DownloadModal'))
import type { PlayerModalProps } from './player/playerTypes'
import { minimizedOrFullClass, shellProps, renderPlayerHeader } from './player/PlayerHeader'
import { renderTorrentInfoModal } from './player/TorrentInfoSheet'
import { FavoriteFolderPicker } from './player/FavoriteFolderPicker'
import { renderPlaylistBar } from './player/PlaylistBar'
import { createPlaybackProgressStore } from './player/playbackProgressStore'
import { VideoErrorOverlay } from './player/VideoErrorOverlay'
import { ActiveStreamView } from './player/ActiveStreamView'
import { usePlayerDownloads } from './player/usePlayerDownloads'
import { usePlayerShellFocus } from './player/usePlayerShellFocus'
import { useStreamSession } from './player/useStreamSession'
import { useScreenWakeLock } from './player/useScreenWakeLock'
import { emptyWatched } from './player/watchedAccumulator'
import { useResumePlayback } from './player/useResumePlayback'
import { useCast } from './player/useCast'
import { useVideoFallback } from './player/useVideoFallback'
import { isMediaTokenExpired, isTokenFailure, useTokenRenewal } from './player/useTokenRenewal'
import type { PlaybackFailure } from './player/playbackFailure'
import { useFullscreen } from './player/useFullscreen'
import { useFavorites } from './player/useFavorites'
import { usePlayerTransport } from './player/usePlayerTransport'
import { usePlaybackProgress } from './player/usePlaybackProgress'
import { popOutToNewTab } from './player/popOut'

export type { PlaylistMeta } from './player/playerTypes'

function SessionError({ streamError, tokenError, onRetry }: Readonly<{
  streamError: string
  tokenError: string
  onRetry: () => void
}>) {
  const { t } = useTranslation()
  return (
    <div role="alert" className="m-5 p-4 bg-red-500/10 border border-red-500/30 rounded-xl">
      <p className="flex items-center gap-2 text-red-400 font-medium">
        <AlertCircle className="w-4 h-4" />
        {t('player.modal.streamError')}
      </p>
      <p className="text-sm text-red-700 dark:text-red-300 mt-1">{streamError || tokenError}</p>
      <p className="text-xs text-text-muted mt-3">
        {streamError ? t('player.modal.streamErrorHint') : t('player.modal.tokenErrorHint')}
      </p>
      <button type="button" className="mt-4 text-sm text-green-400 hover:underline" onClick={onRetry}>
        {t('player.modal.tryAgain')}
      </button>
    </div>
  )
}

export default function PlayerModal({
  result,
  onClose,
  initialFileIndex,
  onFileSelected,
  initialSeek,
  playlist = null,
  onPlaylistAdvance,
  onAutoAdvance,
  passive = false,
  privatePlayback: openingPrivate,
  onPlaylistPrevious,
  onPlaylistJump,
  repeat = 'none',
  shuffle = false,
  onCycleRepeat,
  onToggleShuffle,
  onPrefetchNextPlaylist,
  onPrefetchNextNextPlaylist,
  startMinimized = false,
  audioMode = false,
  fullViewport = false,
  onHome,
  onProgress,
}: PlayerModalProps) {
  const { t } = useTranslation()
  const { notifyError } = useToast()
  const [info, setInfo] = useState<TorrentInfo | null>(null)
  const [loading, setLoading] = useState(false)
  const [streamError, setError] = useState('')
  // blessed (iOS): the user ALREADY started playback in this session via a gesture (tap
  // on "Play"). Apple then allows programmatic load()/play() for the
  // following tracks ("once the user has started playing the first media element").
  const [blessed, setBlessed] = useState(false)
  const [selectedFile, setSelectedFile] = useState<number>(-1)
  // Scrolls the file list to the currently-playing file when the picker opens —
  // a season pack reopened at episode 20 lands on it instead of at the top.
  const selectedFileRef = useRef<HTMLButtonElement>(null)
  const [videoError, setVideoError] = useState(false)
  // Minimized (picture-in-picture-style) mode. The <video> element stays
  // mounted in the same DOM position — only the surrounding container shrinks.
  const [minimized, setMinimized] = useState(startMinimized)
  // Lock background scroll while the player is full-screen; allow it when
  // minimized (PiP) so the user can still browse the page behind the card.
  useScrollLock(!minimized)
  const shellRef = usePlayerShellFocus(minimized)
  // Mobile: secondary controls collapsed behind an "Options" toggle.
  // Subtitles backend configured? (feature flag; the rest of the subtitle
  // cluster lives in useSubtitles.)
  const [subEnabled, setSubEnabled] = useState(false)
  // Subtitle DEFAULTS (settings.subtitles): auto_fetch gates the auto subtitle
  // pipeline; burn_default routes the auto-subtitle session through the
  // progressive transcode with ?burnsub. One GET per modal open, threaded down;
  // a failed load stays null → both consumers fail CLOSED (auto_fetch would
  // otherwise kick the pipeline server-side; burn is opt-in anyway).
  const [subtitleSettings, setSubtitleSettings] = useState<SubtitleSettings | null>(null)
  useEffect(() => {
    let cancelled = false
    getSubtitleSettings()
      .then(s => { if (!cancelled) setSubtitleSettings(s) })
      .catch(() => { if (!cancelled) setSubtitleSettings(null) })
    return () => { cancelled = true }
  }, [])
  // Embedded audio + subtitle tracks discovered via ffprobe. Shared: drives the
  // subtitle auto-pick (in useSubtitles) AND the audio auto-transcode + HEVC
  // backstop, so it stays owned here and is fed to the subtitle hook.
  const [probe, setProbe] = useState<StreamProbe | null>(null)

  // Library entry for this torrent — used for resume seek + saving position
  const [libraryEntryID, setLibraryEntryID] = useState<number | null>(null)
  const [resumePosition, setResumePosition] = useState<number | null>(null)
  const resumeFromTVRef = useRef(false)
  // Where a new <video> starts after an error; 0 when there is nothing to restore.
  const retryPosition = useRef(0)
  // When a saved resume point exists, ask on play whether to continue or restart.
  const [showResumePrompt, setShowResumePrompt] = useState(false)
  const lastResumeSaveRef = useRef(0)
  const bufferRetryRef = useRef(0)

  // Sidebar (file list) open/closed state. Persisted to localStorage.
  const [sidebarOpen, setSidebarOpen] = useState<boolean>(() => {
    // Music mode is album-browsing first — open the track list by default.
    if (audioMode) return true
    const stored = localStorage.getItem('jackui.playerSidebar')
    return stored === null ? true : stored === '1'
  })
  useEffect(() => {
    localStorage.setItem('jackui.playerSidebar', sidebarOpen ? '1' : '0')
  }, [sidebarOpen])
  // Incognito mode: synced with the global toggle in the navbar (localStorage).
  const [incognito, setIncognito] = useIncognito()
  const privatePlayback = useHeldPrivacy(info?.infoHash, openingPrivate)
  // Auth enabled on the server? With auth off the media routes are public.
  const { enabled: authEnabled } = useAuth()

  // serverReady — flips true the moment streamAdd resolves and the streamer has
  // actually loaded the torrent.
  const [serverReady, setServerReady] = useState(false)
  // Access-token refreshes must not change the playing URL.
  const [mediaToken, setMediaToken] = useState('')

  // Frozen snapshot of the diagnostic at the moment onVideoError fired.
  const [lastErrorDiag, setLastErrorDiag] = useState<(Record<string, unknown> & { failure?: PlaybackFailure }) | null>(null)
  // Inline preview for non-playable files (txt/srt/nfo/pdf/jpg/etc).
  const [previewFileIdx, setPreviewFileIdx] = useState<number | null>(null)

  // Transcoding options — any non-null value triggers `/api/stream/transcode` instead of raw stream
  const [transcodeAudio, setTranscodeAudio] = useState<number | null>(null)
  // Phase 8 (multi-audio HLS master): when the master exposes >1 audio rendition,
  // switching is SEAMLESS (hls.audioTrack, no reload) — seamlessAudio holds the
  // chosen index and transcodeAudio (the ?audio=N reload trigger) stays untouched.
  // hlsAudioCount is reported by VideoPlayerElement (hls.js/WebKit). With the backend
  // toggle OFF the master carries ≤1 track → seamless never activates → legacy switch.
  const [hlsAudioCount, setHlsAudioCount] = useState(0)
  const [seamlessAudio, setSeamlessAudio] = useState<number | null>(null)
  // Triggers auto-transcode of incompatible audio at most once per file.
  const audioAutoRef = useRef(false)
  const [forceH264, setForceH264] = useState(false)
  const [burnSubTrack, setBurnSubTrack] = useState<number | null>(null)
  // HEVC auto-fallback: on first <video> error, if a GPU encoder is available, retry via transcode.
  const [transcodeFallbackAttempted, setTranscodeFallbackAttempted] = useState(false)
  // Per-session burn-failure latch (review F1): when the burn transcode errors
  // (400 without libass), the error chain latches this and computeMediaUrls
  // drops the ?burnsub routing — the stream falls back to direct/HLS and the
  // <track> keeps the subtitle unburned, instead of hard-failing playback over
  // a subtitle. Reset on torrent/file switch.
  const [burnFailed, setBurnFailed] = useState(false)
  const [caps, setCaps] = useState<TranscodeCapabilities | null>(null)
  // Torrent-info overlay (opened from the header Info button).
  const [showInfo, setShowInfo] = useState(false)
  const [hashCopied, setHashCopied] = useState(false)
  // Variable playback speed for audiobooks / lectures. Persisted in localStorage.
  const [playbackSpeed, setPlaybackSpeed] = useState<number>(() => {
    const stored = Number.parseFloat(localStorage.getItem('jackui.playbackSpeed') || '1')
    return Number.isFinite(stored) && stored > 0 ? stored : 1
  })
  // File list filter.
  const [fileFilter, setFileFilter] = useState('')
  const [fileTypeFilter, setFileTypeFilter] = useState<FileType>('all')
  // Size sort is shared (persisted) with TorrentContentsModal.
  const [fileSortBySize, setFileSortBySize] = usePersistedState('fileview.sortBySize', false)
  const [fileSizeDesc, setFileSizeDesc] = usePersistedState('fileview.sizeDesc', true)
  const hoverThumb = useHoverThumb()

  // Favorites — auto-mark after 5min of actual playback (currentTime accumulates)
  // Lazy one-time init (the progressStore pattern below): useRef(emptyWatched())
  // would construct — and discard — a fresh accumulator on every render.
  const [watchedRef] = useState(() => ({ current: emptyWatched() })) // accumulated playback time + owning hash
  const lastTickRef = useRef<number>(0)   // last currentTime sample (for delta)
  const AUTO_FAV_THRESHOLD = 5 * 60       // 5 minutes
  // Playback state isolated in an external store so ~4 Hz timeupdate ticks
  // never re-render PlayerModal, PlayerHeader, or FilePickerSidebar.
  const [progressStore] = useState(createPlaybackProgressStore)
  const setCurrentTime = progressStore.setCurrentTime
  const setDuration = progressStore.setDuration
  const setBufferedEnd = progressStore.setBufferedEnd
  const setBufferedRanges = progressStore.setBufferedRanges
  const getBufferedEnd = () => progressStore.getSnapshot().bufferedEnd
  const videoRef = useRef<HTMLVideoElement>(null)
  const audioRef = useRef<HTMLAudioElement | null>(null)
  // Swipe down on the header bar minimizes the player to its PiP card.
  const headerRef = useRef<HTMLDivElement>(null)
  useSwipe(headerRef, { onDown: () => setMinimized(true) }, { enabled: !minimized, threshold: 50 })
  // Minimized → dragging UP on the bar (or tapping it) expands back.
  const miniBarRef = useRef<HTMLDivElement>(null)
  useSwipe(miniBarRef, { onUp: () => setMinimized(false) }, { enabled: minimized, threshold: 40 })
  // Prefetch fire-once flags. Reset whenever the underlying selected file changes.
  const prefetchedNextEpRef = useRef(false)
  const prefetchedPlaylistN1Ref = useRef(false)
  const prefetchedPlaylistN2Ref = useRef(false)
  // Tracks which file indices have already been auto-enqueued for background download.
  const autoDownloadDoneRef = useRef<Set<number>>(new Set())

  // Subtitle cluster (external/embedded/sidecar/custom tracks, OpenSubtitles
  // panel, sync offset). probe stays here (shared) and is fed in via setProbe.
  const subs = useSubtitles({ videoRef, videoError, info, selectedFile, serverReady, result, mediaToken, setProbe, autoFetchEnabled: subtitleSettings?.auto_fetch ?? false })
  const {
    subActive, embeddedSub, customSubURL, localEmbeddedVttURL, sidecarIdx,
    resetSubtitles, resetSubtitlesForFile,
  } = subs

  // Download entry points (📁↓ folder, cache-on-server, local, auto-enqueue).
  const downloads = usePlayerDownloads({ info, result, selectedFile, notifyError })
  const {
    playerDownload, setPlayerDownload, setOverrideCategory,
    classifyingCat, effectiveCategory, enqueueNextDownloadRef, handleClassifyCategory,
  } = downloads

  // Favorites (state, toggle, auto-favorite, folder).
  const favorites = useFavorites(info, result, downloads.overrideCategory)
  const { isFavorite, toggleFavorite } = favorites

  // Fullscreen affordances (button + iPhone-landscape auto-fullscreen).
  const handleRequestFullscreen = useFullscreen(videoRef)

  // Cross-cutting reset when a new result opens. Kept here (all setters in scope)
  // so useStreamSession's main effect just calls it with the warm-hold flag.
  const resetForNewResult = (warmHold: boolean) => {
    // The PlayerProvider reuses this instance across videos, so a stale hover
    // preview from the previous file would otherwise stay pinned. Dismiss it.
    hoverThumb.hide()
    setLoading(true)
    setError('')
    if (!warmHold) {
      setInfo(null)
      setSelectedFile(-1)
      setServerReady(false)
      setCurrentTime(0)
      setDuration(0)
      setBufferedEnd(0)
      setBufferedRanges([])
    }
    setVideoError(false)
    resetSubtitles()
    setLibraryEntryID(null)
    setResumePosition(null)
    lastResumeSaveRef.current = 0
    watchedRef.current = emptyWatched() // result change must not leak A's watch time into B
    lastTickRef.current = 0
    setTranscodeAudio(null)
    setSeamlessAudio(null)
    setHlsAudioCount(0)
    audioAutoRef.current = false
    setForceH264(false)
    setBurnSubTrack(null)
    setTranscodeFallbackAttempted(false)
    setBurnFailed(false)
    prefetchedNextEpRef.current = false
    prefetchedPlaylistN1Ref.current = false
    prefetchedPlaylistN2Ref.current = false
    autoDownloadDoneRef.current.clear()
    bufferRetryRef.current = 0
    setFileFilter('')
    setFileTypeFilter('all')
    // fileSortBySize/fileSizeDesc persist (shared with TorrentContentsModal) —
    // intentionally NOT reset here, so the chosen order carries into the player.
  }

  // Per-file reset when the user switches track/episode within the torrent.
  const [fileGeneration, setFileGeneration] = useState(0)
  const [fileOrigin, setFileOrigin] = useState<{ result: typeof result; passive: boolean }>()
  const resetForFile = (idx: number, automatic = false) => {
    setFileOrigin({ result, passive: automatic })
    if (!audioMode) setMediaToken('')
    setFileGeneration(n => n + 1)
    setForceH264(false)
    setTranscodeFallbackAttempted(false)
    setTranscodeAudio(null)
    audioAutoRef.current = false
    bufferRetryRef.current = 0
    setSelectedFile(idx)
    setVideoError(false)
    setLastErrorDiag(null)
    resetSubtitlesForFile(idx)
    setBurnFailed(false)
    watchedRef.current = emptyWatched()
    lastTickRef.current = 0
    if (resumeFromTVRef.current) {
      resumeFromTVRef.current = false
      setResumePosition(null) // where the TV left the previous episode
    }
    setCurrentTime(0)
    setBufferedEnd(0)
    setBufferedRanges([])
  }

  // Session lifecycle: media-token, streamAdd (+cache preview), Cinema↔Music
  // re-send, 2s poll, viewer lease. handlePlaybackStarted marks iOS "blessed".
  const { handlePlaybackStarted, retrySession, tokenError } = useStreamSession({
    result, privatePlayback: openingPrivate, audioMode, initialFileIndex, fileGeneration, authEnabled, t, info, selectedFile, caps, blessed,
    setLoading, setError, setInfo, setSelectedFile, setServerReady, setMediaToken,
    setSubEnabled, setCaps, setBlessed, resetForNewResult,
  })

  const error = streamError || tokenError

  // iOS: a slow swarm must not let the phone auto-lock before there is a player.
  useScreenWakeLock(isIOS() && loading && !audioMode)

  // Play on a TV: while it lasts, the TV's position is the one that counts.
  const cast = useCast({
    info, selectedFile, videoRef, libraryEntryID, privatePlayback, audioMode, resumePosition,
    getPlayhead: () => retryPosition.current || progressStore.getSnapshot().currentTime,
    onStart: () => setShowResumePrompt(false),
    onReturn: position => {
      resumeFromTVRef.current = position !== null
      setResumePosition(position)
      // The video here failed: trying again goes on from the TV, or from the
      // beginning when the TV reached the end.
      const failedHere = videoError || retryPosition.current > 0
      if (failedHere) retryPosition.current = position ?? 0
      if (position !== null || failedHere) setCurrentTime(position ?? 0)
    },
    subtitle: subs,
  })

  // Resume-position plumbing (library fetch, final persist, seek/autoplay on canplay).
  const { handleVideoCanPlay } = useResumePlayback({
    info, privatePlayback, selectedFile, initialSeek, audioMode, blessed, videoRef,
    libraryEntryID, resumePosition, setLibraryEntryID, setResumePosition, setShowResumePrompt,
    castPositionRef: cast.positionRef,
  })

  // Register on open, before a slow add/probe can invert the user's play order.
  const preference = usePlaybackPreference()
  const mediaKey = result && !audioMode ? [result.infoHash || result.magnetUri || result.link || result.title, fileGeneration].join(':') : ''
  const [copyFailure, setCopyFailure] = useState('')
  const retryCopy = copyFailure === mediaKey && forceH264
  const source = mediaKey && [mediaKey, preference, retryCopy].join(':')
  const automatic = fileOrigin && fileOrigin.result === result ? fileOrigin.passive : passive
  const hls = computeIsTranscoded({ info, selectedFile, preference, transcodeAudio, forceH264, burnSubTrack, probe })
  const intent = usePlaybackIntent(source, authEnabled, hls, videoError, !automatic && !retryCopy)
  const playbackFailed = videoError || intent.blocked
  const keepRetryPosition = useCallback(() => {
    retryPosition.current ||= progressStore.getSnapshot().currentTime
  }, [progressStore])
  const retryHere = () => {
    keepRetryPosition()
    setVideoError(false)
    if (intent.blocked) intent.resume()
  }
  const retryCurrent = () => {
    retrySession()
    retryHere()
  }
  const retryVideo = () => {
    if (isTokenFailure(lastErrorDiag?.failure) || isMediaTokenExpired(mediaToken)) retryCurrent()
    else retryHere()
  }

  // In-torrent queue + transport + audio engine + keyboard/media-session.
  const transport = usePlayerTransport({
    info, selectedFile, privatePlayback, shuffle, repeat, audioMode, minimized, mediaToken, serverReady, playlist, sidebarOpen,
    onAutoAdvance, playbackFailed, sessionFailed: !!error, retryCurrent,
    onPlaylistAdvance, onPlaylistPrevious, onProgress, videoRef, audioRef, handleRequestFullscreen,
    fileFilter, fileTypeFilter, fileSortBySize, fileSizeDesc, resetForFile, setCurrentTime, setDuration,
    chapters: probe?.chapters, playbackSpeed, setPlaybackSpeed,
  })
  const {
    mediaQueue, trackOrder,
    playFile, handleNext, handlePrev, hasNext, hasPrev, handleVideoEnded,
    audioDirectSrc, activeMediaRef, aggregate, handleAudioTimeUpdate,
  } = transport

  // Per-timeupdate work + playback-speed / auto-download / art / scroll effects.
  const { handleTimeUpdate } = usePlaybackProgress({
    castPositionRef: cast.positionRef,
    videoRef, info, selectedFile, privatePlayback, serverReady, sidebarOpen, playbackSpeed,
    mediaQueueNextIdx: mediaQueue.nextIdx, isFavorite, autoFavThreshold: AUTO_FAV_THRESHOLD,
    libraryEntryID, selectedFileRef, watchedRef, lastTickRef, lastResumeSaveRef,
    prefetchedNextEpRef, prefetchedPlaylistN1Ref, prefetchedPlaylistN2Ref, autoDownloadDoneRef,
    enqueueNextDownloadRef, onProgress, onPrefetchNextPlaylist, onPrefetchNextNextPlaylist,
    setCurrentTime, setDuration, setBufferedEnd, setBufferedRanges, onAutoFavorite: favorites.autoFavorite,
  })

  const keepPosition = useCallback(() => savePlayhead(videoRef.current, setCurrentTime), [setCurrentTime])
  useCopyFallback(intent.status, mediaKey, keepPosition, setCopyFailure, setForceH264)
  const lastMedia = useRef(mediaKey)
  useEffect(() => {
    setVideoError(false)
    if (lastMedia.current === mediaKey) keepRetryPosition()
    else retryPosition.current = 0
    lastMedia.current = mediaKey
  }, [source, mediaKey, keepRetryPosition])
  const videoUrls = computeMediaUrls({ preference, info, selectedFile, serverReady, mediaToken, transcodeAudio, forceH264, burnSubTrack, subActive, sidecarIdx, embeddedSub, customSubURL, localEmbeddedVttURL, autoSub: subs.autoSub, burnDefault: subtitleSettings?.burn_default === true, burnFailed, caps, authEnabled, probe, playbackID: intent.id })
  if (source && videoUrls.isTranscoded && !videoUrls.burnSubFileId && (!intent.id || intent.blocked)) videoUrls.streamURL = ''
  const { streamURL, isTranscoded, burnSubFileId } = videoUrls
  const latestURL = useRef(streamURL)
  latestURL.current = streamURL
  const renewToken = useTokenRenewal(mediaToken, setMediaToken, { mediaKey, url: streamURL, videoRef, retryPosition, progressStore })
  const encoderLabel = intent.encoder || videoUrls.encoderLabel

  // Phase 8: unified audio selection. When the master exposes >1 rendition, the switch
  // is seamless (seamlessAudio, via hls.audioTrack — without touching transcodeAudio,
  // hence no streamURL reload); otherwise it falls back to legacy (setTranscodeAudio → ?audio=N).
  const seamlessAudioOn = seamlessAudioAvailable(hlsAudioCount)
  const activeAudioIndex = seamlessAudioOn ? seamlessAudio : transcodeAudio
  const selectAudio = (idx: number | null) => {
    if (seamlessAudioOn) setSeamlessAudio(idx)
    else setTranscodeAudio(idx)
  }

  // HEVC/unsupported-codec handling (audio auto-transcode, onError fallback
  // chain, Safari silent-failure backstop). Called AFTER computeMediaUrls so it
  // sees the resolved streamURL/isTranscoded.
  const { videoDiagnostic, handleVideoError } = useVideoFallback({
    preference, playbackBlocked: intent.blocked,
    videoRef, info, probe, selectedFile, audioMode, getBufferedEnd, streamURL, isTranscoded,
    transcodeAudio, forceH264, burnSubTrack, transcodeFallbackAttempted, videoError,
    burnRoutingActive: burnSubFileId !== null, setBurnFailed, caps,
    audioAutoRef, bufferRetryRef,
    setTranscodeAudio, setForceH264, setTranscodeFallbackAttempted,
    setVideoError, setLastErrorDiag,
  })

  // Apply a changed initialFileIndex when the player is ALREADY open for the
  // same torrent (e.g. the user picks a different file in the contents modal).
  useEffect(() => {
    if (initialFileIndex === undefined || initialFileIndex < 0) return
    if (!info || initialFileIndex >= info.files.length) return
    if (initialFileIndex === selectedFile) return
    resetForFile(initialFileIndex, passive)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [initialFileIndex])

  // Mirror the playing file up to the provider (keeps ?f= in sync).
  useEffect(() => {
    if (selectedFile >= 0) onFileSelected?.(selectedFile)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedFile])

  // "No video file": informational notice — disappears on its own after a few seconds.
  const [showNoVideoBanner, setShowNoVideoBanner] = useState(true)
  useEffect(() => {
    if (!info || info.files.some(f => f.isVideo)) return // has video → never shows
    setShowNoVideoBanner(true)
    const t = setTimeout(() => setShowNoVideoBanner(false), 8000)
    return () => clearTimeout(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [info?.infoHash])

  if (!result) return null

  const videoFiles = info?.files.filter(f => f.isVideo) || []
  const currentFile = selectedFile >= 0 ? info?.files[selectedFile] : null
  const currentEp = currentFile ? parseEpisodeTag(currentFile.path) : null
  // disableNativeAutoplay: blocks non-gesture autoplay ONLY until the user starts
  // playback (blessed). The <video> on iOS suffers the same block as audio.
  const disableNativeAutoplay = isIOS() && !blessed

  const handlePlaybackFailure = async (failure: PlaybackFailure) => {
    keepPosition()
    const diag = { ...videoDiagnostic(), failure }
    const failedSource = latestURL.current
    if (await renewToken(failure) || latestURL.current !== failedSource) return
    if (failure.preventive && !videoRef.current?.error) return
    keepRetryPosition()
    setLastErrorDiag(diag)
    setVideoError(true)
  }

  const blockedMessage = () => {
    if (intent.status === 'unavailable') return t('player.controlUnavailable')
    if (intent.status === 'busy') return t('player.capacityBusy')
    return t('player.replaced')
  }
  const renderVideoError = () => intent.blocked ? (
    <div role="status" className="absolute inset-0 flex flex-col items-center justify-center gap-3 bg-black/85 text-white p-6 text-center">
      <p>{blockedMessage()}</p>
      <button className="rounded-lg bg-green-700 px-4 py-2" onClick={retryHere}>{t('player.resumeHere')}</button>
    </div>
  ) : (
    <VideoErrorOverlay
      info={info}
      selectedFile={selectedFile}
      lastErrorDiag={lastErrorDiag}
      videoDiagnostic={videoDiagnostic}
      onRetry={retryVideo}
    />
  )

  return (
    <div ref={shellRef} data-mini-player={minimized || undefined} {...shellProps({ minimized, audioMode, fullViewport, onHome, onClose, setMinimized, ariaLabel: info?.name || result.title })}>
      <div className={minimizedOrFullClass(minimized, audioMode, fullViewport)}>
        {/* Minimized (PiP) control strip — renderPlayerHeader returns null when
            minimized. This bar restores the expand + close affordances. */}
        {minimized && (
          <div ref={miniBarRef} className="flex flex-col flex-shrink-0 bg-surface/80 border-b border-default touch-pan-y" title={t('player.modal.dragUpToExpand')}>
            <div className="mx-auto mt-1 h-1 w-8 rounded-full bg-gray-600" aria-hidden />
            <div className="flex items-center justify-between gap-2 px-2 py-1">
              <span className="text-[11px] text-text-primary truncate min-w-0 px-1" title={info?.name || result.title}>{info?.name || result.title}</span>
              <div className="flex items-center gap-0.5 flex-shrink-0">
                <button onClick={(e) => { e.stopPropagation(); setMinimized(false) }} title={t('player.modal.expand')} className="p-1 rounded text-text-secondary hover:text-text-primary hover:bg-surface-tertiary/60"><Maximize2 className="w-4 h-4" /></button>
                <button onClick={(e) => { e.stopPropagation(); onClose() }} title={t('player.modal.close')} className="p-1 rounded text-text-secondary hover:text-text-primary hover:bg-surface-tertiary/60"><X className="w-4 h-4" /></button>
              </div>
            </div>
          </div>
        )}
        {renderPlayerHeader({ playbackMode: intent.mode, probe, minimized, info, result, isTranscoded, caps, encoderLabel, isFavorite, toggleFavorite, incognito, setIncognito, setMinimized, onClose, onShowInfo: () => setShowInfo(true), headerRef, fullViewport, onHome, t,
          onOpenNewTab: () => popOutToNewTab({ hash: info?.infoHash || result.infoHash, result, fileIndex: selectedFile, media: (audioMode ? audioRef.current : null) ?? videoRef.current }) })}
        {!minimized && showInfo && info && renderTorrentInfoModal({
          info, result, isTranscoded, encoderLabel,
          onClose: () => setShowInfo(false),
          onCopyHash: () => { if (info.infoHash) { navigator.clipboard?.writeText(info.infoHash); setHashCopied(true); globalThis.setTimeout(() => setHashCopied(false), 2000) } },
          hashCopied,
          effectiveCategory,
          setOverrideCategory,
          handleClassifyCategory,
          classifyingCat,
          favoriteFolder: <FavoriteFolderPicker favorites={favorites} />,
          t,
        })}
        {/* Top playlist bar is hidden in audio mode (controls duplicated below). */}
        {playlist && !audioMode && renderPlaylistBar(playlist, { onPrev: onPlaylistPrevious, onToggleShuffle, shuffle, onCycleRepeat, repeat, onNext: onPlaylistAdvance }, t)}

        {/* Content. min-h-0 + flex-1 lets the active-stream block manage its own scroll. */}
        <div className="flex flex-col flex-1 min-h-0 overflow-hidden">
          {/* Big loading: only when we have NOTHING — no cache hit AND streamAdd pending. */}
          {loading && !info && (
            <div className="flex flex-col items-center justify-center py-16 text-text-secondary">
              <Loader2 className="w-10 h-10 animate-spin mb-4 text-green-500" />
              <p className="font-medium">{t('player.overlays.connectingSwarm')}</p>
              <p className="text-xs text-text-muted mt-2">{t('player.modal.firstTimePeers')}</p>
            </div>
          )}
          {/* Slim inline indicator: cached file list visible, swarm still warming up. */}
          {loading && info && !serverReady && (
            <div className="px-4 py-1.5 text-xs text-blue-700 dark:text-blue-300 bg-blue-500/10 border-b border-blue-500/30 flex items-center gap-2 flex-shrink-0">
              <Loader2 className="w-3 h-3 animate-spin" />
              {t('player.modal.cachedMetaConnecting')}
            </div>
          )}

          {/* Error state */}
          {error && <SessionError streamError={streamError} tokenError={tokenError} onRetry={retrySession} />}

          {/* Active stream */}
          {info && (
            <ActiveStreamView
              cast={cast}
              subs={subs}
              videoUrls={videoUrls}
              downloads={downloads}
              trackOrder={trackOrder}
              aggregate={aggregate}
              hoverThumb={hoverThumb}
              info={info}
              selectedFile={selectedFile}
              playlist={playlist}
              minimized={minimized}
              sidebarOpen={sidebarOpen}
              audioMode={audioMode}
              videoRef={videoRef}
              audioRef={audioRef}
              selectedFileRef={selectedFileRef}
              activeMediaRef={activeMediaRef}
              mediaToken={mediaToken}
              serverReady={serverReady}
              videoError={playbackFailed}
              sessionFailed={!!error}
              progressStore={progressStore}
              disableNativeAutoplay={disableNativeAutoplay}
              showResumePrompt={showResumePrompt}
              resumePosition={resumePosition}
              transcodeFallbackAttempted={transcodeFallbackAttempted}
              probe={probe}
              subEnabled={subEnabled}
              playbackSpeed={playbackSpeed}
              currentFile={currentFile}
              currentEp={currentEp}
              videoFiles={videoFiles}
              mediaFileIndices={mediaQueue.indices}
              mediaCursor={mediaQueue.cursor}
              fileFilter={fileFilter}
              fileTypeFilter={fileTypeFilter}
              fileSortBySize={fileSortBySize}
              fileSizeDesc={fileSizeDesc}
              activeAudioIndex={activeAudioIndex}
              selectAudio={selectAudio}
              seamlessAudioOn={seamlessAudioOn}
              seamlessAudioIndex={seamlessAudio}
              onHlsAudioCount={setHlsAudioCount}
              forceH264={forceH264}
              burnSubTrack={burnSubTrack}
              shuffle={shuffle}
              repeat={repeat}
              audioDirectSrc={audioDirectSrc}
              setShowResumePrompt={setShowResumePrompt}
              setResumePosition={setResumePosition}
              setVideoError={setVideoError}
              setPlaybackSpeed={setPlaybackSpeed}
              setForceH264={setForceH264}
              setBurnSubTrack={setBurnSubTrack}
              setFileFilter={setFileFilter}
              setFileTypeFilter={setFileTypeFilter}
              setFileSortBySize={setFileSortBySize}
              setFileSizeDesc={setFileSizeDesc}
              setSidebarOpen={setSidebarOpen}
              setPreviewFileIdx={setPreviewFileIdx}
              renderVideoError={renderVideoError}
              videoDiagnostic={videoDiagnostic}
              onVideoError={() => {
                keepPosition()
                if (isTranscoded && videoRef.current?.error?.code === 3 && streamURL.includes('smart=1')) setCopyFailure(mediaKey)
                handleVideoError()
              }}
              onPlaybackFailure={handlePlaybackFailure}
              onTimeUpdate={handleTimeUpdate}
              onVideoEnded={handleVideoEnded}
              onVideoCanPlay={() => {
                if (retryPosition.current > 0 && videoRef.current) {
                  videoRef.current.currentTime = retryPosition.current
                  retryPosition.current = 0
                }
                handleVideoCanPlay()
              }}
              onPlaybackStarted={handlePlaybackStarted}
              onAudioTimeUpdate={handleAudioTimeUpdate}
              handlePrev={handlePrev}
              handleNext={handleNext}
              hasPrev={hasPrev}
              hasNext={hasNext}
              handleRequestFullscreen={handleRequestFullscreen}
              playFile={playFile}
              onToggleShuffle={onToggleShuffle}
              onCycleRepeat={onCycleRepeat}
              onPlaylistJump={onPlaylistJump}
            />
          )}

          {/* No video files in torrent — auto-dismisses after a few seconds. */}
          {!audioMode && info && videoFiles.length === 0 && showNoVideoBanner && (
            <div className="m-5 p-4 bg-yellow-500/10 border border-yellow-500/30 rounded-xl transition-opacity">
              <p className="flex items-center gap-2 text-yellow-400 font-medium">
                <AlertCircle className="w-4 h-4" />
                {t('player.modal.noVideoFile')}
              </p>
              <p className="text-xs text-text-muted mt-2">
                {t('player.modal.noVideoDetail', { count: info.files.length })}
              </p>
            </div>
          )}
        </div>
      </div>
      {/* Inline preview overlay for non-playable companion files. Rendered
          outside the main modal box so its z-index can sit ABOVE the player. */}
      {previewFileIdx !== null && info?.files[previewFileIdx] && (() => {
        // Sibling images of the same torrent become prev/next navigation.
        const imageFiles = info.files.filter(f => detectViewerKind(f.path) === 'image')
        const imageStart = Math.max(0, imageFiles.findIndex(f => f.index === previewFileIdx))
        return (
          <Suspense fallback={null}>
            <FilePreviewModal
              infoHash={info.infoHash}
              fileIdx={previewFileIdx}
              filePath={info.files[previewFileIdx].path}
              fileSize={info.files[previewFileIdx].size}
              imageItems={imageFiles.map(f => ({ label: f.path, url: previewRawURL(info.infoHash, f.index) }))}
              imageStart={imageStart}
              onClose={() => setPreviewFileIdx(null)}
            />
          </Suspense>
        )
      })()}
      {/* Nested download modal (📁↓ per file / "cache on server"). The
          propagation barrier keeps Escape/outside-click from bubbling to the shell. */}
      {playerDownload && (
        <div
          onClick={e => e.stopPropagation()}
          onKeyDown={e => e.stopPropagation()}
          role="presentation"
        >
          <Suspense fallback={null}>
            <DownloadModal
              result={playerDownload.result}
              initialFileIndices={playerDownload.indices}
              nested
              onClose={() => setPlayerDownload(null)}
            />
          </Suspense>
        </div>
      )}
      {hoverThumb.popover}
    </div>
  )
}
