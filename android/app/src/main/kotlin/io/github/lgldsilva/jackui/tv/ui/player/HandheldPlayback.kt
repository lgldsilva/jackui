package io.github.lgldsilva.jackui.tv.ui.player

import android.content.pm.ActivityInfo
import androidx.activity.compose.LocalActivity
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import io.github.lgldsilva.jackui.tv.core.layout.FormFactors
import io.github.lgldsilva.jackui.tv.ui.adaptive.LocalDisplayTraits

/**
 * On a handheld ([FormFactors.playerPrefersLandscape]) the player turns the
 * screen sideways (either landscape, following the sensor) and hides the
 * system bars (a swipe from the edge shows them for a moment); leaving the
 * player gives the orientation and the bars back. Tablets and TVs are left
 * alone. The decision rests on the smallest width, so the rotation it causes
 * never reverses it.
 */
@Composable
fun HandheldPlayback() {
    val traits = LocalDisplayTraits.current ?: return
    if (!FormFactors.playerPrefersLandscape(traits)) return
    val activity = LocalActivity.current ?: return
    DisposableEffect(activity) {
        val before = activity.requestedOrientation
        activity.requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
        val bars = WindowCompat.getInsetsController(activity.window, activity.window.decorView)
        bars.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        bars.hide(WindowInsetsCompat.Type.systemBars())
        onDispose {
            bars.show(WindowInsetsCompat.Type.systemBars())
            activity.requestedOrientation = before
        }
    }
}
