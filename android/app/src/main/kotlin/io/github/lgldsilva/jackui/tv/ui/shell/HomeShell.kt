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
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.tv.material3.MaterialTheme
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.player.PlaybackResult
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.ui.common.Body
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.Title
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus
import io.github.lgldsilva.jackui.tv.ui.details.DetailsScreen
import io.github.lgldsilva.jackui.tv.ui.home.HomeScreen
import io.github.lgldsilva.jackui.tv.ui.player.PlayerScreen
import io.github.lgldsilva.jackui.tv.ui.search.SearchScreen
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
 * Signed-in shell: a D-pad side rail (its own focus group) + content, and a
 * stack of full-screen pages (Details → Player) above it. Back pops a page,
 * then returns to Home; on Home, a second Back within 2 s exits. Each tab
 * keeps its scroll/focus state while another tab or a page is shown.
 */
@Composable
fun HomeShell(
    state: SessionState.Authenticated,
    onLogout: () -> Unit,
    onChangeServer: () -> Unit,
) {
    var dest by rememberSaveable { mutableStateOf(Destination.HOME) }
    var pages by rememberSaveable(stateSaver = PageStackSaver) { mutableStateOf(emptyList<Page>()) }
    // Where the last player left off: Details shows the new resume point without re-adding the torrent.
    var lastPlayback by remember { mutableStateOf<PlaybackResult?>(null) }
    var searchSeed by remember { mutableStateOf<String?>(null) }
    val tabs = rememberSaveableStateHolder()
    val pop = { pages = pages.dropLast(1) }
    val exitHint =
        doubleBackToExit(atRoot = dest == Destination.HOME && pages.isEmpty()) {
            if (pages.isNotEmpty()) pop() else dest = Destination.HOME
        }
    val open: (DetailsTarget) -> Unit = { pages = pages + Page.Details(it) }
    val background = Modifier.fillMaxSize().background(MaterialTheme.colorScheme.background)
    when (val top = pages.lastOrNull()) {
        is Page.Details -> {
            Box(background.padding(horizontal = 58.dp, vertical = 32.dp)) {
                DetailsScreen(top.target, lastPlayback, onPlay = { pages = pages + Page.Player(it) }, onBack = pop)
            }
        }

        is Page.Player -> {
            PlayerScreen(top.request, onExit = {
                lastPlayback = it
                pop()
            }, onCheckpoint = { result ->
                // Saved state then restores the player where it was, not where it started.
                val current = pages.lastOrNull() as? Page.Player
                if (current != null && current.request.sameFile(top.request)) {
                    pages = pages.dropLast(1) + Page.Player(current.request.copy(startSeconds = result.resumeSeconds))
                }
            })
        }

        null -> {
            Row(background) {
                Rail { dest = it }
                Box(Modifier.fillMaxSize().padding(32.dp)) {
                    Column(verticalArrangement = Arrangement.spacedBy(16.dp)) {
                        Title(stringResource(dest.label))
                        if (exitHint) Body(stringResource(R.string.exit_hint), MaterialTheme.colorScheme.primary)
                        tabs.SaveableStateProvider(dest.name) {
                            when (dest) {
                                Destination.HOME -> {
                                    HomeScreen(state.server, onOpen = open, onSearch = {
                                        searchSeed = it
                                        dest = Destination.SEARCH
                                    })
                                }

                                Destination.SEARCH -> {
                                    SearchScreen(searchSeed, onSeedConsumed = { searchSeed = null }, onOpen = open)
                                }

                                Destination.SETTINGS -> {
                                    SettingsPane(state, onLogout, onChangeServer)
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

/** Back away from the root → [toRoot]; at the root, Back twice within the window finishes the activity. Returns "show the hint". */
@Composable
private fun doubleBackToExit(
    atRoot: Boolean,
    toRoot: () -> Unit,
): Boolean {
    var lastBack by remember { mutableLongStateOf(0L) }
    var hint by remember { mutableStateOf(false) }
    val activity = LocalActivity.current
    BackHandler {
        if (!atRoot) {
            toRoot()
            return@BackHandler
        }
        val now = SystemClock.uptimeMillis()
        if (now - lastBack < EXIT_WINDOW_MS) activity?.finish() else hint = true
        lastBack = now
    }
    LaunchedEffect(hint) {
        if (hint) {
            delay(EXIT_WINDOW_MS)
            hint = false
        }
    }
    return hint
}

@Composable
private fun Rail(onSelect: (Destination) -> Unit) {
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
