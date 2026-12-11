package io.github.lgldsilva.jackui.tv.ui

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config

/** AppRoot's dead-end screens: server unavailable (e.g. a 503 that kept the key), storage failing, account inactive. */
@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = TV_QUALIFIERS)
class SessionStatusUiTest {
    @get:Rule
    val compose = createComposeRule()

    private val server = ServerUrl.parseOrNull("https://jackui.example.com")!!
    private val calls = mutableListOf<String>()

    @Test
    fun eachStateFocusesItsFirstActionAndRightReachesChangeServer() {
        var state by mutableStateOf<SessionState>(SessionState.Unavailable(server, ApiException.Http(503, null, null)))
        compose.setContent {
            JackuiTheme {
                SessionStatusScreen(state, { calls += "retry" }, { calls += "logout" }, { calls += "change" }, {
                    calls +=
                        "profiles"
                })
            }
        }
        compose.onNodeWithText(str(R.string.unavailable_title, server.value)).assertExists()
        compose.onNodeWithText(str(R.string.error_server)).assertExists()
        compose.clickable(str(R.string.retry)).assertIsFocused()
        compose.press(listOf(Key.DirectionCenter, Key.DirectionRight, Key.DirectionCenter))
        assertEquals(listOf("retry", "change"), calls)

        state = SessionState.StorageUnavailable(IllegalStateException("keystore busy"))
        compose.onNodeWithText(str(R.string.error_local)).assertExists()
        compose.clickable(str(R.string.retry)).assertIsFocused()

        state = SessionState.AccountInactive(server, "disabled")
        compose.onNodeWithText(str(R.string.inactive_title)).assertExists()
        compose.clickable(str(R.string.logout)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("retry", "change", "logout"), calls)
        compose.onNodeWithText(str(R.string.profiles_switch)).assertDoesNotExist()

        // other profiles stored here: one of them can be picked instead of logging everyone out
        state = SessionState.AccountInactive(server, "disabled", canSwitch = true)
        compose.clickable(str(R.string.profiles_switch)).assertIsFocused() // never the wipe-all Log out
        compose.press(listOf(Key.DirectionCenter, Key.DirectionRight))
        compose.clickable(str(R.string.logout)).assertIsFocused()
        assertEquals(listOf("retry", "change", "logout", "profiles"), calls)

        state = SessionState.Loading
        compose.onNodeWithText(str(R.string.change_server)).assertDoesNotExist()
    }
}
