package io.github.lgldsilva.jackui.tv.ui.setup

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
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
import io.github.lgldsilva.jackui.tv.core.setup.SetupError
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

/** Server Setup: type an address or pick one found over mDNS. */
@Composable
fun ServerSetupScreen(vm: ServerSetupViewModel = hiltViewModel()) {
    val state by vm.state.collectAsStateWithLifecycle()
    DisposableEffect(Unit) {
        vm.startDiscovery()
        onDispose { vm.stopDiscovery() }
    }
    val focus = rememberInitialFocus()
    ScreenColumn {
        Title(stringResource(R.string.setup_title))
        TvTextField(
            value = state.input,
            onValueChange = vm::onInputChange,
            placeholder = stringResource(R.string.setup_hint),
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Go, autoCorrectEnabled = false),
            onDone = vm::connectInput,
            modifier = Modifier.focusRequester(focus),
        )
        Actions {
            TextButton(
                text = stringResource(if (state.connecting) R.string.setup_connecting else R.string.setup_connect),
                onClick = vm::connectInput,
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
                Button(onClick = { vm.connect(server.url) }, enabled = !state.connecting) {
                    Column {
                        Text(server.name, style = MaterialTheme.typography.titleMedium)
                        Text(server.url.value, style = MaterialTheme.typography.bodySmall)
                    }
                }
            }
        }
    }
}
