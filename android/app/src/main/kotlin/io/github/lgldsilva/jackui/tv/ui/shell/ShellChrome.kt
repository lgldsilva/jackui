package io.github.lgldsilva.jackui.tv.ui.shell

import android.os.SystemClock
import androidx.activity.compose.BackHandler
import androidx.annotation.StringRes
import androidx.compose.foundation.background
import androidx.compose.foundation.focusGroup
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.tv.material3.MaterialTheme
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.ui.common.Body
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.Title
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus
import kotlinx.coroutines.delay

// The shell's chrome (side rail, Settings, Back handling) without the
// Hilt-backed tab contents, so D-pad/Back behaviour is testable on the JVM.

internal enum class Destination(
    @param:StringRes val label: Int,
) {
    HOME(R.string.nav_home),
    SEARCH(R.string.nav_search),
    SETTINGS(R.string.nav_settings),
}

internal const val EXIT_WINDOW_MS = 2_000L

/**
 * Back away from the root → [toRoot]; at the root, a first Back shows the
 * hint and a second one within [EXIT_WINDOW_MS] calls [onExit]. Returns
 * "show the hint" (it hides itself once the window is over).
 */
@Composable
internal fun doubleBackToExit(
    atRoot: Boolean,
    toRoot: () -> Unit,
    onExit: () -> Unit,
    now: () -> Long = SystemClock::uptimeMillis,
): Boolean {
    var lastBack by remember { mutableLongStateOf(Long.MIN_VALUE) }
    var hint by remember { mutableStateOf(false) }
    BackHandler {
        if (!atRoot) {
            toRoot()
            return@BackHandler
        }
        val t = now()
        if (lastBack != Long.MIN_VALUE && t - lastBack < EXIT_WINDOW_MS) onExit() else hint = true
        lastBack = t
    }
    LaunchedEffect(hint) {
        if (hint) {
            delay(EXIT_WINDOW_MS)
            hint = false
        }
    }
    return hint
}

/** Side rail (its own focus group, Home focused first) + the current tab's title, the exit hint and [content]. */
@Composable
internal fun ShellFrame(
    dest: Destination,
    exitHint: Boolean,
    onSelect: (Destination) -> Unit,
    content: @Composable () -> Unit,
) {
    Row(Modifier.fillMaxSize().background(MaterialTheme.colorScheme.background)) {
        NavRail(onSelect)
        Box(Modifier.fillMaxSize().padding(32.dp)) {
            Column(verticalArrangement = Arrangement.spacedBy(16.dp)) {
                Title(stringResource(dest.label))
                if (exitHint) Body(stringResource(R.string.exit_hint), MaterialTheme.colorScheme.primary)
                content()
            }
        }
    }
}

@Composable
private fun NavRail(onSelect: (Destination) -> Unit) {
    val focus = rememberInitialFocus()
    Column(
        Modifier
            .width(220.dp)
            .fillMaxHeight()
            .padding(24.dp)
            .focusGroup(),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Destination.entries.forEach { d ->
            val mod = if (d == Destination.HOME) Modifier.focusRequester(focus) else Modifier
            TextButton(stringResource(d.label), { onSelect(d) }, mod)
        }
    }
}

/** Server + signed-in user; profiles and Logout only on servers with auth (an open server has nothing to forget but the server). */
@Composable
internal fun SettingsPane(
    state: SessionState.Authenticated,
    onLogout: () -> Unit,
    onChangeServer: () -> Unit,
    onProfiles: () -> Unit = {},
) {
    Body(stringResource(R.string.settings_server, state.server.value))
    val user = state.user
    Body(if (user != null) stringResource(R.string.settings_user, user.username) else stringResource(R.string.settings_open))
    if (!state.open) {
        TextButton(stringResource(R.string.profiles_switch), onProfiles)
        TextButton(stringResource(R.string.logout), onLogout)
    }
    TextButton(stringResource(R.string.change_server), onChangeServer)
}
