package io.github.lgldsilva.jackui.tv.ui.setup

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.discovery.DiscoveredServer
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.server.ServerUrlError
import io.github.lgldsilva.jackui.tv.core.setup.SetupError
import io.github.lgldsilva.jackui.tv.core.setup.SetupState
import io.github.lgldsilva.jackui.tv.ui.TV_QUALIFIERS
import io.github.lgldsilva.jackui.tv.ui.clickable
import io.github.lgldsilva.jackui.tv.ui.dpad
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
class ServerSetupUiTest {
    @get:Rule
    val compose = createComposeRule()

    private val living = DiscoveredServer("Living room", ServerUrl.parseOrNull("http://192.168.0.10:8989")!!)
    private var connects = 0
    private val picked = mutableListOf<ServerUrl>()
    private val actions = SetupActions({}, { connects++ }, { picked += it })

    private fun show(state: SetupState) = compose.setContent { JackuiTheme { ServerSetupContent(state, actions) } }

    @Test
    fun addressFieldIsFocusedFirstAndDownReachesConnectThenTheDiscoveredServer() {
        show(SetupState(discovered = listOf(living)))
        compose.onNode(hasSetTextAction()).assertIsFocused()

        compose.dpad(Key.DirectionDown)
        compose.clickable(str(R.string.setup_connect)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(1, connects)

        compose.dpad(Key.DirectionDown)
        compose.clickable("Living room").assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf(living.url), picked)
        compose.onNodeWithText(str(R.string.setup_searching)).assertDoesNotExist()
    }

    @Test
    fun emptyDiscoveryAndErrorsAreShown() {
        var state by mutableStateOf(SetupState(discovering = true))
        compose.setContent { JackuiTheme { ServerSetupContent(state, actions) } }
        compose.onNodeWithText(str(R.string.setup_searching)).assertExists()

        state = SetupState(discovering = false, error = SetupError.InvalidUrl(ServerUrlError.MALFORMED))
        compose.onNodeWithText(str(R.string.setup_none_found)).assertExists()
        compose.onNodeWithText(str(R.string.url_error_malformed)).assertExists()

        state = SetupState(error = SetupError.Unreachable(ApiException.Network(IOException("refused"))))
        compose.onNodeWithText(str(R.string.error_network)).assertExists()

        state = SetupState(error = SetupError.Local(IllegalStateException("disk")))
        compose.onNodeWithText(str(R.string.error_local)).assertExists()
    }

    @Test
    fun connectingDisablesConnectAndTheDiscoveredServers() {
        show(SetupState(discovered = listOf(living), connecting = true))
        compose.clickable(str(R.string.setup_connecting)).assertIsNotEnabled()
        compose.clickable("Living room").assertIsNotEnabled()
        // the field keeps the focus: the remote never lands on a dead button
        compose.onNode(hasSetTextAction()).assertIsFocused()
    }
}
