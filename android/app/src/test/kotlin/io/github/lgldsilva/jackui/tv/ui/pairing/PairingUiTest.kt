package io.github.lgldsilva.jackui.tv.ui.pairing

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
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.pairing.PairingState
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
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
import java.io.IOException

@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = TV_QUALIFIERS)
class PairingUiTest {
    @get:Rule
    val compose = createAndroidComposeRule<ComponentActivity>()

    private val https = ServerUrl.parseOrNull("https://jackui.example.com")!!
    private val http = ServerUrl.parseOrNull("http://192.168.0.10:8989")!!
    private val awaiting = PairingState.AwaitingApproval("ABCD-EFGH", "https://jackui.example.com/link?code=ABCD-EFGH", 125)
    private val calls = mutableListOf<String>()
    private val actions = PairingActions({ calls += "new" }, { calls += "retry" }, { calls += "change" }, { calls += "profiles" })

    private fun show(
        state: PairingState,
        keptKey: Boolean = false,
        server: ServerUrl = https,
        options: PairingOptions = PairingOptions(keptKey = keptKey),
    ) = compose.setContent { JackuiTheme { PairingContent(server, state, options, actions) } }

    @Test
    fun awaitingApprovalShowsTheCodeAndFocusesChangeServer() {
        show(awaiting)
        compose.onNodeWithText("ABCD-EFGH").assertExists()
        compose.onNodeWithText(awaiting.verificationUrl).assertExists()
        compose.onNodeWithText(str(R.string.pairing_expires, 2, 5)).assertExists()
        compose.onNodeWithText(str(R.string.pairing_retry_saved)).assertDoesNotExist()
        compose.onNodeWithText(str(R.string.pairing_cleartext_warning)).assertDoesNotExist()
        compose.clickable(str(R.string.change_server)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("change"), calls)
    }

    @Test
    fun aKeptKeyCanBeRetriedWithTheDpad() {
        show(awaiting.copy(retrying = true), keptKey = true)
        compose.onNodeWithText(str(R.string.pairing_retrying)).assertExists()
        compose.clickable(str(R.string.change_server)).assertIsFocused()
        compose.dpad(Key.DirectionLeft)
        compose.clickable(str(R.string.pairing_retry_saved)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("retry"), calls)
    }

    @Test
    fun anEndedAttemptFocusesNewCodeAndRightWalksTheActions() {
        show(PairingState.Expired, keptKey = true)
        compose.onNodeWithText(str(R.string.pairing_expired)).assertExists()
        compose.clickable(str(R.string.pairing_new_code)).assertIsFocused()
        compose.press(listOf(Key.DirectionCenter, Key.DirectionRight, Key.DirectionCenter, Key.DirectionRight, Key.DirectionCenter))
        assertEquals(listOf("new", "retry", "change"), calls)
    }

    @Test
    fun deniedFailedAndStartingStatesAndTheCleartextWarning() {
        var state by mutableStateOf<PairingState>(PairingState.Starting)
        compose.setContent { JackuiTheme { PairingContent(http, state, PairingOptions(), actions) } }
        compose.onNodeWithText(str(R.string.pairing_cleartext_warning)).assertExists()
        compose.onNodeWithText(str(R.string.pairing_starting)).assertExists()
        compose.clickable(str(R.string.change_server)).assertIsFocused()

        state = PairingState.Denied
        compose.onNodeWithText(str(R.string.pairing_denied)).assertExists()
        compose.clickable(str(R.string.pairing_new_code)).assertIsFocused()

        state = PairingState.Failed(ApiException.Network(IOException("down")))
        compose.onNodeWithText(str(R.string.pairing_failed, str(R.string.error_network))).assertExists()
        compose.clickable(str(R.string.pairing_new_code)).assertIsFocused()
    }

    @Test
    fun aSpentCodeExplainsItselfAndOffersANewCode() {
        var state by mutableStateOf<PairingState>(awaiting.copy(renewedAfterSpent = true))
        compose.setContent { JackuiTheme { PairingContent(https, state, PairingOptions(), actions) } }
        // the automatic replacement says why the viewer has to approve again
        compose.onNodeWithText(str(R.string.pairing_spent_renewed)).assertExists()
        compose.onNodeWithText("ABCD-EFGH").assertExists()

        state = PairingState.Spent
        compose.onNodeWithText(str(R.string.pairing_spent)).assertExists()
        compose.clickable(str(R.string.pairing_new_code)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("new"), calls)
    }

    @Test
    fun addingAProfileOffersTheWayBackAndOtherProfiles() {
        show(awaiting, options = PairingOptions(keptKey = true, adding = true, canSwitch = true))
        compose.onNodeWithText(str(R.string.pairing_retry_saved)).assertDoesNotExist()
        // never starts on the destructive Change server
        compose.clickable(str(R.string.pairing_back_to_profile)).assertIsFocused()
        compose.press(listOf(Key.DirectionRight, Key.DirectionCenter))
        compose.clickable(str(R.string.profiles_switch)).assertIsFocused()
        compose.press(listOf(Key.DirectionLeft, Key.DirectionCenter))
        assertEquals(listOf("profiles", "retry"), calls)
        // Back goes to the current profile instead of leaving the app
        compose.runOnUiThread { compose.activity.onBackPressedDispatcher.onBackPressed() }
        compose.waitForIdle()
        assertEquals(listOf("profiles", "retry", "retry"), calls)
    }
}
