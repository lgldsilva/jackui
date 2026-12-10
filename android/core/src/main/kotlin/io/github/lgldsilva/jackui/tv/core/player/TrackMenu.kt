package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.api.MediaTrack
import io.github.lgldsilva.jackui.tv.core.api.OnlineSubtitle
import io.github.lgldsilva.jackui.tv.core.api.SidecarSubtitle
import io.github.lgldsilva.jackui.tv.core.api.StreamProbe

/** One entry of the audio side panel; [ordinal] is its position among the file's audio streams. */
data class AudioOption(
    val track: MediaTrack,
    val ordinal: Int,
) {
    /** Stable id for preferences: the absolute stream index. */
    val id: String get() = "a:${track.index}"

    /** `Director's commentary`, else `ENG · AC3 5.1`, else codec. */
    val label: String
        get() = track.title ?: listOfNotNull(track.language?.uppercase(), detail()).joinToString(" · ")

    private fun detail(): String {
        val ch =
            when (track.channels) {
                0 -> null
                1 -> "mono"
                2 -> "2.0"
                6 -> "5.1"
                8 -> "7.1"
                else -> "${track.channels}ch"
            }
        return listOfNotNull(track.codec.uppercase().ifEmpty { null }, ch).joinToString(" ").ifEmpty { "#${ordinal + 1}" }
    }
}

/** Where a subtitle comes from. */
enum class SubtitleKind { EMBEDDED, SIDECAR, ONLINE }

/** One entry of the subtitle side panel, with everything the player needs to side-load it. */
data class SubtitleOption(
    /** `e:<stream>` | `s:<torrent file>` | `o:<OpenSubtitles file id>`. */
    val id: String,
    val kind: SubtitleKind,
    val label: String,
    val language: String?,
    val url: String,
    /** `text/vtt`, or `text/x-ssa` for ASS/SSA sidecars (served raw). */
    val mimeType: String,
    val forced: Boolean = false,
    /**
     * Embedded only: position among the container's subtitle streams (bitmap ones
     * included), how the media player lists them when it demuxes the file itself.
     */
    val nativeOrdinal: Int? = null,
)

/** Builds the audio / subtitle choices from the probe, the torrent's sidecars and OpenSubtitles. */
object TrackMenu {
    const val MIME_VTT = "text/vtt"
    const val MIME_SSA = "text/x-ssa"

    fun audio(probe: StreamProbe): List<AudioOption> = probe.audio.mapIndexed { i, t -> AudioOption(t, i) }

    /** The track the player starts with: the saved one, else the container's default, else the first. */
    fun initialAudio(
        options: List<AudioOption>,
        savedId: String?,
    ): AudioOption? = options.firstOrNull { it.id == savedId } ?: options.firstOrNull { it.track.isDefault } ?: options.firstOrNull()

    /** Text tracks only: bitmap (PGS/VobSub) has no WebVTT form. */
    fun embedded(
        probe: StreamProbe,
        urls: PlaybackUrls,
    ): List<SubtitleOption> =
        probe.subtitles.withIndex().filterNot { it.value.image }.mapIndexed { i, (ordinal, t) ->
            SubtitleOption(
                id = "e:${t.index}",
                kind = SubtitleKind.EMBEDDED,
                label = t.title ?: t.language?.uppercase() ?: "#${i + 1}",
                language = t.language,
                url = urls.embeddedSubtitle(t.index),
                mimeType = MIME_VTT,
                forced = t.forced,
                nativeOrdinal = ordinal,
            )
        }

    /** srt/vtt (converted to VTT by the server) and ass/ssa (raw); `.sub` (MicroDVD/VobSub) is skipped. */
    fun sidecars(
        list: List<SidecarSubtitle>,
        urls: PlaybackUrls,
    ): List<SubtitleOption> =
        list.mapNotNull { s ->
            val mime =
                when (s.format) {
                    "srt", "vtt" -> MIME_VTT
                    "ass", "ssa" -> MIME_SSA
                    else -> return@mapNotNull null
                }
            SubtitleOption(
                id = "s:${s.index}",
                kind = SubtitleKind.SIDECAR,
                label = s.path.substringAfterLast('/').ifEmpty { s.language?.uppercase() ?: "#${s.index}" },
                language = s.language,
                url = urls.sidecar(s.index),
                mimeType = mime,
            )
        }

    /** OpenSubtitles results; an ASS primary file would become an invalid VTT, so it is skipped. */
    fun online(
        list: List<OnlineSubtitle>,
        urls: PlaybackUrls,
    ): List<SubtitleOption> =
        list.filter { it.primaryFormat !in SSA_EXTENSIONS }.map { s ->
            val flags = listOfNotNull(if (s.forced) "forced" else null, if (s.hearingImpaired) "SDH" else null)
            SubtitleOption(
                id = "o:${s.id}",
                kind = SubtitleKind.ONLINE,
                label = (listOfNotNull(s.language?.uppercase(), s.release) + flags).joinToString(" · ").ifEmpty { s.id },
                language = s.language,
                url = urls.online(s.id),
                mimeType = MIME_VTT,
                forced = s.forced,
            )
        }

    /** The saved choice when it still exists; [OFF] or unknown → no subtitle. */
    fun initialSubtitle(
        options: List<SubtitleOption>,
        savedId: String?,
    ): SubtitleOption? = options.firstOrNull { it.id == savedId }

    const val OFF = "off"
    private val SSA_EXTENSIONS = setOf(".ass", ".ssa")

    /**
     * How [option] reaches the screen in [mode]: direct play shows embedded text
     * straight from the container (no `/subtrack` extraction, which reads the
     * whole file on the server); everything else is side-loaded.
     */
    fun route(
        option: SubtitleOption?,
        mode: PlayMode,
    ): SubtitleRoute =
        if (option?.kind == SubtitleKind.EMBEDDED && mode == PlayMode.DIRECT && option.nativeOrdinal != null) {
            SubtitleRoute(sideLoad = null, nativeOrdinal = option.nativeOrdinal)
        } else {
            SubtitleRoute(sideLoad = option, nativeOrdinal = null)
        }
}

/** Side-load [sideLoad], or select the container's [nativeOrdinal]-th subtitle stream; both null = off. */
data class SubtitleRoute(
    val sideLoad: SubtitleOption?,
    val nativeOrdinal: Int?,
)
