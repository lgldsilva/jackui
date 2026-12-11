package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch

/**
 * The player's brain, free of Android: probe with this TV's caps → direct play
 * or HLS, audio/subtitle choices (persisted per file), viewer lease, progress
 * heartbeats, and recovery (decoder failure → HLS fallback once, network →
 * bounded reloads, 401 → renew and reload once). The media player ([PlaybackSession]
 * consumer) only reports samples and errors back.
 *
 * [scope] dies with the screen; [background] outlives it so the last progress
 * save and the lease release still go out after Back.
 */
@Suppress("TooManyFunctions") // ~350 lines: one state machine; helpers in PlaybackPreparer, Heartbeat, TrackRouting
class PlayerController(
    private val repo: PlayerRepository,
    private val scope: CoroutineScope,
    private val background: CoroutineScope,
    val request: PlayRequest,
    private val caps: DeviceCapabilitiesProvider,
    private val prefs: TrackPreferences,
    /** `?langs=` for OpenSubtitles, e.g. `pt-BR,pt,en`. */
    private val languages: String,
    private val config: PlayerConfig = PlayerConfig(),
    clock: () -> Long = System::currentTimeMillis,
    newPlaybackId: () -> String = PlaybackIdGenerator::next,
    /** Where the platform caps are read (`MediaCodecList` enumeration is too slow for Main). */
    private val capsDispatcher: CoroutineDispatcher = Dispatchers.Default,
) {
    private val _state = MutableStateFlow<PlayerState>(PlayerState.Preparing)
    val state: StateFlow<PlayerState> = _state.asStateFlow()

    /** `?playback=` for the lease and the HLS session key: one per player instance. */
    val playbackId: String = newPlaybackId()
    private val progress =
        ProgressTracker(
            config.progressIntervalMs,
            config.minProgressDeltaSec,
            clock,
        ).also { it.seed(request.startSeconds) }
    private val preparer = PlaybackPreparer(repo, caps, config, capsDispatcher)
    private lateinit var urls: PlaybackUrls
    private lateinit var device: DeviceCapabilities
    private var generation = 0
    private var fellBackToHls = false
    private var reloads = 0
    private var authReloads = 0
    private var nativeAudioGroups = 0
    private var closed = false

    private var lastActive: PlayerState.Active? = null
    private var startJob: Job? = null
    private var reloadJob: Job? = null
    private var leaseJob: Job? = null
    private val heartbeat = Heartbeat(progress, background) { pos, dur -> repo.saveProgress(request.infoHash, request.fileIndex, pos, dur) }
    private val subtitleLoader = SubtitleLoader(scope, repo::subtitleText, ::onSubtitleLoaded)

    fun start() {
        if (closed || startJob?.isActive == true) return
        _state.value = PlayerState.Preparing
        startJob = scope.launch { prepare() }
    }

    private suspend fun prepare() {
        val prepared = attempt { preparer.load(request) }.getOrElse { return fail(it) }
        urls = prepared.urls
        device = prepared.device
        val p = prepared.probe
        progress.fallbackDuration(p.durationSec)
        // On the app scope: close() waits for it, so the DELETE can never overtake the POST.
        if (leaseJob == null) leaseJob = background.launch { attempt { repo.openViewer(request.infoHash, playbackId) } }
        val subtitles = TrackMenu.embedded(p, urls) + TrackMenu.sidecars(prepared.sidecars, urls)
        val audio = TrackMenu.audio(p)
        val selectedAudio = TrackMenu.initialAudio(audio, prefs.audio(request))
        var decision = PlaybackPlanner.decide(p, device)
        if (decision.mode == PlayMode.DIRECT && selectedAudio != null &&
            !PlaybackPlanner.audioPlayable(selectedAudio.track.codec, device)
        ) {
            decision = PlaybackDecision(PlayMode.HLS, "acodec=${selectedAudio.track.codec}")
        }
        val tracks =
            TracksState(
                audio = audio,
                selectedAudio = selectedAudio,
                subtitles = subtitles,
                selectedSubtitle = TrackMenu.initialSubtitle(subtitles, prefs.subtitle(request)),
                embeddedTextCount = p.subtitles.size,
            )
        val start = PlayerState.Active(PlaybackSession(0, decision.mode, decision.reason, "", 0, null), tracks, p.durationSec)
        publish(sessionFor(start, decision.mode, decision.reason))
    }

    /** A position sample from the media player (call ~1×/s); ignored until a source is loaded. */
    fun onProgress(
        positionMs: Long,
        durationMs: Long,
        playing: Boolean,
    ) {
        if (closed || _state.value !is PlayerState.Active) return
        val before = progress.positionSec
        val due = progress.sample(positionMs, durationMs, playing)
        if (playing && progress.positionSec > before) {
            reloads = 0
            authReloads = 0
        }
        if (due && heartbeat.idle) save()
    }

    /** Paused (or the app went to background): save now. */
    fun onPaused() {
        if (!closed && progress.pending() && heartbeat.idle) save()
    }

    fun onEnded() {
        if (closed) return
        progress.ended()
        if (progress.pending() && heartbeat.idle) save()
    }

    private fun save() = heartbeat.save(progress.take())

    /** Audio groups the media player exposes for the current source; re-routes the chosen track onto them. */
    fun onTracksAvailable(audioGroups: Int) {
        nativeAudioGroups = audioGroups
        val active = _state.value as? PlayerState.Active ?: return
        val routed = AudioRouting.native(active.session.mode, audioGroups, active.tracks)
        if (routed != active.tracks) publish(active.copy(tracks = routed))
    }

    fun onError(failure: PlaybackFailure) {
        val active = _state.value as? PlayerState.Active ?: return
        if (closed || reloadJob?.isActive == true) return
        val subtitle = active.session.subtitle
        when {
            // A side-loaded subtitle Media3 can't parse surfaces as a decoder error: drop it before transcoding.
            failure == PlaybackFailure.DECODER && subtitle != null -> {
                dropBrokenSubtitle(active, subtitle)
            }

            failure == PlaybackFailure.DECODER && active.session.mode == PlayMode.DIRECT && !fellBackToHls -> {
                fellBackToHls = true
                reload(PlayMode.HLS, FALLBACK)
            }

            failure == PlaybackFailure.AUTH && authReloads < 1 -> {
                authReloads++
                reloadJob =
                    scope.launch {
                        attempt { repo.dropAccessToken() }
                        reload()
                    }
            }

            failure == PlaybackFailure.NETWORK && reloads < config.maxReloads -> {
                reloads++
                reloadJob =
                    scope.launch {
                        delay(config.retryDelayMs * reloads)
                        reload()
                    }
            }

            else -> {
                _state.value = PlayerState.Failed(failureError(failure))
            }
        }
    }

    /** From the error screen: probe again if it never worked, else reload where it stopped. */
    fun retry() {
        if (closed) return
        reloads = 0
        authReloads = 0
        reloadJob?.cancel()
        if (lastActive == null) start() else reload()
    }

    /** A new media player took over (e.g. the screen was recreated): reload the current source where it stopped. */
    fun resync() {
        if (!closed && _state.value is PlayerState.Active) reloadOrDefer()
    }

    fun selectAudio(option: AudioOption) {
        val active = _state.value as? PlayerState.Active ?: return
        if (closed) return
        background.launch { attempt { prefs.saveAudio(request, option.id) } }
        val mode = active.session.mode
        val tracks = active.tracks.copy(selectedAudio = option)
        when {
            mode == PlayMode.DIRECT && !PlaybackPlanner.audioPlayable(option.track.codec, device) -> {
                publish(active.copy(tracks = tracks))
                reloadJob?.cancel()
                reload(PlayMode.HLS, "acodec=${option.track.codec}")
            }

            AudioRouting.switchesNatively(mode, nativeAudioGroups) -> {
                publish(active.copy(tracks = AudioRouting.native(mode, nativeAudioGroups, tracks)))
            }

            else -> {
                publish(active.copy(tracks = tracks))
                reloadOrDefer()
            }
        }
    }

    /** null = off. Embedded text on direct play switches in place; side-loaded ones are fetched first, then re-prepared. */
    fun selectSubtitle(option: SubtitleOption?) {
        val active = _state.value as? PlayerState.Active ?: return
        val retrying = active.tracks.subtitleStatus == SubtitleStatus.FAILED
        if (closed || (option == active.tracks.selectedSubtitle && !retrying)) return
        background.launch { attempt { prefs.saveSubtitle(request, option?.id ?: TrackMenu.OFF) } }
        subtitleLoader.forgetFailure(option)
        val route = TrackMenu.route(option, active.session.mode)
        val ready = subtitleLoader.ready(route.sideLoad)
        val tracks =
            active.tracks.copy(
                selectedSubtitle = option,
                nativeTextOrdinal = route.nativeOrdinal,
                subtitleStatus = subtitleLoader.status(route.sideLoad),
            )
        publish(active.copy(tracks = tracks))
        if (ready != active.session.subtitle) reloadOrDefer()
    }

    private fun dropBrokenSubtitle(
        active: PlayerState.Active,
        subtitle: SubtitleOption,
    ) {
        subtitleLoader.markFailed(subtitle)
        background.launch { attempt { prefs.saveSubtitle(request, TrackMenu.OFF) } }
        publish(active.copy(tracks = active.tracks.copy(subtitleStatus = SubtitleStatus.FAILED)))
        reload()
    }

    private fun onSubtitleLoaded(
        option: SubtitleOption,
        ok: Boolean,
    ) {
        val active = _state.value as? PlayerState.Active ?: return
        if (closed || active.tracks.selectedSubtitle?.id != option.id) return
        if (ok) {
            reloadOrDefer()
        } else {
            publish(active.copy(tracks = active.tracks.copy(subtitleStatus = SubtitleStatus.FAILED)))
        }
    }

    /** OpenSubtitles lookup (by file hash, then title) — adds its results to the subtitle list. */
    fun searchOnline() {
        val active = _state.value as? PlayerState.Active ?: return
        if (closed || active.tracks.online == OnlineSearch.LOADING) return
        updateTracks { it.copy(online = OnlineSearch.LOADING) }
        scope.launch {
            val found = attempt { TrackMenu.online(repo.onlineSubtitles(request.infoHash, request.fileIndex, languages), urls) }
            updateTracks { t ->
                found.fold({ list ->
                    val known = t.subtitles.map { it.id }.toSet()
                    val fresh = list.filter { it.id !in known }
                    t.copy(subtitles = t.subtitles + fresh, online = if (list.isEmpty()) OnlineSearch.EMPTY else OnlineSearch.DONE)
                }, { t.copy(online = OnlineSearch.FAILED) })
            }
        }
    }

    /** Where playback is now (e.g. to keep a saved page's resume point current). */
    fun snapshot(): PlaybackResult = PlaybackResult(request.infoHash, request.fileIndex, progress.positionSec, progress.durationSec)

    /**
     * The screen is leaving: stop everything, then (outliving the screen) save
     * the final position and release the viewer lease. Idempotent.
     */
    fun close(): PlaybackResult {
        val result = snapshot()
        if (closed) return result
        closed = true
        startJob?.cancel()
        reloadJob?.cancel()
        val lease = leaseJob
        background.launch {
            heartbeat.flush()
            if (lease != null) {
                lease.join()
                attempt { repo.closeViewer(request.infoHash, playbackId) }
            }
        }
        return result
    }

    /** A reload already scheduled (network/401 recovery) will pick the latest choices up: don't drop it. */
    private fun reloadOrDefer() {
        if (reloadJob?.isActive != true) reload()
    }

    /** Re-prepares the CURRENT state (read now, never a snapshot taken before a delay) in [mode]. */
    private fun reload(
        mode: PlayMode? = null,
        reason: String? = null,
    ) {
        val from = (_state.value as? PlayerState.Active) ?: lastActive ?: return
        val m = mode ?: from.session.mode
        publish(sessionFor(from, m, if (mode == null) from.session.reason else reason))
    }

    /** A new generation of [from] in [mode] at the current position, with audio/subtitle routed for that mode. */
    private fun sessionFor(
        from: PlayerState.Active,
        mode: PlayMode,
        reason: String?,
    ): PlayerState.Active {
        // Another kind of source: its audio groups are unknown until the player lists them.
        if (generation == 0 || mode != from.session.mode) nativeAudioGroups = 0
        val audio = from.tracks.selectedAudio
        val route = TrackMenu.route(from.tracks.selectedSubtitle, mode)
        val url = if (mode == PlayMode.DIRECT) urls.direct() else urls.hls(audio?.track?.index, playbackId)
        val subtitle = subtitleLoader.ready(route.sideLoad)
        val session = PlaybackSession(++generation, mode, reason, url, toMs(progress.positionSec), subtitle)
        val tracks =
            AudioRouting.native(mode, nativeAudioGroups, from.tracks).copy(
                nativeTextOrdinal = route.nativeOrdinal,
                subtitleStatus = subtitleLoader.status(route.sideLoad),
            )
        return from.copy(session = session, tracks = tracks)
    }

    private fun fail(error: Throwable) {
        _state.value = PlayerState.Failed(error)
    }

    /** Every Active goes through here, so retry() from Failed can reload the last good source. */
    private fun publish(active: PlayerState.Active) {
        lastActive = active
        _state.value = active
    }

    /** Applies to the screen, or (while Failed) to the state retry() will restore. */
    private fun updateTracks(change: (TracksState) -> TracksState) {
        when (val current = _state.value) {
            is PlayerState.Active -> publish(current.copy(tracks = change(current.tracks)))
            else -> lastActive = lastActive?.let { it.copy(tracks = change(it.tracks)) }
        }
    }

    private fun failureError(failure: PlaybackFailure): Throwable =
        if (failure == PlaybackFailure.AUTH) ApiException.Unauthorized() else PlaybackException(failure)

    @Suppress("TooGenericExceptionCaught") // network + storage failures become screen state
    private suspend fun <T> attempt(block: suspend () -> T): Result<T> =
        try {
            Result.success(block())
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Result.failure(e)
        }

    private fun toMs(seconds: Double): Long = (seconds.coerceAtLeast(0.0) * MS).toLong()

    private companion object {
        const val FALLBACK = "fallback"
        const val MS = 1000.0
    }
}
