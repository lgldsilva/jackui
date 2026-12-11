package io.github.lgldsilva.jackui.tv.ui.player

import androidx.compose.foundation.background
import androidx.compose.foundation.focusGroup
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.catalog.Formats
import io.github.lgldsilva.jackui.tv.core.player.PlayMode
import io.github.lgldsilva.jackui.tv.core.player.PlaybackSession
import io.github.lgldsilva.jackui.tv.core.player.SubtitleStatus
import io.github.lgldsilva.jackui.tv.ui.common.TextButton

/** What the HUD shows; positions in ms (duration 0 = unknown). */
data class HudModel(
    val title: String,
    val session: PlaybackSession,
    val playing: Boolean,
    val buffering: Boolean,
    val positionMs: Long,
    val durationMs: Long,
    /** Where a held arrow will seek to (null = not scrubbing). */
    val scrubTargetMs: Long?,
    val subtitleStatus: SubtitleStatus = SubtitleStatus.IDLE,
)

/** HUD callbacks (one per button; [seekTo], [exit] and [poke] serve the touch HUD's seek bar and Back). */
class HudActions(
    val togglePlay: () -> Unit,
    val seekBy: (Long) -> Unit,
    val openAudio: () -> Unit,
    val openSubtitles: () -> Unit,
    val seekTo: (Long) -> Unit = {},
    val exit: () -> Unit = {},
    /** The viewer is interacting (dragging the seek bar): keep the controls up. */
    val poke: () -> Unit = {},
)

/** Bottom overlay: title, source mode, progress bar and the D-pad reachable controls. */
@Composable
fun PlayerHud(
    model: HudModel,
    actions: HudActions,
    playFocus: FocusRequester,
    modifier: Modifier = Modifier,
) {
    Column(
        modifier
            .fillMaxWidth()
            .background(Brush.verticalGradient(listOf(Color.Transparent, Color(0xE6000000))))
            .padding(horizontal = 48.dp, vertical = 28.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text(
            model.title,
            style = MaterialTheme.typography.headlineSmall,
            color = Color.White,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Text(modeLine(model), style = MaterialTheme.typography.bodyMedium, color = Color(0xFFD1D5DB))
        ProgressBar(model)
        Row(Modifier.focusGroup(), horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
            TextButton(stringResource(R.string.player_back_30), { actions.seekBy(-LONG_SEEK) })
            TextButton(stringResource(R.string.player_back_10), { actions.seekBy(-SHORT_SEEK) })
            val label = if (model.playing) R.string.player_pause else R.string.player_play
            TextButton(stringResource(label), actions.togglePlay, Modifier.focusRequester(playFocus))
            TextButton(stringResource(R.string.player_fwd_10), { actions.seekBy(SHORT_SEEK) })
            TextButton(stringResource(R.string.player_fwd_30), { actions.seekBy(LONG_SEEK) })
            TextButton(stringResource(R.string.player_audio), actions.openAudio)
            TextButton(stringResource(R.string.player_subtitles), actions.openSubtitles)
        }
    }
}

@Composable
internal fun modeLine(model: HudModel): String {
    val mode =
        when (model.session.mode) {
            PlayMode.DIRECT -> stringResource(R.string.player_mode_direct)
            PlayMode.HLS -> stringResource(R.string.player_mode_hls, model.session.reason ?: "")
        }
    val parts =
        listOfNotNull(
            mode,
            stringResource(R.string.player_buffering).takeIf { model.buffering },
            when (model.subtitleStatus) {
                SubtitleStatus.LOADING -> stringResource(R.string.player_subtitle_loading)
                SubtitleStatus.FAILED -> stringResource(R.string.player_subtitle_failed)
                SubtitleStatus.IDLE -> null
            },
        )
    return parts.joinToString(" · ")
}

@Composable
private fun ProgressBar(model: HudModel) {
    val shown = model.scrubTargetMs ?: model.positionMs
    val fraction = if (model.durationMs > 0) (shown.toFloat() / model.durationMs).coerceIn(0f, 1f) else 0f
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(16.dp)) {
        Text(Formats.clock(shown / MS), color = Color.White)
        Box(
            Modifier
                .weight(1f)
                .height(6.dp)
                .background(Color(0x55FFFFFF), RoundedCornerShape(3.dp)),
        ) {
            Box(
                Modifier
                    .fillMaxWidth(fraction)
                    .fillMaxHeight()
                    .background(MaterialTheme.colorScheme.primary, RoundedCornerShape(3.dp)),
            )
        }
        Text(if (model.durationMs > 0) Formats.clock(model.durationMs / MS) else "--:--", color = Color.White)
    }
}

private const val MS = 1000.0
const val SHORT_SEEK = 10_000L
const val LONG_SEEK = 30_000L
