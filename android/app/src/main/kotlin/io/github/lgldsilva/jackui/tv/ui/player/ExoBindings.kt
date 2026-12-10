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
import androidx.media3.datasource.HttpDataSource
import io.github.lgldsilva.jackui.tv.core.player.PlayMode
import io.github.lgldsilva.jackui.tv.core.player.PlaybackErrors
import io.github.lgldsilva.jackui.tv.core.player.PlaybackFailure
import io.github.lgldsilva.jackui.tv.core.player.PlaybackSession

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

/** Selects the [ordinal]-th audio group (no reload); ignored when it does not exist. */
fun Player.selectAudioOrdinal(ordinal: Int?) {
    if (ordinal == null) return
    val group = currentTracks.groups.filter { it.type == C.TRACK_TYPE_AUDIO }.getOrNull(ordinal) ?: return
    if (group.isSelected) return
    trackSelectionParameters =
        trackSelectionParameters
            .buildUpon()
            .setOverrideForType(TrackSelectionOverride(group.mediaTrackGroup, 0))
            .build()
}

/**
 * Shows the chosen subtitle: the side-loaded one, else the container's
 * [nativeText]-th text stream (direct play), else none.
 */
fun Player.applyText(
    session: PlaybackSession,
    nativeText: Int?,
) {
    val sideLoaded = session.subtitle?.id
    when {
        sideLoaded != null -> {
            selectSideLoadedText(sideLoaded)
        }

        nativeText != null -> {
            val group = currentTracks.groups.filter { it.type == C.TRACK_TYPE_TEXT }.getOrNull(nativeText)
            val params = trackSelectionParameters.buildUpon().setTrackTypeDisabled(C.TRACK_TYPE_TEXT, false)
            if (group != null && !group.isSelected) params.setOverrideForType(TrackSelectionOverride(group.mediaTrackGroup, 0))
            trackSelectionParameters = params.build()
        }

        else -> {
            trackSelectionParameters = trackSelectionParameters.buildUpon().setTrackTypeDisabled(C.TRACK_TYPE_TEXT, true).build()
        }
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
    if (group.isSelected) return
    trackSelectionParameters =
        trackSelectionParameters
            .buildUpon()
            .setOverrideForType(TrackSelectionOverride(group.mediaTrackGroup, 0))
            .build()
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
