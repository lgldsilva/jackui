package io.github.lgldsilva.jackui.tv.ui.player

import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.ui.common.TextButton

/**
 * The player's controls for a touch screen, over the whole video: Back and the
 * title on top, −10 s / Play-Pause / +10 s in the middle, and at the bottom the
 * source line, a seek bar to tap or drag, Audio and Subtitles. Every control
 * keeps the controls up ([HudActions.poke]); taps on the empty area fall
 * through to [playerTouchGestures] (hide the controls).
 */
@Composable
fun TouchPlayerHud(
    model: HudModel,
    actions: HudActions,
    modifier: Modifier = Modifier,
) {
    val a = remember(actions) { actions.poking() }
    Box(
        modifier
            .fillMaxSize()
            .background(Color(0x73000000))
            .safeDrawingPadding()
            .padding(16.dp),
    ) {
        TopBar(model.title, a.exit)
        Row(
            Modifier.align(Alignment.Center),
            horizontalArrangement = Arrangement.spacedBy(24.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            TextButton(stringResource(R.string.player_back_10), { a.seekBy(-SHORT_SEEK) })
            TextButton(stringResource(if (model.playing) R.string.player_pause else R.string.player_play), a.togglePlay)
            TextButton(stringResource(R.string.player_fwd_10), { a.seekBy(SHORT_SEEK) })
        }
        Column(Modifier.align(Alignment.BottomCenter).fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(modeLine(model), style = MaterialTheme.typography.bodySmall, color = Color(0xFFD1D5DB), maxLines = 1)
            TouchSeekBar(model.scrubTargetMs ?: model.positionMs, model.durationMs, a.seekTo, a.poke)
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                TextButton(stringResource(R.string.player_audio), a.openAudio)
                TextButton(stringResource(R.string.player_subtitles), a.openSubtitles)
            }
        }
    }
}

@Composable
private fun BoxScope.TopBar(
    title: String,
    onBack: () -> Unit,
) {
    Row(
        Modifier.align(Alignment.TopStart).fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        TextButton(stringResource(R.string.player_exit), onBack)
        Text(title, style = MaterialTheme.typography.titleMedium, color = Color.White, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

/** The same actions, each bumping the auto-hide timer first (a tap on +10 s must not let the controls vanish). */
private fun HudActions.poking(): HudActions {
    fun wrap(f: () -> Unit): () -> Unit =
        {
            poke()
            f()
        }
    return HudActions(
        togglePlay = wrap(togglePlay),
        seekBy = { delta -> wrap { seekBy(delta) }() },
        openAudio = wrap(openAudio),
        openSubtitles = wrap(openSubtitles),
        seekTo = { ms -> wrap { seekTo(ms) }() },
        exit = exit,
        poke = poke,
    )
}

/**
 * Taps on the video itself (touch layouts): a tap closes an open track panel,
 * else hides the visible controls or shows them; a double tap on the left /
 * right half seeks −/+10 s (and shows the controls).
 */
fun Modifier.playerTouchGestures(
    view: PlayerViewState,
    seekBy: (Long) -> Unit,
): Modifier =
    pointerInput(view) {
        detectTapGestures(
            onTap = {
                when {
                    view.panel != null -> view.panel = null
                    view.hudVisible -> view.hudVisible = false
                    else -> view.poke()
                }
            },
            onDoubleTap = { at ->
                seekBy(if (at.x < size.width / 2f) -SHORT_SEEK else SHORT_SEEK)
                view.poke()
            },
        )
    }
