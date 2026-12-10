package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.SidecarSubtitle
import io.github.lgldsilva.jackui.tv.core.api.StreamProbe
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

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
@Suppress("TooManyFunctions") // one entry point per player event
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
    private val progress = ProgressTracker(config.progressIntervalMs, config.minProgressDeltaSec, clock)
    private lateinit var urls: PlaybackUrls
    private var leaseRequested = false
    private var fellBackToHls = false
    private var reloads = 0
    private var authReloads = 0
    private var nativeAudioGroups = 0
    private var closed = false
    private var lastActive: PlayerState.Active? = null
    private var startJob: Job? = null
    private var saveJob: Job? = null
    private var reloadJob: Job? = null

    fun start() {
        if (closed || startJob?.isActive == true) return
        _state.value = PlayerState.Preparing
        startJob = scope.launch { prepare() }
    }

    private suspend fun prepare() {
        val result =
            attempt {
                val server = repo.server()
                val u = PlaybackUrls(server, request.infoHash, request.fileIndex)
                val device = withContext(capsDispatcher) { caps.capabilities() }
                coroutineScope {
                    val sidecars = async { attempt { repo.sidecars(request.infoHash, request.fileIndex) }.getOrDefault(emptyList()) }
                    val p = probeWithRetry(device.query())
                    Prepared(u, device, p, sidecars.await())
                }
            }
        val (u, device, p, sidecars) =
            result.getOrElse {
                _state.value = PlayerState.Failed(it)
                return
            }
        urls = u
        progress.fallbackDuration(p.durationSec)
        // prepare() only re-runs after a failed probe, i.e. before the lease was ever requested.
        leaseRequested = true
        attempt { repo.openViewer(request.infoHash, playbackId) }
        val decision = PlaybackPlanner.decide(p, device)
        val audio = TrackMenu.audio(p)
        val subtitles = TrackMenu.embedded(p, u) + TrackMenu.sidecars(sidecars, u)
        val selectedAudio = TrackMenu.initialAudio(audio, prefs.audio(request))
        val selectedSub = TrackMenu.initialSubtitle(subtitles, prefs.subtitle(request))
        val start = if (progress.positionSec > 0) progress.positionSec else request.startSeconds
        val tracks =
            TracksState(
                audio = audio,
                selectedAudio = selectedAudio,
                nativeAudioOrdinal = selectedAudio?.ordinal?.takeIf { decision.mode == PlayMode.DIRECT },
                subtitles = subtitles,
                selectedSubtitle = selectedSub,
            )
        val session = newSession(1, decision.mode, decision.reason, toMs(start), selectedSub, selectedAudio)
        publish(PlayerState.Active(session, tracks, p.durationSec))
    }

    private data class Prepared(
        val urls: PlaybackUrls,
        val device: DeviceCapabilities,
        val probe: StreamProbe,
        val sidecars: List<SidecarSubtitle>,
    )

    private suspend fun probeWithRetry(capsQuery: String): StreamProbe {
        var attemptNo = 1
        while (true) {
            try {
                return repo.probe(request.infoHash, request.fileIndex, capsQuery)
            } catch (e: ApiException) {
                if (!e.transient || attemptNo >= config.probeAttempts) throw e
                delay(config.retryDelayMs * attemptNo)
                attemptNo++
            }
        }
    }

    /** A position sample from the media player (call ~1×/s). */
    fun onProgress(
        positionMs: Long,
        durationMs: Long,
        playing: Boolean,
    ) {
        if (closed) return
        val before = progress.positionSec
        val due = progress.sample(positionMs, durationMs, playing)
        if (playing && progress.positionSec > before) {
            reloads = 0
            authReloads = 0
        }
        if (due) save()
    }

    /** Paused (or the app went to background): save now. */
    fun onPaused() {
        if (!closed && progress.pending()) save()
    }

    fun onEnded() {
        if (closed) return
        progress.ended()
        if (progress.pending()) save()
    }

    private fun save() {
        if (saveJob?.isActive == true) return
        val (pos, dur) = progress.take()
        saveJob =
            scope.launch {
                attempt { repo.saveProgress(request.infoHash, request.fileIndex, pos, dur) }.onFailure { progress.failed() }
            }
    }

    /** How many audio groups the media player exposes (HLS renditions are switched without a reload). */
    fun onTracksAvailable(audioGroups: Int) {
        nativeAudioGroups = audioGroups
    }

    fun onError(failure: PlaybackFailure) {
        val active = _state.value as? PlayerState.Active ?: return
        if (closed || reloadJob?.isActive == true) return
        val direct = active.session.mode == PlayMode.DIRECT
        when {
            (failure == PlaybackFailure.DECODER || failure == PlaybackFailure.OTHER) && direct && !fellBackToHls -> {
                fellBackToHls = true
                reload(active, PlayMode.HLS, FALLBACK)
            }

            failure == PlaybackFailure.AUTH && authReloads < 1 -> {
                authReloads++
                reloadJob =
                    scope.launch {
                        attempt { repo.dropAccessToken() }
                        reload(active, active.session.mode, active.session.reason)
                    }
            }

            failure == PlaybackFailure.NETWORK && reloads < config.maxReloads -> {
                reloads++
                reloadJob =
                    scope.launch {
                        delay(config.retryDelayMs * reloads)
                        reload(active, active.session.mode, active.session.reason)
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
        val last = lastActive ?: return start()
        reload(last, last.session.mode, last.session.reason)
    }

    fun selectAudio(option: AudioOption) {
        val active = _state.value as? PlayerState.Active ?: return
        if (closed) return
        background.launch { attempt { prefs.saveAudio(request, option.id) } }
        val nativeSwitch =
            active.session.mode == PlayMode.DIRECT ||
                (nativeAudioGroups >= 2 && nativeAudioGroups == active.tracks.audio.size)
        val tracks = active.tracks.copy(selectedAudio = option, nativeAudioOrdinal = option.ordinal.takeIf { nativeSwitch })
        if (nativeSwitch) {
            publish(active.copy(tracks = tracks))
        } else {
            reload(active.copy(tracks = tracks), PlayMode.HLS, active.session.reason)
        }
    }

    /** null = subtitles off. Side-loaded subtitles need a re-prepare at the current position. */
    fun selectSubtitle(option: SubtitleOption?) {
        val active = _state.value as? PlayerState.Active ?: return
        if (closed || option == active.tracks.selectedSubtitle) return
        background.launch { attempt { prefs.saveSubtitle(request, option?.id ?: TrackMenu.OFF) } }
        reload(active.copy(tracks = active.tracks.copy(selectedSubtitle = option)), active.session.mode, active.session.reason)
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

    /**
     * The screen is leaving: stop everything, then (outliving the screen) save
     * the final position and release the viewer lease. Idempotent.
     */
    fun close(): PlaybackResult {
        val result = PlaybackResult(request.infoHash, request.fileIndex, progress.positionSec, progress.durationSec)
        if (closed) return result
        closed = true
        startJob?.cancel()
        reloadJob?.cancel()
        val finalSave = if (progress.pending()) progress.take() else null
        val lease = leaseRequested
        background.launch {
            finalSave?.let { (pos, dur) -> attempt { repo.saveProgress(request.infoHash, request.fileIndex, pos, dur) } }
            if (lease) attempt { repo.closeViewer(request.infoHash, playbackId) }
        }
        return result
    }

    private fun reload(
        from: PlayerState.Active,
        mode: PlayMode,
        reason: String?,
    ) {
        val s = from.session
        val position = if (progress.positionSec > 0) toMs(progress.positionSec) else s.startPositionMs
        val audio = from.tracks.selectedAudio
        val session = newSession(s.generation + 1, mode, reason, position, from.tracks.selectedSubtitle, audio)
        val native = if (mode == PlayMode.DIRECT) audio?.ordinal else from.tracks.nativeAudioOrdinal
        publish(from.copy(session = session, tracks = from.tracks.copy(nativeAudioOrdinal = native)))
    }

    private fun newSession(
        generation: Int,
        mode: PlayMode,
        reason: String?,
        startMs: Long,
        subtitle: SubtitleOption?,
        audio: AudioOption?,
    ): PlaybackSession {
        val url = if (mode == PlayMode.DIRECT) urls.direct() else urls.hls(audio?.track?.index, playbackId)
        return PlaybackSession(generation, mode, reason, url, startMs, subtitle)
    }

    /** Every Active goes through here, so retry() from Failed can reload the last good source. */
    private fun publish(active: PlayerState.Active) {
        lastActive = active
        _state.value = active
    }

    private fun updateTracks(change: (TracksState) -> TracksState) {
        val active = _state.value as? PlayerState.Active ?: return
        publish(active.copy(tracks = change(active.tracks)))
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
