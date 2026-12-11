package io.github.lgldsilva.jackui.tv.ui.common

import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.PressInteraction
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.pointerInput

/**
 * tv-material's Button / Card / ListItem only click on the D-pad's Enter: a
 * finger tap does nothing. This adds the tap — with the component's own
 * pressed look, through the same [source] — without adding a second focus
 * target, so remote navigation is unchanged. A drag past the touch slop is
 * left to the enclosing list (it scrolls instead of clicking).
 */
@Composable
fun Modifier.tapToClick(
    source: MutableInteractionSource,
    enabled: Boolean = true,
    onClick: () -> Unit,
): Modifier {
    val current by rememberUpdatedState(onClick)
    if (!enabled) return this
    return pointerInput(source) {
        detectTapGestures(
            onPress = { offset ->
                val press = PressInteraction.Press(offset)
                source.emit(press)
                val released = tryAwaitRelease()
                source.emit(if (released) PressInteraction.Release(press) else PressInteraction.Cancel(press))
            },
            onTap = { current() },
        )
    }
}
