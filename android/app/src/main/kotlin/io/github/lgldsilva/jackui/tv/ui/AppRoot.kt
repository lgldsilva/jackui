package io.github.lgldsilva.jackui.tv.ui

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.res.stringResource
import androidx.hilt.lifecycle.viewmodel.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.core.session.offersProfiles
import io.github.lgldsilva.jackui.tv.ui.common.MessageScreen
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.errorText
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus
import io.github.lgldsilva.jackui.tv.ui.pairing.PairingScreen
import io.github.lgldsilva.jackui.tv.ui.pin.PinScreen
import io.github.lgldsilva.jackui.tv.ui.profiles.ProfilesScreen
import io.github.lgldsilva.jackui.tv.ui.setup.ServerSetupScreen
import io.github.lgldsilva.jackui.tv.ui.shell.HomeShell

/** Routes on the session state: setup → pairing (→ PIN) → shell. */
@Composable
fun AppRoot(vm: SessionViewModel = hiltViewModel()) {
    val state by vm.state.collectAsStateWithLifecycle()
    val profilesOpen by vm.profilesOpen.collectAsStateWithLifecycle()
    val stores: ProfileStores = viewModel()
    // Signed out / server forgotten: the last profile's ViewModels must not linger in memory.
    LaunchedEffect(state) { if (state is SessionState.NoServer || (state as? SessionState.Unpaired)?.adding == false) stores.clear() }
    if (profilesOpen && state.offersProfiles) {
        ProfilesScreen(onPick = vm::pickProfile, onClose = vm::closeProfiles)
        return
    }
    when (val s = state) {
        SessionState.Loading -> {
            MessageScreen(stringResource(R.string.loading))
        }

        SessionState.NoServer -> {
            ServerSetupScreen()
        }

        is SessionState.Unpaired -> {
            PairingScreen(s, onRetryKey = vm::retry, onChangeServer = vm::forgetServer, onSwitchProfile = vm::openProfiles)
        }

        is SessionState.PinRequired -> {
            PinScreen(
                s,
                onSubmit = vm::submitPin,
                onRetry = vm::retry,
                onChangeServer = vm::forgetServer,
                onSwitchProfile = vm::openProfiles,
            )
        }

        is SessionState.Authenticated -> {
            // One ViewModel scope (and one shell state) per server + profile: nothing carries over a
            // switch or a server change (user ids repeat across servers; open servers have none).
            val profile = "${s.server.value}#${s.user?.id ?: OPEN_PROFILE}"
            ProfileScope(profile) {
                key(profile) { HomeShell(s, onLogout = vm::logout, onChangeServer = vm::forgetServer, onProfiles = vm::openProfiles) }
            }
        }

        is SessionState.Unavailable, is SessionState.StorageUnavailable, is SessionState.AccountInactive -> {
            SessionStatusScreen(
                s,
                onRetry = vm::retry,
                onLogout = vm::logout,
                onChangeServer = vm::forgetServer,
                onSwitchProfile = vm::openProfiles,
            )
        }
    }
}

private const val OPEN_PROFILE = -1L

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
    onSwitchProfile: () -> Unit = {},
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
            // The other profiles stored here still work: switching comes first, Log out (which
            // forgets every profile on the TV) is never the button a stray OK lands on.
            if (state.canSwitch) TextButton(stringResource(R.string.profiles_switch), onSwitchProfile, Modifier.focusRequester(focus))
            TextButton(stringResource(R.string.logout), onLogout, if (state.canSwitch) Modifier else Modifier.focusRequester(focus))
        } else {
            TextButton(stringResource(R.string.retry), onRetry, Modifier.focusRequester(focus))
        }
        TextButton(stringResource(R.string.change_server), onChangeServer)
    }
}
