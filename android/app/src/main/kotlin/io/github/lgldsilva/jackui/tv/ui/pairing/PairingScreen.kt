package io.github.lgldsilva.jackui.tv.ui.pairing

import androidx.activity.compose.LocalActivity
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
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
 * root screen; forgetting the server is an explicit button. [keptKey]: a
 * stored key was refused, offer to try it again (see SessionState.Unpaired).
 */
@Composable
fun PairingScreen(
    server: ServerUrl,
    keptKey: Boolean,
    onRetryKey: () -> Unit,
    onChangeServer: () -> Unit,
    vm: PairingViewModel = hiltViewModel(key = "pairing:${server.value}"),
) {
    val state by vm.state.collectAsStateWithLifecycle()
    val activity = LocalActivity.current
    LifecycleStartEffect(server) {
        vm.ensureStarted(server)
        onStopOrDispose { if (activity?.isChangingConfigurations != true) vm.pause() }
    }
    PairingContent(server, state, keptKey, PairingActions({ vm.start(server) }, onRetryKey, onChangeServer))
}

/** What the pairing screen can ask for. */
internal data class PairingActions(
    val onNewCode: () -> Unit,
    val onRetryKey: () -> Unit,
    val onChangeServer: () -> Unit,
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
    keptKey: Boolean,
    actions: PairingActions,
) {
    val focus = rememberInitialFocus(state::class)
    ScreenColumn {
        Title(stringResource(R.string.pairing_title))
        if (server.isCleartext) Body(stringResource(R.string.pairing_cleartext_warning), Color(0xFFFBBF24))
        when (state) {
            PairingState.Idle, PairingState.Starting, PairingState.Approved -> Body(stringResource(R.string.pairing_starting))
            is PairingState.AwaitingApproval -> AwaitingApproval(state)
            PairingState.Expired -> ErrorLine(stringResource(R.string.pairing_expired))
            PairingState.Denied -> ErrorLine(stringResource(R.string.pairing_denied))
            is PairingState.Failed -> ErrorLine(stringResource(R.string.pairing_failed, errorText(state.error)))
        }
        Actions {
            val terminal = state is PairingState.Expired || state is PairingState.Denied || state is PairingState.Failed
            if (terminal) TextButton(stringResource(R.string.pairing_new_code), actions.onNewCode, Modifier.focusRequester(focus))
            if (keptKey) TextButton(stringResource(R.string.pairing_retry_saved), actions.onRetryKey)
            TextButton(
                stringResource(R.string.change_server),
                actions.onChangeServer,
                if (terminal) Modifier else Modifier.focusRequester(focus),
            )
        }
    }
}

@Composable
private fun AwaitingApproval(s: PairingState.AwaitingApproval) {
    Row(horizontalArrangement = Arrangement.spacedBy(48.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.width(520.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Body(stringResource(R.string.pairing_open))
            Text(s.verificationUrl, style = MaterialTheme.typography.titleLarge, color = MaterialTheme.colorScheme.primary)
            Body(stringResource(R.string.pairing_enter_code))
            Text(s.userCode, style = MaterialTheme.typography.displayMedium, color = MaterialTheme.colorScheme.onBackground)
            Body(stringResource(R.string.pairing_expires, s.secondsRemaining / 60, s.secondsRemaining % 60))
            if (s.retrying) ErrorLine(stringResource(R.string.pairing_retrying))
        }
        Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(8.dp)) {
            QrImage(s.verificationUrl, Modifier.width(220.dp))
            Body(stringResource(R.string.pairing_scan))
        }
    }
}
