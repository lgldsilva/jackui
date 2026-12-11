package io.github.lgldsilva.jackui.tv.ui.player

import androidx.annotation.OptIn
import androidx.core.net.toUri
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.MimeTypes
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.TrackSelectionOverride
import androidx.media3.common.Tracks
import androidx.media3.common.util.UnstableApi
import androidx.media3.common.util.Util
import androidx.media3.datasource.HttpDataSource
import io.github.lgldsilva.jackui.tv.core.player.PlayMode
import io.github.lgldsilva.jackui.tv.core.player.PlaybackErrors
import io.github.lgldsilva.jackui.tv.core.player.PlaybackFailure
import io.github.lgldsilva.jackui.tv.core.player.PlaybackSession
import io.github.lgldsilva.jackui.tv.core.player.TracksState

// Thin glue between the :core PlaybackSession / TracksState and Media3.

/** Loads [session] (a new generation) at its start position and plays. */
fun Player.load(
    session: PlaybackSession,
    nativeText: Int?,
) {
    val builder = MediaItem.Builder().setUri(session.mediaUrl)
    if (session.mode == PlayMode.HLS) builder.setMimeType(MimeTypes.APPLICATION_M3U8)
    session.subtitle?.let { s ->
        builder.setSubtitleConfigurations(
            listOf(
                MediaItem.SubtitleConfiguration
                    .Builder(s.url.toUri())
                    .setId(s.id)
                    .setMimeType(s.mimeType)
                    .setLanguage(s.language)
                    .setSelectionFlags(C.SELECTION_FLAG_DEFAULT)
                    .build(),
            ),
        )
    }
    // Text renders only when the viewer picked a subtitle (other embedded / HLS ones stay off).
    trackSelectionParameters =
        trackSelectionParameters
            .buildUpon()
            .clearOverridesOfType(C.TRACK_TYPE_AUDIO)
            .clearOverridesOfType(C.TRACK_TYPE_TEXT)
            .setTrackTypeDisabled(C.TRACK_TYPE_TEXT, session.subtitle == null && nativeText == null)
            .build()
    setMediaItem(builder.build(), session.startPositionMs)
    prepare()
    playWhenReady = true
}

/** Number of audio groups the player exposes (container tracks or HLS renditions). */
fun Tracks.audioGroupCount(): Int = groups.count { it.type == C.TRACK_TYPE_AUDIO }

/**
 * Selects the chosen audio track without a reload: by ordinal when the
 * player's groups line up with the probe, else by label / language.
 */
@OptIn(UnstableApi::class)
fun Player.applyAudio(tracks: TracksState) {
    val selected = tracks.selectedAudio ?: return
    val groups = currentTracks.groups.filter { it.type == C.TRACK_TYPE_AUDIO }
    val group =
        when {
            tracks.nativeAudioOrdinal != null -> groups.getOrNull(tracks.nativeAudioOrdinal!!)
            tracks.nativeAudioByLabel -> groups.matching(selected.track.title, selected.track.language)
            else -> null
        }
    group?.let(::select)
}

/**
 * Shows the chosen subtitle: the side-loaded one, else the container's own
 * text stream (direct play; by ordinal when Media3 lists every stream the
 * probe saw, else by language), else none.
 */
@OptIn(UnstableApi::class)
fun Player.applyText(
    session: PlaybackSession,
    tracks: TracksState,
) {
    val sideLoaded = session.subtitle?.id
    val nativeText = tracks.nativeTextOrdinal
    when {
        sideLoaded != null -> {
            selectSideLoadedText(sideLoaded)
        }

        nativeText != null -> {
            val groups = currentTracks.groups.filter { it.type == C.TRACK_TYPE_TEXT }
            val group =
                if (groups.size ==
                    tracks.embeddedTextCount
                ) {
                    groups.getOrNull(nativeText)
                } else {
                    groups.matching(null, tracks.selectedSubtitle?.language)
                }
            // Nothing matches: keep text off rather than let Media3 pick some default track.
            trackSelectionParameters = trackSelectionParameters.buildUpon().setTrackTypeDisabled(C.TRACK_TYPE_TEXT, group == null).build()
            group?.let(::select)
        }

        else -> {
            trackSelectionParameters = trackSelectionParameters.buildUpon().setTrackTypeDisabled(C.TRACK_TYPE_TEXT, true).build()
        }
    }
}

private fun Player.select(group: Tracks.Group) {
    if (group.isSelected) return
    trackSelectionParameters =
        trackSelectionParameters
            .buildUpon()
            .setOverrideForType(TrackSelectionOverride(group.mediaTrackGroup, 0))
            .build()
}

/** First group whose label is [label], else whose language is [language] (`eng` ≡ `en`). */
@OptIn(UnstableApi::class)
private fun List<Tracks.Group>.matching(
    label: String?,
    language: String?,
): Tracks.Group? {
    val lang = language?.let(Util::normalizeLanguageCode)
    return firstOrNull { g -> label != null && (0 until g.length).any { g.getTrackFormat(it).label == label } }
        ?: firstOrNull { g ->
            lang != null &&
                (0 until g.length).any { g.getTrackFormat(it).language?.let(Util::normalizeLanguageCode) == lang }
        }
}

/** Forces the side-loaded subtitle (format id = its configuration id, maybe period-prefixed `1:`). */
fun Player.selectSideLoadedText(id: String?) {
    if (id == null) return
    val group =
        currentTracks.groups.firstOrNull { g ->
            g.type == C.TRACK_TYPE_TEXT &&
                (0 until g.length).any { i -> g.getTrackFormat(i).id.let { it == id || it?.endsWith(":$id") == true } }
        } ?: return
    select(group)
}

/** Media3 error → what the controller should do about it. */
@OptIn(UnstableApi::class)
fun PlaybackException.failure(): PlaybackFailure {
    var cause: Throwable? = this
    var status: Int? = null
    while (cause != null && status == null) {
        status = (cause as? HttpDataSource.InvalidResponseCodeException)?.responseCode
        cause = cause.cause
    }
    return PlaybackErrors.classify(errorCode, status)
}
