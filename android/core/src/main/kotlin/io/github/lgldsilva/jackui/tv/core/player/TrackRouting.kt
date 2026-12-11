package io.github.lgldsilva.jackui.tv.core.player

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import java.util.Base64

/** How the chosen audio track maps onto the media player's own audio groups. */
internal object AudioRouting {
    /**
     * [groups] = audio groups the player reported for the current source (0 =
     * not known yet). Equal to the probe's count → by ordinal; several but a
     * different count (Media3 skipped one, HLS renditions sharing a name) → by
     * label / language; otherwise nothing to select natively.
     */
    fun native(
        mode: PlayMode,
        groups: Int,
        tracks: TracksState,
    ): TracksState {
        val selected = tracks.selectedAudio
        return when {
            selected == null -> {
                tracks.copy(nativeAudioOrdinal = null, nativeAudioByLabel = false)
            }

            groups == tracks.audio.size || (groups == 0 && mode == PlayMode.DIRECT) -> {
                tracks.copy(
                    nativeAudioOrdinal = selected.ordinal,
                    nativeAudioByLabel = false,
                )
            }

            groups >= 2 -> {
                tracks.copy(nativeAudioOrdinal = null, nativeAudioByLabel = true)
            }

            else -> {
                tracks.copy(nativeAudioOrdinal = null, nativeAudioByLabel = false)
            }
        }
    }

    /** Whether a switch happens inside the player (no reload): direct play, or HLS with audio renditions. */
    fun switchesNatively(
        mode: PlayMode,
        groups: Int,
    ): Boolean = mode == PlayMode.DIRECT || groups >= 2
}

/**
 * Fetches side-loaded subtitles through the API before the player sees them:
 * embedded-track extraction can take minutes and any subtitle request may
 * fail, and Media3 treats a side-loaded subtitle load error as fatal for the
 * whole item. The player only ever gets a ready `data:` URI.
 */
internal class SubtitleLoader(
    private val scope: CoroutineScope,
    private val fetch: suspend (String) -> String,
    private val onDone: (SubtitleOption, Boolean) -> Unit,
) {
    private val texts = mutableMapOf<String, String>()
    private val failed = mutableSetOf<String>()
    private var job: Job? = null
    private var loadingId: String? = null

    /** [option] ready to side-load (data URI), or null — starting the download if needed. */
    fun ready(option: SubtitleOption?): SubtitleOption? {
        if (option == null) return null
        texts[option.id]?.let { return option.copy(url = dataUri(option.mimeType, it)) }
        if (option.id !in failed && loadingId != option.id) load(option)
        return null
    }

    fun status(option: SubtitleOption?): SubtitleStatus =
        when {
            option == null || option.id in texts -> SubtitleStatus.IDLE
            option.id in failed -> SubtitleStatus.FAILED
            else -> SubtitleStatus.LOADING
        }

    /** The viewer picked it again: a past failure may have been transient. */
    fun forgetFailure(option: SubtitleOption?) {
        option?.let { failed -= it.id }
    }

    private fun load(option: SubtitleOption) {
        job?.cancel()
        loadingId = option.id
        job =
            scope.launch {
                val ok =
                    try {
                        texts[option.id] = fetch(option.url)
                        true
                    } catch (e: CancellationException) {
                        throw e
                    } catch (
                        @Suppress("TooGenericExceptionCaught") e: Exception,
                    ) {
                        failed += option.id
                        false
                    } finally {
                        if (loadingId == option.id) loadingId = null
                    }
                onDone(option, ok)
            }
    }

    private fun dataUri(
        mimeType: String,
        text: String,
    ): String = "data:$mimeType;base64," + Base64.getEncoder().encodeToString(text.toByteArray(Charsets.UTF_8))
}
