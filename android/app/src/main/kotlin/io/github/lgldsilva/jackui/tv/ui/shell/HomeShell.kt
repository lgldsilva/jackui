package io.github.lgldsilva.jackui.tv.ui.shell

import android.os.SystemClock
import androidx.activity.compose.BackHandler
import androidx.activity.compose.LocalActivity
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
import androidx.compose.runtime.saveable.rememberSaveable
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

private enum class Destination(
    @param:StringRes val label: Int,
) {
    HOME(R.string.nav_home),
    SEARCH(R.string.nav_search),
    SETTINGS(R.string.nav_settings),
}

private const val EXIT_WINDOW_MS = 2_000L

/**
 * Signed-in shell: a D-pad side rail (its own focus group) + content. Back
 * returns to Home; on Home, a second Back within 2 s exits. Home/Search are
 * placeholders until slice 2.
 */
@Composable
fun HomeShell(
    state: SessionState.Authenticated,
    onLogout: () -> Unit,
    onChangeServer: () -> Unit,
) {
    var dest by rememberSaveable { mutableStateOf(Destination.HOME) }
    var lastBack by remember { mutableLongStateOf(0L) }
    var exitHint by remember { mutableStateOf(false) }
    val activity = LocalActivity.current
    BackHandler {
        if (dest != Destination.HOME) {
            dest = Destination.HOME
            return@BackHandler
        }
        val now = SystemClock.uptimeMillis()
        if (now - lastBack < EXIT_WINDOW_MS) activity?.finish() else exitHint = true
        lastBack = now
    }
    LaunchedEffect(exitHint) {
        if (exitHint) {
            delay(EXIT_WINDOW_MS)
            exitHint = false
        }
    }
    val focus = rememberInitialFocus()
    Row(Modifier.fillMaxSize().background(MaterialTheme.colorScheme.background)) {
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
                TextButton(stringResource(d.label), { dest = d }, mod)
            }
        }
        Box(Modifier.fillMaxSize().padding(32.dp)) {
            Column(verticalArrangement = Arrangement.spacedBy(16.dp)) {
                Title(stringResource(dest.label))
                when (dest) {
                    Destination.HOME -> Body(stringResource(R.string.placeholder_home))
                    Destination.SEARCH -> Body(stringResource(R.string.placeholder_search))
                    Destination.SETTINGS -> SettingsPane(state, onLogout, onChangeServer)
                }
                if (exitHint) Body(stringResource(R.string.exit_hint), MaterialTheme.colorScheme.primary)
            }
        }
    }
}

@Composable
private fun SettingsPane(
    state: SessionState.Authenticated,
    onLogout: () -> Unit,
    onChangeServer: () -> Unit,
) {
    Body(stringResource(R.string.settings_server, state.server.value))
    val user = state.user
    Body(if (user != null) stringResource(R.string.settings_user, user.username) else stringResource(R.string.settings_open))
    if (!state.open) TextButton(stringResource(R.string.logout), onLogout)
    TextButton(stringResource(R.string.change_server), onChangeServer)
}
