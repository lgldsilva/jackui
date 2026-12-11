package io.github.lgldsilva.jackui.tv.ui.player

import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.progressBarRangeInfo
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.setProgress
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.catalog.Formats
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import kotlin.math.roundToInt

/**
 * The player's controls for a touch screen, over the whole video: Back and the
 * title on top, −10 s / Play-Pause / +10 s in the middle, and at the bottom the
 * source line, a seek bar to tap or drag, Audio and Subtitles. Taps on the
 * empty area fall through to [playerTouchGestures] (hide the controls).
 */
@Composable
fun TouchPlayerHud(
    model: HudModel,
    actions: HudActions,
    modifier: Modifier = Modifier,
) {
    Box(
        modifier
            .fillMaxSize()
            .background(Color(0x73000000))
            .safeDrawingPadding()
            .padding(16.dp),
    ) {
        Row(
            Modifier.align(Alignment.TopStart).fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(12.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            TextButton(stringResource(R.string.player_exit), actions.exit)
            Text(
                model.title,
                style = MaterialTheme.typography.titleMedium,
                color = Color.White,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
        }
        Row(
            Modifier.align(Alignment.Center),
            horizontalArrangement = Arrangement.spacedBy(24.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            TextButton(stringResource(R.string.player_back_10), { actions.seekBy(-SHORT_SEEK) })
            TextButton(stringResource(if (model.playing) R.string.player_pause else R.string.player_play), actions.togglePlay)
            TextButton(stringResource(R.string.player_fwd_10), { actions.seekBy(SHORT_SEEK) })
        }
        Column(Modifier.align(Alignment.BottomCenter).fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(modeLine(model), style = MaterialTheme.typography.bodySmall, color = Color(0xFFD1D5DB), maxLines = 1)
            TouchSeekBar(model.scrubTargetMs ?: model.positionMs, model.durationMs, actions.seekTo, actions.poke)
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                TextButton(stringResource(R.string.player_audio), actions.openAudio)
                TextButton(stringResource(R.string.player_subtitles), actions.openSubtitles)
            }
        }
    }
}

/**
 * Seek bar for a finger: a tap jumps there, a drag previews the time and
 * seeks on release ([onDrag] on every move keeps the controls up). An unknown
 * duration (live / still probing) shows the bar but does not seek. Exposes
 * the position to accessibility services, which can also set it.
 */
@Composable
internal fun TouchSeekBar(
    positionMs: Long,
    durationMs: Long,
    onSeek: (Long) -> Unit,
    onDrag: () -> Unit = {},
) {
    val seek by rememberUpdatedState(onSeek)
    val drag by rememberUpdatedState(onDrag)
    var dragMs by remember { mutableStateOf<Long?>(null) }
    var widthPx by remember { mutableIntStateOf(0) }
    val shown = dragMs ?: positionMs
    val fraction = if (durationMs > 0) (shown.toFloat() / durationMs).coerceIn(0f, 1f) else 0f
    val at = { x: Float -> if (widthPx > 0) ((x / widthPx).coerceIn(0f, 1f) * durationMs).toLong() else 0L }
    val label = stringResource(R.string.player_seek)
    val gestures =
        if (durationMs > 0) {
            Modifier
                .pointerInput(durationMs) { detectTapGestures { seek(at(it.x)) } }
                .pointerInput(durationMs) {
                    detectHorizontalDragGestures(
                        onDragStart = {
                            dragMs = at(it.x)
                            drag()
                        },
                        onDragEnd = {
                            dragMs?.let(seek)
                            dragMs = null
                        },
                        onDragCancel = { dragMs = null },
                    ) { change, _ ->
                        change.consume()
                        dragMs = at(change.position.x)
                        drag()
                    }
                }.semantics {
                    setProgress { value ->
                        seek((value.coerceIn(0f, 1f) * durationMs).toLong())
                        true
                    }
                }
        } else {
            Modifier
        }
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(Formats.clock(shown / MS), color = Color.White)
        Box(
            Modifier
                .weight(1f)
                .height(TOUCH_TARGET)
                .onSizeChanged { widthPx = it.width }
                .semantics {
                    contentDescription = label
                    progressBarRangeInfo = ProgressBarRangeInfo(fraction, 0f..1f)
                }.then(gestures),
            contentAlignment = Alignment.CenterStart,
        ) {
            Box(Modifier.fillMaxWidth().height(6.dp).background(Color(0x55FFFFFF), RoundedCornerShape(3.dp))) {
                Box(Modifier.fillMaxWidth(fraction).fillMaxHeight().background(MaterialTheme.colorScheme.primary, RoundedCornerShape(3.dp)))
            }
            val thumbPx = with(LocalDensity.current) { THUMB.toPx() }
            Box(
                Modifier
                    .offset { IntOffset((fraction * widthPx - thumbPx / 2).roundToInt(), 0) }
                    .size(THUMB)
                    .background(MaterialTheme.colorScheme.primary, CircleShape),
            )
        }
        Text(if (durationMs > 0) Formats.clock(durationMs / MS) else "--:--", color = Color.White)
    }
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

private const val MS = 1000.0
private val TOUCH_TARGET = 40.dp
private val THUMB = 16.dp
