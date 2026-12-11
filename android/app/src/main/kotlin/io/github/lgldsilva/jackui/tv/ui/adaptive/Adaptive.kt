package io.github.lgldsilva.jackui.tv.ui.adaptive

import android.content.pm.PackageManager
import android.content.res.Configuration
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.ReadOnlyComposable
import androidx.compose.runtime.remember
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import io.github.lgldsilva.jackui.tv.core.layout.DisplayTraits
import io.github.lgldsilva.jackui.tv.core.layout.FormFactor
import io.github.lgldsilva.jackui.tv.core.layout.FormFactors

/** The resolved [FormFactor]; outside [AdaptiveLayout] it is the TV layout (the app's original one). */
val LocalFormFactor = staticCompositionLocalOf { FormFactor.TV }

/** The platform's [DisplayTraits] (TV mode, leanback, touchscreen, sizes) for [FormFactors]. */
val LocalDisplayTraits = staticCompositionLocalOf<DisplayTraits?> { null }

/**
 * Resolves the [FormFactor] from the configuration (TV mode, touchscreen) and
 * the width the content actually gets (so a split-screen window, or a test's
 * forced size, is measured as it is) and provides it with its [Dimens].
 */
@Composable
fun AdaptiveLayout(content: @Composable () -> Unit) {
    val config = LocalConfiguration.current
    val context = LocalContext.current
    val leanback = remember(context) { context.packageManager.hasSystemFeature(PackageManager.FEATURE_LEANBACK) }
    val windowWidthDp =
        with(LocalDensity.current) {
            LocalWindowInfo.current.containerSize.width
                .toDp()
                .value
                .toInt()
        }
    BoxWithConstraints {
        val width = if (constraints.hasBoundedWidth) maxWidth.value.toInt() else windowWidthDp
        val traits =
            DisplayTraits(
                television = config.uiMode and Configuration.UI_MODE_TYPE_MASK == Configuration.UI_MODE_TYPE_TELEVISION,
                leanback = leanback,
                touchscreen = config.touchscreen != Configuration.TOUCHSCREEN_NOTOUCH,
                widthDp = width,
                smallestWidthDp = config.smallestScreenWidthDp,
            )
        CompositionLocalProvider(LocalFormFactor provides FormFactors.resolve(traits), LocalDisplayTraits provides traits) {
            content()
        }
    }
}

/** Spacing and poster sizes per [FormFactor]: the TV values are the original 10-foot ones. */
data class Dimens(
    val screenHorizontal: Dp,
    val screenVertical: Dp,
    val gap: Dp,
    val cardWidth: Dp,
    val posterHeight: Dp,
    val railGap: Dp,
    val indent: Dp,
)

private val TvDimens = Dimens(58.dp, 32.dp, 16.dp, 168.dp, 240.dp, 20.dp, 24.dp)
private val TabletDimens = Dimens(32.dp, 24.dp, 16.dp, 150.dp, 216.dp, 16.dp, 20.dp)
private val PhoneDimens = Dimens(16.dp, 12.dp, 12.dp, 112.dp, 162.dp, 12.dp, 12.dp)

val FormFactor.dimens: Dimens
    get() =
        when (this) {
            FormFactor.TV -> TvDimens
            FormFactor.TABLET -> TabletDimens
            FormFactor.PHONE -> PhoneDimens
        }

/**
 * Touch layouts draw edge to edge (target SDK 35+ phones force it): keep
 * content clear of the status / navigation bars, cutouts and the keyboard.
 * TV keeps its exact original layout (and its on-screen keyboard never
 * reshapes the screen).
 */
@Composable
fun Modifier.touchSafeArea(): Modifier = if (LocalFormFactor.current.touch) safeDrawingPadding() else this

/** Shorthand for the current [Dimens]. */
val dimens: Dimens
    @Composable @ReadOnlyComposable
    get() = LocalFormFactor.current.dimens
