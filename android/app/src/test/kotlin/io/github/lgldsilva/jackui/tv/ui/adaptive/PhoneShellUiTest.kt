package io.github.lgldsilva.jackui.tv.ui.adaptive

import androidx.activity.ComponentActivity
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.DeviceConfigurationOverride
import androidx.compose.ui.test.ForcedSize
import androidx.compose.ui.test.assertIsNotFocused
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.unit.DpSize
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.UserInfo
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.ui.PHONE_QUALIFIERS
import io.github.lgldsilva.jackui.tv.ui.clickable
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.shell.Destination
import io.github.lgldsilva.jackui.tv.ui.shell.SettingsPane
import io.github.lgldsilva.jackui.tv.ui.shell.ShellFrame
import io.github.lgldsilva.jackui.tv.ui.shell.doubleBackToExit
import io.github.lgldsilva.jackui.tv.ui.str
import io.github.lgldsilva.jackui.tv.ui.tap
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config

/** The signed-in shell on a phone: a bottom bar driven by taps, the content above it at full width. */
@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = PHONE_QUALIFIERS)
class PhoneShellUiTest {
    @get:Rule
    val compose = createAndroidComposeRule<ComponentActivity>()

    private val server = ServerUrl.parseOrNull("https://jackui.example.com")!!
    private var dest by mutableStateOf(Destination.HOME)

    @Test
    fun theTabsSitInABottomBarAndATapSwitchesThem() {
        var exits = 0
        compose.setContent {
            JackuiTheme {
                val hint = doubleBackToExit(dest == Destination.HOME, { dest = Destination.HOME }, { exits++ })
                ShellFrame(dest, hint, onSelect = { dest = it }) { TextButton("Content of ${dest.name}", {}) }
            }
        }
        val screen = compose.onRoot().getUnclippedBoundsInRoot()
        val home = compose.clickable(str(R.string.nav_home))
        // bottom bar: below the content, nothing focused on arrival, the current tab marked selected
        assertTrue(home.getUnclippedBoundsInRoot().top > screen.bottom - 120.dp)
        val content = compose.clickable("Content of HOME").getUnclippedBoundsInRoot()
        assertTrue("content spans the width, no rail beside it", content.left < 40.dp)
        home.assertIsSelected().assertIsNotFocused()

        compose.tap(str(R.string.nav_search))
        assertEquals(Destination.SEARCH, dest)
        compose.onNodeWithText("Content of SEARCH").assertExists()
        compose.clickable(str(R.string.nav_search)).assertIsSelected()
        compose.tap(str(R.string.nav_settings))
        assertEquals(Destination.SETTINGS, dest)

        // the system Back gesture still goes home first
        compose.runOnUiThread { compose.activity.onBackPressedDispatcher.onBackPressed() }
        compose.waitForIdle()
        assertEquals(Destination.HOME, dest)
        assertEquals(0, exits)
    }

    @Test
    fun rotatingThePhoneKeepsTheTabState() {
        var width by mutableStateOf(411.dp)
        compose.setContent {
            DeviceConfigurationOverride(DeviceConfigurationOverride.ForcedSize(DpSize(width, 800.dp))) {
                JackuiTheme {
                    ShellFrame(Destination.HOME, exitHint = false, onSelect = {}) {
                        var taps by remember { mutableIntStateOf(0) }
                        TextButton("Tapped $taps", { taps++ })
                    }
                }
            }
        }
        compose.tap("Tapped 0")
        compose.onNodeWithText("Tapped 1").assertExists()
        width = 891.dp // on its side: the rail replaces the bottom bar
        compose.waitForIdle()
        compose.onNodeWithText("Tapped 1").assertExists()
        width = 411.dp
        compose.waitForIdle()
        compose.onNodeWithText("Tapped 1").assertExists()
    }

    @Test
    fun settingsActionsWorkByTouch() {
        val calls = mutableListOf<String>()
        compose.setContent {
            JackuiTheme {
                ShellFrame(Destination.SETTINGS, exitHint = false, onSelect = {}) {
                    SettingsPane(
                        SessionState.Authenticated(server, UserInfo(3, "alice", "user"), open = false),
                        { calls += "logout" },
                        { calls += "change" },
                        { calls += "profiles" },
                    )
                }
            }
        }
        compose.tap(str(R.string.profiles_switch))
        compose.tap(str(R.string.logout))
        compose.tap(str(R.string.change_server))
        assertEquals(listOf("profiles", "logout", "change"), calls)
    }
}
