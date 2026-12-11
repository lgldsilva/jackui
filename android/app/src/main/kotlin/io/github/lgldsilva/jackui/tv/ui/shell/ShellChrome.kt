package io.github.lgldsilva.jackui.tv.ui.shell

import android.os.SystemClock
import androidx.activity.compose.BackHandler
import androidx.annotation.StringRes
import androidx.compose.foundation.background
import androidx.compose.foundation.focusGroup
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.movableContentOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.isTraversalGroup
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.tv.material3.Button
import androidx.tv.material3.ButtonDefaults
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.OutlinedButtonDefaults
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.ui.adaptive.LocalFormFactor
import io.github.lgldsilva.jackui.tv.ui.adaptive.dimens
import io.github.lgldsilva.jackui.tv.ui.adaptive.touchSafeArea
import io.github.lgldsilva.jackui.tv.ui.common.Body
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.Title
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus
import io.github.lgldsilva.jackui.tv.ui.common.tapToClick
import kotlinx.coroutines.delay

// The shell's chrome (side rail / bottom bar, Settings, Back handling) without the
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

/**
 * The signed-in frame: the current tab's title, the exit hint and [content],
 * with the navigation beside it — a side rail (its own focus group, Home
 * focused first) on TV and wide touch screens, a bottom bar on a phone, where
 * a rail would squeeze the content into a strip.
 */
@Composable
internal fun ShellFrame(
    dest: Destination,
    exitHint: Boolean,
    onSelect: (Destination) -> Unit,
    content: @Composable () -> Unit,
) {
    val background = Modifier.fillMaxSize().background(MaterialTheme.colorScheme.background).touchSafeArea()
    // Rotating a phone flips bottom bar ⇄ rail: the tab moves with its state (scroll, fields) instead of starting over.
    val tab = remember { movableContentOf { d: Destination, hint: Boolean, c: @Composable () -> Unit -> TabContent(d, hint, c) } }
    if (LocalFormFactor.current.bottomNavigation) {
        Column(background) {
            Box(Modifier.weight(1f).fillMaxWidth().padding(horizontal = dimens.screenHorizontal, vertical = dimens.screenVertical)) {
                tab(dest, exitHint, content)
            }
            BottomBar(dest, onSelect)
        }
    } else {
        Row(background) {
            NavRail(onSelect)
            Box(Modifier.fillMaxSize().padding(if (LocalFormFactor.current.touch) dimens.screenVertical else 32.dp)) {
                tab(dest, exitHint, content)
            }
        }
    }
}

@Composable
private fun TabContent(
    dest: Destination,
    exitHint: Boolean,
    content: @Composable () -> Unit,
) {
    Column(verticalArrangement = Arrangement.spacedBy(dimens.gap)) {
        Title(stringResource(dest.label))
        if (exitHint) Body(stringResource(R.string.exit_hint), MaterialTheme.colorScheme.primary)
        content()
    }
}

@Composable
private fun NavRail(onSelect: (Destination) -> Unit) {
    val focus = rememberInitialFocus()
    Column(
        Modifier
            .width(if (LocalFormFactor.current.touch) 180.dp else 220.dp)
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

/** Phone navigation: one equal-width item per tab, the current one filled. */
@Composable
private fun BottomBar(
    dest: Destination,
    onSelect: (Destination) -> Unit,
) {
    Row(
        Modifier
            .fillMaxWidth()
            .background(MaterialTheme.colorScheme.surface)
            .padding(horizontal = 8.dp, vertical = 6.dp)
            .focusGroup()
            .semantics { isTraversalGroup = true },
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Destination.entries.forEach { d ->
            val selected = d == dest
            val source = remember { MutableInteractionSource() }
            Button(
                onClick = { onSelect(d) },
                modifier =
                    Modifier
                        .weight(1f)
                        .tapToClick(source) { onSelect(d) }
                        .semantics { this.selected = selected },
                colors = if (selected) ButtonDefaults.colors() else OutlinedButtonDefaults.colors(),
                border = if (selected) ButtonDefaults.border() else OutlinedButtonDefaults.border(),
                interactionSource = source,
            ) {
                Text(stringResource(d.label), maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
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
