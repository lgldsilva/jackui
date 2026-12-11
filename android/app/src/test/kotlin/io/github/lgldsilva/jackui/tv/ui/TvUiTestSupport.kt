package io.github.lgldsilva.jackui.tv.ui

import android.content.Context
import android.os.SystemClock
import android.view.InputDevice
import androidx.annotation.PluralsRes
import androidx.annotation.StringRes
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEvent
import androidx.compose.ui.input.key.nativeKeyCode
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.hasClickAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isFocused
import androidx.compose.ui.test.junit4.ComposeTestRule
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performKeyPress
import androidx.test.core.app.ApplicationProvider
import coil3.ImageLoader
import coil3.SingletonImageLoader
import org.robolectric.Shadows
import org.robolectric.shadows.ShadowInputDevice
import org.robolectric.util.ReflectionHelpers
import android.view.KeyEvent as NativeKeyEvent

// Shared bits of the remote-only Compose UI tests (Robolectric, D-pad key events, no touch).

/** Same TV profile as the player tests: 960×540 dp landscape, `television` UI mode. */
const val TV_QUALIFIERS = "en-rUS-w960dp-h540dp-land-television"

private val context: Context get() = ApplicationProvider.getApplicationContext()

/** A string as the app shows it (English resources), so tests do not hard-code copy. */
fun str(
    @StringRes id: Int,
    vararg args: Any,
): String = context.getString(id, *args)

fun plural(
    @PluralsRes id: Int,
    count: Int,
): String = context.resources.getQuantityString(id, count, count)

private const val REMOTE_DEVICE_ID = 42

/**
 * A physical (non-virtual) D-pad remote, so key events carry a real
 * `InputDevice` like on a TV: Compose only lets the D-pad move focus out of a
 * text field for events from such a device (`interceptDPadAndMoveFocus`).
 */
private fun remote(): InputDevice =
    ShadowInputDevice.makeInputDeviceNamed("TV remote").also {
        ReflectionHelpers.setField(it, "mId", REMOTE_DEVICE_ID)
        ReflectionHelpers.setField(it, "mSources", InputDevice.SOURCE_DPAD)
    }

/** Presses [keys] on the remote (down + up each, from the D-pad device), letting the UI settle after each. */
fun ComposeTestRule.press(keys: List<Key>) {
    val device = remote()
    keys.forEach { key ->
        val at = SystemClock.uptimeMillis()
        for (action in intArrayOf(NativeKeyEvent.ACTION_DOWN, NativeKeyEvent.ACTION_UP)) {
            val native = NativeKeyEvent(at, at, action, key.nativeKeyCode, 0, 0, REMOTE_DEVICE_ID, 0, 0, InputDevice.SOURCE_DPAD)
            Shadows.shadowOf(native).setDevice(device)
            onRoot().performKeyPress(KeyEvent(native))
        }
        waitForIdle()
    }
}

/** Presses one remote [key]. */
fun ComposeTestRule.dpad(key: Key) = press(listOf(key))

/** The focusable, clickable node (button, card, list row) that shows [text]. */
fun ComposeTestRule.clickable(text: String): SemanticsNodeInteraction = onNode(hasClickAction() and hasText(text))

/** Posters must never reach the network in a unit test: a loader without fetchers fails at once (placeholder shown). */
fun offlineImages() = SingletonImageLoader.setUnsafe { ImageLoader.Builder(it).build() }

/** Text of the node that has the focus now ("<none>" when nothing does), for messages and debugging. */
fun ComposeTestRule.focusedText(): String {
    val nodes = onAllNodes(isFocused()).fetchSemanticsNodes()
    return nodes.joinToString { n -> n.config.getOrNull(SemanticsProperties.Text)?.joinToString("|") ?: "?" }.ifEmpty { "<none>" }
}
