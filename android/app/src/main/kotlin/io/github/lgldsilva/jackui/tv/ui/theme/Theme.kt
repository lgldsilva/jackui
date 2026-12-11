package io.github.lgldsilva.jackui.tv.ui.theme

import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.darkColorScheme
import io.github.lgldsilva.jackui.tv.ui.adaptive.AdaptiveLayout

private val Amber = Color(0xFFF59E0B)
private val Ink = Color(0xFF0B0F19)
private val Slate = Color(0xFF1F2937)

@Composable
fun JackuiTheme(content: @Composable () -> Unit) {
    MaterialTheme(
        colorScheme =
            darkColorScheme(
                primary = Amber,
                onPrimary = Ink,
                background = Ink,
                surface = Slate,
                onSurface = Color(0xFFE5E7EB),
                onBackground = Color(0xFFE5E7EB),
            ),
    ) {
        // Every screen reads the form factor (TV / phone / tablet) from here.
        AdaptiveLayout(content)
    }
}
