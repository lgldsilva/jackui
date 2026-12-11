package io.github.lgldsilva.jackui.tv.ui.pin

import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performTextInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.ui.TV_QUALIFIERS
import io.github.lgldsilva.jackui.tv.ui.clickable
import io.github.lgldsilva.jackui.tv.ui.dpad
import io.github.lgldsilva.jackui.tv.ui.press
import io.github.lgldsilva.jackui.tv.ui.str
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config

@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = TV_QUALIFIERS)
class PinUiTest {
    @get:Rule
    val compose = createComposeRule()

    private val server = ServerUrl.parseOrNull("https://jackui.example.com")!!
    private val calls = mutableListOf<String>()

    private fun show(state: SessionState.PinRequired) =
        compose.setContent {
            JackuiTheme {
                PinScreen(
                    state,
                    { calls += "submit:$it" },
                    { calls += "retry" },
                    { calls += "change" },
                    { calls += "profiles" },
                )
            }
        }

    @Test
    fun theFieldIsFocusedFirstOnlyDigitsCountAndDownReachesContinue() {
        show(SessionState.PinRequired(server, "alice"))
        compose.onNodeWithText(str(R.string.pin_title, "alice")).assertExists()
        compose.onNode(hasSetTextAction()).assertIsFocused()
        compose.onNode(hasSetTextAction()).performTextInput("12a34")

        compose.dpad(Key.DirectionDown)
        compose.clickable(str(R.string.pin_submit)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("submit:1234"), calls)
        // the field is cleared: pressing again sends nothing
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("submit:1234"), calls)
        compose.press(listOf(Key.DirectionRight, Key.DirectionCenter))
        assertEquals(listOf("submit:1234", "change"), calls)
    }

    @Test
    fun wrongAndLockedPins() {
        show(SessionState.PinRequired(server, "alice", wrongPin = true, locked = true))
        compose.onNodeWithText(str(R.string.pin_wrong)).assertExists()
        compose.onNodeWithText(str(R.string.pin_locked)).assertExists()
        compose.clickable(str(R.string.pin_submit)).assertIsNotEnabled()
        compose.dpad(Key.DirectionDown)
        compose.clickable(str(R.string.retry)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("retry"), calls)
    }

    @Test
    fun anotherStoredProfileCanBePickedInsteadOfTypingThePin() {
        show(SessionState.PinRequired(server, "bob", locked = true, canSwitch = true))
        compose.dpad(Key.DirectionDown)
        compose.clickable(str(R.string.retry)).assertIsFocused()
        compose.press(listOf(Key.DirectionRight, Key.DirectionCenter))
        compose.clickable(str(R.string.profiles_switch)).assertIsFocused()
        compose.press(listOf(Key.DirectionRight, Key.DirectionCenter))
        assertEquals(listOf("profiles", "change"), calls)
    }

    @Test
    fun withoutOtherProfilesThereIsNoSwitch() {
        show(SessionState.PinRequired(server, "alice"))
        compose.onNodeWithText(str(R.string.profiles_switch)).assertDoesNotExist()
    }
}
