package io.github.lgldsilva.jackui.tv.ui.common

import androidx.annotation.StringRes
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp
import androidx.tv.material3.Button
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.ErrorKind
import io.github.lgldsilva.jackui.tv.core.api.errorKind
import io.github.lgldsilva.jackui.tv.core.server.ServerUrlError
import io.github.lgldsilva.jackui.tv.ui.adaptive.LocalFormFactor
import io.github.lgldsilva.jackui.tv.ui.adaptive.dimens
import io.github.lgldsilva.jackui.tv.ui.adaptive.touchSafeArea

@StringRes
fun ErrorKind.messageRes(): Int =
    when (this) {
        ErrorKind.UNKNOWN_HOST -> R.string.error_unknown_host
        ErrorKind.NETWORK -> R.string.error_network
        ErrorKind.TLS -> R.string.error_tls
        ErrorKind.TIMEOUT -> R.string.error_timeout
        ErrorKind.REDIRECT -> R.string.error_redirect
        ErrorKind.RATE_LIMITED -> R.string.error_rate_limited
        ErrorKind.NOT_FOUND -> R.string.error_not_found
        ErrorKind.SERVER -> R.string.error_server
        ErrorKind.PROTOCOL -> R.string.error_protocol
        ErrorKind.UNAUTHORIZED -> R.string.error_unauthorized
        ErrorKind.LOCAL -> R.string.error_local
    }

@StringRes
fun ServerUrlError.messageRes(): Int =
    when (this) {
        ServerUrlError.EMPTY -> R.string.url_error_empty
        ServerUrlError.TOO_LONG -> R.string.url_error_too_long
        ServerUrlError.CONTROL_CHARACTERS -> R.string.url_error_control
        ServerUrlError.WHITESPACE -> R.string.url_error_whitespace
        ServerUrlError.UNSUPPORTED_SCHEME -> R.string.url_error_scheme
        ServerUrlError.CREDENTIALS -> R.string.url_error_credentials
        ServerUrlError.QUERY_OR_FRAGMENT -> R.string.url_error_query
        ServerUrlError.MALFORMED -> R.string.url_error_malformed
    }

@Composable
fun errorText(error: Throwable): String = stringResource(errorKind(error).messageRes())

/**
 * Requests focus once the composable is laid out (initial focus per screen).
 * Touch layouts skip it: a finger picks what it wants, and a focused button
 * (or a text field popping the keyboard) on arrival only gets in the way; a
 * keyboard's first arrow key still enters the screen.
 */
@Composable
fun rememberInitialFocus(key: Any? = Unit): FocusRequester {
    val requester = remember { FocusRequester() }
    val touch = LocalFormFactor.current.touch
    LaunchedEffect(key) { if (!touch) runCatching { requester.requestFocus() } }
    return requester
}

/** Full-screen padded column used by the session screens; scrolls on touch layouts (a phone may not fit it). */
@Composable
fun ScreenColumn(content: @Composable () -> Unit) {
    val d = dimens
    val scroll = if (LocalFormFactor.current.touch) Modifier.verticalScroll(rememberScrollState()) else Modifier
    Box(
        Modifier
            .fillMaxSize()
            .background(MaterialTheme.colorScheme.background)
            .touchSafeArea()
            .then(scroll)
            .padding(horizontal = d.screenHorizontal, vertical = d.screenVertical),
    ) {
        Column(verticalArrangement = Arrangement.spacedBy(d.gap)) { content() }
    }
}

@Composable
fun Title(text: String) {
    Text(text, style = MaterialTheme.typography.headlineMedium, color = MaterialTheme.colorScheme.onBackground)
}

@Composable
fun Body(
    text: String,
    color: Color = MaterialTheme.colorScheme.onBackground,
) {
    Text(text, style = MaterialTheme.typography.bodyLarge, color = color)
}

@Composable
fun ErrorLine(text: String) {
    Text(text, style = MaterialTheme.typography.bodyLarge, color = Color(0xFFF87171))
}

/** D-pad friendly single-line text field (tv-material has none): highlighted border when focused. */
@Composable
fun TvTextField(
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    keyboardOptions: KeyboardOptions,
    onDone: () -> Unit,
    modifier: Modifier = Modifier,
    visualTransformation: VisualTransformation = VisualTransformation.None,
) {
    var focused by remember { mutableStateOf(false) }
    val borderColor = if (focused) MaterialTheme.colorScheme.primary else Color(0xFF4B5563)
    BasicTextField(
        value = value,
        onValueChange = onValueChange,
        singleLine = true,
        keyboardOptions = keyboardOptions,
        keyboardActions = KeyboardActions(onAny = { onDone() }),
        visualTransformation = visualTransformation,
        textStyle = MaterialTheme.typography.titleMedium.copy(color = MaterialTheme.colorScheme.onSurface),
        cursorBrush = SolidColor(MaterialTheme.colorScheme.primary),
        modifier =
            modifier
                .fillMaxWidth()
                .onFocusChanged { focused = it.isFocused }
                .border(2.dp, borderColor, RoundedCornerShape(8.dp))
                .background(MaterialTheme.colorScheme.surface, RoundedCornerShape(8.dp))
                .padding(horizontal = 16.dp, vertical = 12.dp),
        decorationBox = { inner ->
            if (value.isEmpty()) Text(placeholder, color = Color(0xFF9CA3AF), style = MaterialTheme.typography.titleMedium)
            inner()
        },
    )
}

/** A row of actions; on touch layouts it wraps onto more lines instead of running off a narrow screen. */
@Composable
fun Actions(content: @Composable () -> Unit) {
    if (LocalFormFactor.current.touch) {
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(12.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
            itemVerticalAlignment = Alignment.CenterVertically,
        ) { content() }
    } else {
        Row(horizontalArrangement = Arrangement.spacedBy(16.dp), verticalAlignment = Alignment.CenterVertically) { content() }
    }
}

/** tv-material Button that also clicks on a tap ([tapToClick]). */
@Composable
fun TextButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    val source = remember { MutableInteractionSource() }
    Button(
        onClick = onClick,
        modifier = modifier.tapToClick(source, enabled, onClick),
        enabled = enabled,
        interactionSource = source,
    ) { Text(text) }
}

/** Message + actions (Unavailable / AccountInactive / Loading). */
@Composable
fun MessageScreen(
    title: String,
    detail: String? = null,
    actions: @Composable () -> Unit = {},
) {
    ScreenColumn {
        Title(title)
        detail?.let { Body(it) }
        Actions(actions)
    }
}
