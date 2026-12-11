package io.github.lgldsilva.jackui.tv.ui

import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.res.stringResource
import androidx.hilt.lifecycle.viewmodel.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.ui.common.MessageScreen
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.errorText
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus
import io.github.lgldsilva.jackui.tv.ui.pairing.PairingScreen
import io.github.lgldsilva.jackui.tv.ui.pin.PinScreen
import io.github.lgldsilva.jackui.tv.ui.setup.ServerSetupScreen
import io.github.lgldsilva.jackui.tv.ui.shell.HomeShell

/** Routes on the session state: setup → pairing (→ PIN) → shell. */
@Composable
fun AppRoot(vm: SessionViewModel = hiltViewModel()) {
    val state by vm.state.collectAsStateWithLifecycle()
    when (val s = state) {
        SessionState.Loading -> {
            MessageScreen(stringResource(R.string.loading))
        }

        SessionState.NoServer -> {
            ServerSetupScreen()
        }

        is SessionState.Unpaired -> {
            PairingScreen(server = s.server, keptKey = s.keptKey, onRetryKey = vm::retry, onChangeServer = vm::forgetServer)
        }

        is SessionState.PinRequired -> {
            PinScreen(s, onSubmit = vm::submitPin, onRetry = vm::retry, onChangeServer = vm::forgetServer)
        }

        is SessionState.Authenticated -> {
            HomeShell(s, onLogout = vm::logout, onChangeServer = vm::forgetServer)
        }

        is SessionState.Unavailable, is SessionState.StorageUnavailable, is SessionState.AccountInactive -> {
            SessionStatusScreen(s, onRetry = vm::retry, onLogout = vm::logout, onChangeServer = vm::forgetServer)
        }
    }
}

/**
 * The session's dead ends: server unreachable / local storage failing (Retry first) or the account
 * pending/disabled (Log out first); every one offers Change server. Other states draw nothing.
 */
@Composable
internal fun SessionStatusScreen(
    state: SessionState,
    onRetry: () -> Unit,
    onLogout: () -> Unit,
    onChangeServer: () -> Unit,
) {
    val focus = rememberInitialFocus(state)
    val (title, detail) =
        when (state) {
            is SessionState.Unavailable -> stringResource(R.string.unavailable_title, state.server.value) to errorText(state.error)
            is SessionState.StorageUnavailable -> stringResource(R.string.error_local) to null
            is SessionState.AccountInactive -> stringResource(R.string.inactive_title) to null
            else -> return
        }
    MessageScreen(title, detail) {
        if (state is SessionState.AccountInactive) {
            TextButton(stringResource(R.string.logout), onLogout, Modifier.focusRequester(focus))
        } else {
            TextButton(stringResource(R.string.retry), onRetry, Modifier.focusRequester(focus))
        }
        TextButton(stringResource(R.string.change_server), onChangeServer)
    }
}
