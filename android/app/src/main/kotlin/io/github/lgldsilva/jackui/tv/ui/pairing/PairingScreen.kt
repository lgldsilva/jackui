package io.github.lgldsilva.jackui.tv.ui.pairing

import androidx.activity.compose.BackHandler
import androidx.activity.compose.LocalActivity
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.hilt.lifecycle.viewmodel.compose.hiltViewModel
import androidx.lifecycle.compose.LifecycleStartEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.pairing.PairingState
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.ui.adaptive.LocalFormFactor
import io.github.lgldsilva.jackui.tv.ui.common.Actions
import io.github.lgldsilva.jackui.tv.ui.common.Body
import io.github.lgldsilva.jackui.tv.ui.common.ErrorLine
import io.github.lgldsilva.jackui.tv.ui.common.QrImage
import io.github.lgldsilva.jackui.tv.ui.common.ScreenColumn
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.Title
import io.github.lgldsilva.jackui.tv.ui.common.errorText
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus

/**
 * Device-code pairing: shows the link + code + QR and polls until the user
 * approves on a signed-in phone/computer. Polling runs only while the app is
 * started (and survives activity recreation). Back leaves the app like any
 * root screen; forgetting the server is an explicit button. The session
 * state adds: try a refused stored key again, go back to the current profile
 * when adding one, or switch to another stored profile.
 */
@Composable
fun PairingScreen(
    state: SessionState.Unpaired,
    onRetryKey: () -> Unit,
    onChangeServer: () -> Unit,
    onSwitchProfile: () -> Unit = {},
    vm: PairingViewModel = hiltViewModel(key = "pairing:${state.server.value}"),
) {
    val server = state.server
    val pairing by vm.state.collectAsStateWithLifecycle()
    val activity = LocalActivity.current
    LifecycleStartEffect(server) {
        vm.ensureStarted(server)
        onStopOrDispose { if (activity?.isChangingConfigurations != true) vm.pause() }
    }
    // Going back from "add a profile" stops polling its code: an approval that still comes in later mints no key.
    val back =
        if (state.adding) {
            (
                {
                    vm.cancel()
                    onRetryKey()
                }
            )
        } else {
            onRetryKey
        }
    PairingContent(
        server,
        pairing,
        PairingOptions(keptKey = state.keptKey, adding = state.adding, canSwitch = state.canSwitch),
        PairingActions({ vm.start(server) }, back, onChangeServer, onSwitchProfile),
    )
}

/** What else the pairing screen offers besides a code (see [SessionState.Unpaired]). */
internal data class PairingOptions(
    val keptKey: Boolean = false,
    val adding: Boolean = false,
    val canSwitch: Boolean = false,
)

/** What the pairing screen can ask for. */
internal data class PairingActions(
    val onNewCode: () -> Unit,
    val onRetryKey: () -> Unit,
    val onChangeServer: () -> Unit,
    val onSwitchProfile: () -> Unit = {},
)

/**
 * Stateless pairing screen. Initial focus: "New code" once the attempt ended
 * (expired / denied / failed), otherwise "Change server" (the code needs no
 * input); left/right move along the actions.
 */
@Composable
internal fun PairingContent(
    server: ServerUrl,
    state: PairingState,
    options: PairingOptions,
    actions: PairingActions,
) {
    val focus = rememberInitialFocus(state::class)
    // Adding a profile: Back returns to the current one instead of leaving the app.
    BackHandler(enabled = options.adding, onBack = actions.onRetryKey)
    ScreenColumn {
        Title(stringResource(R.string.pairing_title))
        if (server.isCleartext) Body(stringResource(R.string.pairing_cleartext_warning), Color(0xFFFBBF24))
        when (state) {
            PairingState.Idle, PairingState.Starting, PairingState.Approved -> Body(stringResource(R.string.pairing_starting))
            is PairingState.AwaitingApproval -> AwaitingApproval(state)
            PairingState.Expired -> ErrorLine(stringResource(R.string.pairing_expired))
            PairingState.Denied -> ErrorLine(stringResource(R.string.pairing_denied))
            PairingState.Spent -> ErrorLine(stringResource(R.string.pairing_spent))
            is PairingState.Failed -> ErrorLine(stringResource(R.string.pairing_failed, errorText(state.error)))
        }
        Actions {
            val terminal =
                state is PairingState.Expired || state is PairingState.Denied || state is PairingState.Spent || state is PairingState.Failed
            if (terminal) TextButton(stringResource(R.string.pairing_new_code), actions.onNewCode, Modifier.focusRequester(focus))
            // Adding a profile: going back re-opens the active one (the same "try the stored key" path).
            if (options.adding) {
                // Focused first while a code is shown: never start on the destructive Change server.
                TextButton(
                    stringResource(R.string.pairing_back_to_profile),
                    actions.onRetryKey,
                    if (terminal) Modifier else Modifier.focusRequester(focus),
                )
            } else if (options.keptKey) {
                TextButton(stringResource(R.string.pairing_retry_saved), actions.onRetryKey)
            }
            if (options.canSwitch) TextButton(stringResource(R.string.profiles_switch), actions.onSwitchProfile)
            TextButton(
                stringResource(R.string.change_server),
                actions.onChangeServer,
                if (terminal || options.adding) Modifier else Modifier.focusRequester(focus),
            )
        }
    }
}

/** Link + code beside the QR; on a phone, stacked (the QR under the code) so nothing is cut. */
@Composable
private fun AwaitingApproval(s: PairingState.AwaitingApproval) {
    val code: @Composable (Modifier) -> Unit = { mod ->
        Column(mod, verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Body(stringResource(R.string.pairing_open))
            Text(s.verificationUrl, style = MaterialTheme.typography.titleLarge, color = MaterialTheme.colorScheme.primary)
            Body(stringResource(R.string.pairing_enter_code))
            Text(s.userCode, style = MaterialTheme.typography.displayMedium, color = MaterialTheme.colorScheme.onBackground)
            Body(stringResource(R.string.pairing_expires, s.secondsRemaining / 60, s.secondsRemaining % 60))
            if (s.renewedAfterSpent) ErrorLine(stringResource(R.string.pairing_spent_renewed))
            if (s.retrying) ErrorLine(stringResource(R.string.pairing_retrying))
        }
    }
    val qr: @Composable () -> Unit = {
        Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(8.dp)) {
            QrImage(s.verificationUrl, Modifier.width(220.dp))
            Body(stringResource(R.string.pairing_scan))
        }
    }
    if (LocalFormFactor.current.bottomNavigation) {
        Column(verticalArrangement = Arrangement.spacedBy(24.dp)) {
            code(Modifier.fillMaxWidth())
            qr()
        }
    } else {
        Row(horizontalArrangement = Arrangement.spacedBy(48.dp), verticalAlignment = Alignment.CenterVertically) {
            code(Modifier.width(520.dp))
            qr()
        }
    }
}
