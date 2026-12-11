package io.github.lgldsilva.jackui.tv.ui.player

import androidx.annotation.OptIn
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.res.stringResource
import androidx.media3.common.util.UnstableApi
import androidx.media3.common.util.Util
import androidx.media3.exoplayer.ExoPlayer
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import io.github.lgldsilva.jackui.tv.core.player.PlaybackException
import io.github.lgldsilva.jackui.tv.core.player.PlaybackFailure
import io.github.lgldsilva.jackui.tv.core.player.PlayerController
import io.github.lgldsilva.jackui.tv.core.player.PlayerState
import io.github.lgldsilva.jackui.tv.ui.adaptive.LocalFormFactor
import io.github.lgldsilva.jackui.tv.ui.common.errorText

/** HUD (the D-pad one at the bottom on TV, [TouchPlayerHud] on touch screens) + the track side panel on the right. */
@OptIn(UnstableApi::class)
@Composable
fun BoxScope.ActiveOverlays(
    request: PlayRequest,
    state: PlayerState.Active,
    player: ExoPlayer,
    controller: PlayerController,
    view: PlayerViewState,
    playFocus: FocusRequester,
    onExit: () -> Unit,
) {
    if (view.hudVisible || view.panel != null) {
        val model =
            HudModel(
                title = request.title,
                session = state.session,
                playing = view.playing,
                buffering = view.buffering,
                positionMs = view.positionMs,
                durationMs = if (view.durationMs > 0) view.durationMs else (state.durationSec * MS).toLong(),
                scrubTargetMs = view.scrubTargetMs,
                subtitleStatus = state.tracks.subtitleStatus,
            )
        val actions =
            HudActions(
                togglePlay = { Util.handlePlayPauseButtonAction(player) },
                seekBy = { delta -> player.seekTo((player.currentPosition + delta).coerceAtLeast(0)) },
                openAudio = { view.panel = Panel.AUDIO },
                openSubtitles = { view.panel = Panel.SUBTITLES },
                seekTo = { ms -> player.seekTo(ms.coerceAtLeast(0)) },
                exit = onExit,
                poke = view::poke,
            )
        if (LocalFormFactor.current.touch) {
            // A panel over the touch HUD: its buttons would sit under the panel's list.
            if (view.panel == null) TouchPlayerHud(model, actions)
        } else {
            PlayerHud(model, actions, playFocus, Modifier.align(Alignment.BottomCenter))
        }
    }
    when (view.panel) {
        Panel.AUDIO -> {
            AudioPanel(state.tracks, onSelect = {
                controller.selectAudio(it)
                view.panel = null
            }, Modifier.align(Alignment.CenterEnd))
        }

        Panel.SUBTITLES -> {
            SubtitlePanel(state.tracks, onSelect = {
                controller.selectSubtitle(it)
                view.panel = null
            }, onSearchOnline = controller::searchOnline, Modifier.align(Alignment.CenterEnd))
        }

        null -> {}
    }
}

/** Player failures read better than the generic catalog messages. */
@Composable
fun playerErrorText(error: Throwable): String =
    when ((error as? PlaybackException)?.failure) {
        PlaybackFailure.DECODER -> stringResource(R.string.player_error_decoder)
        PlaybackFailure.NETWORK -> stringResource(R.string.player_error_network)
        PlaybackFailure.OTHER -> stringResource(R.string.player_error_other)
        PlaybackFailure.AUTH, null -> errorText(error)
    }

private const val MS = 1000.0
