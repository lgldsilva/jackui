package io.github.lgldsilva.jackui.tv.ui.shell

import androidx.activity.ComponentActivity
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.UserInfo
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.ui.TV_QUALIFIERS
import io.github.lgldsilva.jackui.tv.ui.clickable
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.dpad
import io.github.lgldsilva.jackui.tv.ui.str
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config

/** The signed-in shell's chrome: side rail, Back / double-Back to exit, Settings. */
@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = TV_QUALIFIERS)
class ShellUiTest {
    @get:Rule
    val compose = createAndroidComposeRule<ComponentActivity>()

    private val server = ServerUrl.parseOrNull("https://jackui.example.com")!!
    private var dest by mutableStateOf(Destination.HOME)
    private var exits = 0
    private var now = 100_000L

    private fun showShell() =
        compose.setContent {
            JackuiTheme {
                val hint = doubleBackToExit(dest == Destination.HOME, { dest = Destination.HOME }, { exits++ }) { now }
                ShellFrame(dest, hint, onSelect = { dest = it }) { TextButton("Content of ${dest.name}", {}) }
            }
        }

    private fun back() {
        compose.runOnUiThread { compose.activity.onBackPressedDispatcher.onBackPressed() }
        compose.waitForIdle()
    }

    @Test
    fun railStartsOnHomeAndTheDpadPicksATab() {
        showShell()
        compose.clickable(str(R.string.nav_home)).assertIsFocused()
        compose.dpad(Key.DirectionDown)
        compose.clickable(str(R.string.nav_search)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(Destination.SEARCH, dest)
        compose.dpad(Key.DirectionRight)
        compose.clickable("Content of SEARCH").assertIsFocused()
    }

    @Test
    fun backReturnsToHomeThenTwiceWithinTheWindowExits() {
        dest = Destination.SETTINGS
        showShell()
        back()
        assertEquals(Destination.HOME, dest)
        compose.onNodeWithText(str(R.string.exit_hint)).assertDoesNotExist()

        back()
        compose.onNodeWithText(str(R.string.exit_hint)).assertExists()
        assertEquals(0, exits)
        now += EXIT_WINDOW_MS - 1
        back()
        assertEquals(1, exits)
    }

    @Test
    fun theHintHidesItselfAndASlowSecondBackOnlyShowsItAgain() {
        showShell()
        compose.mainClock.autoAdvance = false
        back()
        compose.mainClock.advanceTimeByFrame()
        compose.onNodeWithText(str(R.string.exit_hint)).assertExists()

        compose.mainClock.advanceTimeBy(EXIT_WINDOW_MS + 100)
        compose.onNodeWithText(str(R.string.exit_hint)).assertDoesNotExist()

        now += EXIT_WINDOW_MS
        back()
        compose.mainClock.advanceTimeByFrame()
        compose.onNodeWithText(str(R.string.exit_hint)).assertExists()
        assertEquals(0, exits)
    }

    @Test
    fun settingsShowsTheAccountAndItsActionsAreDpadReachable() {
        var state by mutableStateOf(SessionState.Authenticated(server, UserInfo(3, "alice", "user"), open = false))
        val calls = mutableListOf<String>()
        compose.setContent {
            JackuiTheme {
                ShellFrame(Destination.SETTINGS, exitHint = false, onSelect = {}) {
                    SettingsPane(state, { calls += "logout" }, { calls += "change" }, { calls += "profiles" })
                }
            }
        }
        compose.onNodeWithText(str(R.string.settings_server, server.value)).assertExists()
        compose.onNodeWithText(str(R.string.settings_user, "alice")).assertExists()
        // the rail starts on Home; Right enters the pane on its first action
        compose.clickable(str(R.string.nav_home)).assertIsFocused()
        compose.dpad(Key.DirectionRight)
        compose.clickable(str(R.string.profiles_switch)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        compose.dpad(Key.DirectionDown)
        compose.clickable(str(R.string.logout)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        compose.dpad(Key.DirectionDown)
        compose.clickable(str(R.string.change_server)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("profiles", "logout", "change"), calls)

        // an open server: nothing to unpair
        state = SessionState.Authenticated(server, null, open = true)
        compose.onNodeWithText(str(R.string.settings_open)).assertExists()
        compose.onNodeWithText(str(R.string.logout)).assertDoesNotExist()
        compose.onNodeWithText(str(R.string.profiles_switch)).assertDoesNotExist()
    }
}
