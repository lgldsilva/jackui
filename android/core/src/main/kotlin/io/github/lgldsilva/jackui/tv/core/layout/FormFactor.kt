package io.github.lgldsilva.jackui.tv.core.layout

/**
 * How the app is laid out and driven on this device.
 *
 * - [TV]: the 10-foot, D-pad-first layout (side rail, initial focus on every
 *   screen, remote keys in the player).
 * - [PHONE]: a compact touch layout (bottom navigation, tighter spacing,
 *   smaller posters, touch player controls).
 * - [TABLET]: a wide touch layout (side rail like the TV, touch everywhere).
 */
enum class FormFactor {
    TV,
    PHONE,
    TABLET,
    ;

    /** Touch-first: taps, scrolling, no initial focus pulled onto a button. */
    val touch: Boolean get() = this != TV

    /** Compact width: a bottom bar instead of a rail that would squeeze the content. */
    val bottomNavigation: Boolean get() = this == PHONE
}

/** What the platform says about the screen, as plain values (Android `Configuration` + `PackageManager`). */
data class DisplayTraits(
    /** `Configuration.uiMode` type is `UI_MODE_TYPE_TELEVISION`. */
    val television: Boolean,
    /** The device declares `android.software.leanback`. */
    val leanback: Boolean,
    /** `Configuration.touchscreen` is not `TOUCHSCREEN_NOTOUCH`. */
    val touchscreen: Boolean,
    /** Width available to the app window, in dp (0 = unknown). */
    val widthDp: Int,
    /** `Configuration.smallestScreenWidthDp` (0 = unknown): does not change when the device rotates. */
    val smallestWidthDp: Int,
)

object FormFactors {
    /** Material's compact window class ends at 600 dp. */
    const val COMPACT_MAX_WIDTH_DP = 600

    /**
     * TV mode, a leanback device or no touchscreen at all (a remote-driven box
     * that does not report TV mode) keep the D-pad layout; otherwise a compact
     * window gets the phone layout and anything wider the tablet one. An
     * unknown width is treated as wide (the rail never hides content).
     */
    fun resolve(traits: DisplayTraits): FormFactor =
        when {
            traits.television || traits.leanback || !traits.touchscreen -> FormFactor.TV
            traits.widthDp in 1 until COMPACT_MAX_WIDTH_DP -> FormFactor.PHONE
            else -> FormFactor.TABLET
        }

    /**
     * The player turns a handheld (touch, smallest width under 600 dp) to
     * landscape. Keyed on the smallest width, which rotation does not change,
     * so turning the phone never flips the decision back and forth.
     */
    fun playerPrefersLandscape(traits: DisplayTraits): Boolean =
        resolve(traits).touch && traits.smallestWidthDp in 1 until COMPACT_MAX_WIDTH_DP
}
