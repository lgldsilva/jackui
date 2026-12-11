package io.github.lgldsilva.jackui.tv.ui.setup

import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.hilt.lifecycle.viewmodel.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.tv.material3.Button
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.setup.SetupError
import io.github.lgldsilva.jackui.tv.core.setup.SetupState
import io.github.lgldsilva.jackui.tv.ui.common.Actions
import io.github.lgldsilva.jackui.tv.ui.common.Body
import io.github.lgldsilva.jackui.tv.ui.common.ErrorLine
import io.github.lgldsilva.jackui.tv.ui.common.ScreenColumn
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.Title
import io.github.lgldsilva.jackui.tv.ui.common.TvTextField
import io.github.lgldsilva.jackui.tv.ui.common.errorText
import io.github.lgldsilva.jackui.tv.ui.common.messageRes
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus
import io.github.lgldsilva.jackui.tv.ui.common.tapToClick

/** Server Setup: type an address or pick one found over mDNS. */
@Composable
fun ServerSetupScreen(vm: ServerSetupViewModel = hiltViewModel()) {
    val state by vm.state.collectAsStateWithLifecycle()
    DisposableEffect(Unit) {
        vm.startDiscovery()
        onDispose { vm.stopDiscovery() }
    }
    ServerSetupContent(state, SetupActions(vm::onInputChange, vm::connectInput, vm::connect))
}

/** What the setup screen can ask for (the view model in the app, recorders in UI tests). */
internal data class SetupActions(
    val onInputChange: (String) -> Unit,
    val onConnectInput: () -> Unit,
    val onConnect: (ServerUrl) -> Unit,
)

/**
 * Stateless setup screen. D-pad: the address field has the initial focus,
 * down reaches Connect and then the discovered servers.
 */
@Composable
internal fun ServerSetupContent(
    state: SetupState,
    actions: SetupActions,
) {
    val focus = rememberInitialFocus()
    ScreenColumn {
        Title(stringResource(R.string.setup_title))
        TvTextField(
            value = state.input,
            onValueChange = actions.onInputChange,
            placeholder = stringResource(R.string.setup_hint),
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Go, autoCorrectEnabled = false),
            onDone = actions.onConnectInput,
            modifier = Modifier.focusRequester(focus),
        )
        Actions {
            TextButton(
                text = stringResource(if (state.connecting) R.string.setup_connecting else R.string.setup_connect),
                onClick = actions.onConnectInput,
                enabled = !state.connecting,
            )
        }
        when (val e = state.error) {
            is SetupError.InvalidUrl -> ErrorLine(stringResource(e.reason.messageRes()))
            is SetupError.Unreachable -> ErrorLine(errorText(e.error))
            is SetupError.Local -> ErrorLine(errorText(e.error))
            null -> Unit
        }
        Body(stringResource(R.string.setup_discovered), MaterialTheme.colorScheme.primary)
        if (state.discovered.isEmpty()) {
            Body(stringResource(if (state.discovering) R.string.setup_searching else R.string.setup_none_found))
        }
        LazyColumn(Modifier.fillMaxWidth().heightIn(max = 240.dp)) {
            items(state.discovered, key = { it.url.value }) { server ->
                val source = remember { MutableInteractionSource() }
                val connect = { actions.onConnect(server.url) }
                Button(
                    onClick = connect,
                    enabled = !state.connecting,
                    modifier = Modifier.tapToClick(source, enabled = !state.connecting, onClick = connect),
                    interactionSource = source,
                ) {
                    Column {
                        Text(server.name, style = MaterialTheme.typography.titleMedium)
                        Text(server.url.value, style = MaterialTheme.typography.bodySmall)
                    }
                }
            }
        }
    }
}
