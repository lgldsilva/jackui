package io.github.lgldsilva.jackui.tv.ui.player

import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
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
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.catalog.Formats
import kotlinx.coroutines.delay
import kotlin.math.abs
import kotlin.math.roundToInt

/**
 * Seek bar for a finger: a tap jumps there, a drag previews the time and
 * seeks on release ([onDrag] on every move keeps the controls up). After a
 * seek the thumb stays on the target until the player gets there (or for
 * [SETTLE_MS]) instead of snapping back. An unknown duration (live / still
 * probing) shows the bar but does not seek. Accessibility services read and
 * set the position.
 */
@Composable
internal fun TouchSeekBar(
    positionMs: Long,
    durationMs: Long,
    onSeek: (Long) -> Unit,
    onDrag: () -> Unit = {},
) {
    val seek by rememberUpdatedState(onSeek)
    var dragMs by remember { mutableStateOf<Long?>(null) }
    var targetMs by remember { mutableStateOf<Long?>(null) }
    var seeks by remember { mutableIntStateOf(0) }
    var widthPx by remember { mutableIntStateOf(0) }
    // Each seek restarts the settle timer (even to the same spot); reaching the target ends it early.
    LaunchedEffect(seeks) {
        if (targetMs != null) delay(SETTLE_MS)
        targetMs = null
    }
    LaunchedEffect(targetMs, positionMs) {
        if (targetMs?.let { abs(it - positionMs) < SETTLE_DISTANCE_MS } == true) targetMs = null
    }
    val shown = dragMs ?: targetMs ?: positionMs
    val fraction = if (durationMs > 0) (shown.toFloat() / durationMs).coerceIn(0f, 1f) else 0f
    val jump = { ms: Long ->
        targetMs = ms
        seeks++
        seek(ms)
    }
    val label = stringResource(R.string.player_seek)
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
                }.seekGestures(durationMs, { widthPx }, { dragMs = it }, jump, onDrag),
            contentAlignment = Alignment.CenterStart,
        ) { Track(fraction, widthPx) }
        Text(if (durationMs > 0) Formats.clock(durationMs / MS) else "--:--", color = Color.White)
    }
}

/** Tap / drag / accessibility seeking over a bar [width] px wide; nothing when the duration is unknown. */
@Composable
private fun Modifier.seekGestures(
    durationMs: Long,
    width: () -> Int,
    onPreview: (Long?) -> Unit,
    onSeek: (Long) -> Unit,
    onDrag: () -> Unit,
): Modifier {
    val seek by rememberUpdatedState(onSeek)
    val drag by rememberUpdatedState(onDrag)
    var preview by remember { mutableStateOf<Long?>(null) }
    if (durationMs <= 0) return this
    val at = { x: Float -> width().takeIf { it > 0 }?.let { ((x / it).coerceIn(0f, 1f) * durationMs).toLong() } ?: 0L }
    val show = { ms: Long? ->
        preview = ms
        onPreview(ms)
    }
    return pointerInput(durationMs) { detectTapGestures { seek(at(it.x)) } }
        .pointerInput(durationMs) {
            detectHorizontalDragGestures(
                onDragStart = { show(at(it.x)).also { drag() } },
                onDragEnd = { preview?.let(seek).also { show(null) } },
                onDragCancel = { show(null) },
            ) { change, _ ->
                change.consume()
                show(at(change.position.x))
                drag()
            }
        }.semantics {
            setProgress { value ->
                seek((value.coerceIn(0f, 1f) * durationMs).toLong())
                true
            }
        }
}

@Composable
private fun BoxScope.Track(
    fraction: Float,
    widthPx: Int,
) {
    Box(Modifier.fillMaxWidth().height(6.dp).background(Color(0x55FFFFFF), RoundedCornerShape(3.dp))) {
        Box(Modifier.fillMaxWidth(fraction).fillMaxHeight().background(MaterialTheme.colorScheme.primary, RoundedCornerShape(3.dp)))
    }
    val thumbPx = with(LocalDensity.current) { THUMB.toPx() }
    Box(
        Modifier
            .align(Alignment.CenterStart)
            .offset { IntOffset((fraction * widthPx - thumbPx / 2).roundToInt(), 0) }
            .size(THUMB)
            .background(MaterialTheme.colorScheme.primary, CircleShape),
    )
}

private const val MS = 1000.0
private const val SETTLE_MS = 3_000L
private const val SETTLE_DISTANCE_MS = 1_500L
private val TOUCH_TARGET = 40.dp
private val THUMB = 16.dp
