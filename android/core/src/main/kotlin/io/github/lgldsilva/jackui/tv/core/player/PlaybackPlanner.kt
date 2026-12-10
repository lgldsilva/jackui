package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.api.PlayerParsers
import io.github.lgldsilva.jackui.tv.core.api.StreamProbe

/** How the file reaches the decoder. */
enum class PlayMode {
    /** `/api/stream/:hash/:file` — the original bytes, with Range. */
    DIRECT,

    /** `/api/stream/hls/:hash/:file/index.m3u8` — server transcode to H.264/AAC HLS. */
    HLS,
}

data class PlaybackDecision(
    val mode: PlayMode,
    /** Why HLS was chosen (`vcodec=hevc`, `height=2160`, `fallback`); null for direct play. */
    val reason: String?,
)

/**
 * Direct play vs HLS. The server's caps-aware answer wins when present
 * (`playMethod`); an older server without it gets the same rules evaluated
 * here (`clientcaps.Decide` port). On top of the codec check, a source taller
 * than this TV's decoder can handle goes to HLS (the server ladder scales it).
 */
object PlaybackPlanner {
    private val SAFE_CONTAINERS = setOf("mp4", "m4v", "mov", "webm", "isom", "mp42", "qt")
    private val SAFE_VIDEO = setOf("h264", "vp8", "vp9")
    private val SAFE_AUDIO = setOf("aac", "mp3", "opus", "vorbis")
    private val ALIASES = mapOf("matroska" to "mkv")

    fun decide(
        probe: StreamProbe,
        caps: DeviceCapabilities,
    ): PlaybackDecision {
        val codecReason =
            when (probe.playMethod) {
                PlayerParsers.PLAY_DIRECT -> null
                PlayerParsers.PLAY_TRANSCODE -> probe.reason ?: "server"
                else -> localReason(probe, caps)
            }
        if (codecReason != null) return PlaybackDecision(PlayMode.HLS, codecReason)
        val limit = caps.maxHeight[probe.videoCodec]
        if (limit != null && probe.videoHeight > limit) return PlaybackDecision(PlayMode.HLS, "height=${probe.videoHeight}")
        return PlaybackDecision(PlayMode.DIRECT, null)
    }

    /**
     * Whether this TV decodes an audio track's codec. The server's decision only
     * covers the file's default track; switching to another one must check too.
     */
    fun audioPlayable(
        codec: String,
        caps: DeviceCapabilities,
    ): Boolean = codec.isEmpty() || codec in SAFE_AUDIO || codec in caps.audioCodecs

    /** First blocking dimension, like the server; null = direct play. */
    fun localReason(
        probe: StreamProbe,
        caps: DeviceCapabilities,
    ): String? {
        val tokens = caps.containers + caps.videoCodecs + caps.audioCodecs
        return when {
            !allowed(probe.container, tokens, SAFE_CONTAINERS) -> "container=${probe.container}"
            !allowed(probe.videoCodec, tokens, SAFE_VIDEO) -> "vcodec=${probe.videoCodec}"
            !allowed(probe.audioCodec, tokens, SAFE_AUDIO) -> "acodec=${probe.audioCodec}"
            else -> null
        }
    }

    private fun allowed(
        fact: String,
        caps: Set<String>,
        safe: Set<String>,
    ): Boolean = fact.isEmpty() || fact in safe || fact in caps || ALIASES[fact]?.let { it in caps } == true
}
