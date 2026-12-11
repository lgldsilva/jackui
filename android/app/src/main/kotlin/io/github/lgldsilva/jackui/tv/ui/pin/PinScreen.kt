package io.github.lgldsilva.jackui.tv.ui.pin

import androidx.compose.foundation.layout.width
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.ui.common.Actions
import io.github.lgldsilva.jackui.tv.ui.common.ErrorLine
import io.github.lgldsilva.jackui.tv.ui.common.ScreenColumn
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.Title
import io.github.lgldsilva.jackui.tv.ui.common.TvTextField
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus

private const val MAX_PIN = 12

/** Profile PIN prompt (a paired profile may require one on every session). */
@Composable
fun PinScreen(
    state: SessionState.PinRequired,
    onSubmit: (String) -> Unit,
    onRetry: () -> Unit,
    onChangeServer: () -> Unit,
    onSwitchProfile: () -> Unit = {},
) {
    var pin by remember(state) { mutableStateOf("") }
    val focus = rememberInitialFocus(state)
    // Down from the field goes to the action that moves on (Continue; Retry while locked), never to
    // whichever button happens to sit nearest the field's centre (that could be Change server).
    val next = remember { FocusRequester() }
    val submit = {
        if (pin.isNotEmpty() && !state.locked) {
            onSubmit(pin)
            pin = "" // a repeated wrong PIN yields an equal state; never resubmit it by accident
        }
    }
    ScreenColumn {
        Title(stringResource(R.string.pin_title, state.username.orEmpty()))
        TvTextField(
            value = pin,
            onValueChange = { v -> pin = v.filter(Char::isDigit).take(MAX_PIN) },
            placeholder = stringResource(R.string.pin_hint),
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.NumberPassword, imeAction = ImeAction.Done),
            onDone = submit,
            modifier = Modifier.width(320.dp).focusRequester(focus).focusProperties { down = next },
            visualTransformation = PasswordVisualTransformation(),
        )
        if (state.wrongPin) ErrorLine(stringResource(R.string.pin_wrong))
        if (state.locked) ErrorLine(stringResource(R.string.pin_locked))
        Actions {
            val nextMod = Modifier.focusRequester(next)
            TextButton(stringResource(R.string.pin_submit), submit, if (state.locked) Modifier else nextMod, enabled = !state.locked)
            // The lock is time-bound server-side; retry re-asks once it lifts.
            if (state.locked) TextButton(stringResource(R.string.retry), onRetry, nextMod)
            // Another profile stored on this TV: no need to know this one's PIN.
            if (state.canSwitch) TextButton(stringResource(R.string.profiles_switch), onSwitchProfile)
            TextButton(stringResource(R.string.change_server), onChangeServer)
        }
    }
}
