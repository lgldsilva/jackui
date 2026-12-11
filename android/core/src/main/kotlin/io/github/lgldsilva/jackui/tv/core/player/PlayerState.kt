package io.github.lgldsilva.jackui.tv.core.player

/** What the media player reported; the controller decides how to recover. */
enum class PlaybackFailure {
    /** HTTP 401/403 on the media (token expired or revoked). */
    AUTH,

    /** No decoder / unsupported format / renderer init failed — direct play cannot work. */
    DECODER,

    /** Connection lost, timeout, 5xx: a reload at the same position may work. */
    NETWORK,

    /** Anything else. */
    OTHER,
}

/** Terminal player error surfaced to the UI (the catalog errors use [io.github.lgldsilva.jackui.tv.core.api.ApiException]). */
class PlaybackException(
    val failure: PlaybackFailure,
) : Exception("playback failed: $failure")

/**
 * One thing for the media player to load. A new [generation] means "prepare
 * again": the source changed (fallback to HLS, other audio on HLS, other
 * subtitle) or a reload after an error. Start at [startPositionMs].
 */
data class PlaybackSession(
    val generation: Int,
    val mode: PlayMode,
    /** Why HLS (`vcodec=hevc`, `fallback`…); null for direct play. */
    val reason: String?,
    val mediaUrl: String,
    val startPositionMs: Long,
    /** The side-loaded subtitle (null = off). */
    val subtitle: SubtitleOption?,
)

enum class OnlineSearch { IDLE, LOADING, DONE, EMPTY, FAILED }

data class TracksState(
    val audio: List<AudioOption> = emptyList(),
    val selectedAudio: AudioOption? = null,
    /**
     * Non-null: select this ordinal among the player's own audio groups (no
     * reload) — direct play, or HLS with audio renditions.
     */
    val nativeAudioOrdinal: Int? = null,
    val subtitles: List<SubtitleOption> = emptyList(),
    val selectedSubtitle: SubtitleOption? = null,
    /**
     * The player's audio groups don't line up with the probe's tracks (e.g. HLS
     * renditions sharing a name): pick [selectedAudio] by label / language.
     */
    val nativeAudioByLabel: Boolean = false,
    /** Non-null: show the container's own subtitle stream at this ordinal (direct play, embedded text). */
    val nativeTextOrdinal: Int? = null,
    /** How many subtitle streams the probe saw (to check the player's text groups line up). */
    val embeddedTextCount: Int = 0,
    val online: OnlineSearch = OnlineSearch.IDLE,
    val subtitleStatus: SubtitleStatus = SubtitleStatus.IDLE,
)

/** The side-loaded subtitle is fetched before it's handed to the player, so a slow or failed one never stops the video. */
enum class SubtitleStatus { IDLE, LOADING, FAILED }

sealed interface PlayerState {
    /** Asking the server what the file is (probe, sidecars) and holding a viewer lease. */
    data object Preparing : PlayerState

    data class Active(
        val session: PlaybackSession,
        val tracks: TracksState,
        /** From the probe; the player's own duration wins once known. 0 = unknown. */
        val durationSec: Double,
    ) : PlayerState

    data class Failed(
        val error: Throwable,
    ) : PlayerState
}

/** Where the viewer stopped; Details and Home use it to show the new resume point. */
data class PlaybackResult(
    val infoHash: String,
    val fileIndex: Int,
    val positionSec: Double,
    val durationSec: Double,
) {
    /** Same rule as the server (`library.IsWatched`): ≥ 90 % of a known duration. */
    val watched: Boolean get() = durationSec > 0 && positionSec / durationSec >= WATCHED_RATIO

    /** Where "Resume" should start next time (0 = from the start). */
    val resumeSeconds: Double get() = if (watched) 0.0 else positionSec

    private companion object {
        const val WATCHED_RATIO = 0.9
    }
}

/** Tunables (tests shrink the delays). */
data class PlayerConfig(
    /** Heartbeat period while playing (the epic: every 15 s + on stop). */
    val progressIntervalMs: Long = 15_000,
    val minProgressDeltaSec: Double = 1.0,
    val probeAttempts: Int = 3,
    val retryDelayMs: Long = 2_000,
    /** Reloads after network errors before giving up (reset once playback moves again). */
    val maxReloads: Int = 3,
)
