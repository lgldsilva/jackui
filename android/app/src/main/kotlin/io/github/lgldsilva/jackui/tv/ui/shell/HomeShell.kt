package io.github.lgldsilva.jackui.tv.ui.shell

import androidx.activity.compose.LocalActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.tv.material3.MaterialTheme
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.player.PlaybackResult
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.ui.adaptive.dimens
import io.github.lgldsilva.jackui.tv.ui.adaptive.touchSafeArea
import io.github.lgldsilva.jackui.tv.ui.details.DetailsScreen
import io.github.lgldsilva.jackui.tv.ui.home.HomeScreen
import io.github.lgldsilva.jackui.tv.ui.player.PlayerScreen
import io.github.lgldsilva.jackui.tv.ui.search.SearchScreen

/**
 * Signed-in shell: a D-pad side rail (a bottom bar on a phone) + content, and a
 * stack of full-screen pages (Details → Player) above it. Back pops a page,
 * then returns to Home; on Home, a second Back within 2 s exits. Each tab
 * keeps its scroll/focus state while another tab or a page is shown.
 */
@Composable
fun HomeShell(
    state: SessionState.Authenticated,
    onLogout: () -> Unit,
    onChangeServer: () -> Unit,
    onProfiles: () -> Unit = {},
) {
    var dest by rememberSaveable { mutableStateOf(Destination.HOME) }
    var pages by rememberSaveable(stateSaver = PageStackSaver) { mutableStateOf(emptyList<Page>()) }
    // Where the last player left off: Details shows the new resume point without re-adding the torrent.
    var lastPlayback by remember { mutableStateOf<PlaybackResult?>(null) }
    var searchSeed by remember { mutableStateOf<String?>(null) }
    val tabs = rememberSaveableStateHolder()
    val pop = { pages = pages.dropLast(1) }
    val activity = LocalActivity.current
    val exitHint =
        doubleBackToExit(
            atRoot = dest == Destination.HOME && pages.isEmpty(),
            toRoot = { if (pages.isNotEmpty()) pop() else dest = Destination.HOME },
            onExit = { activity?.finish() },
        )
    val open: (DetailsTarget) -> Unit = { pages = pages + Page.Details(it) }
    DeepLinkEffect(onOpen = { pages = it })
    val background = Modifier.fillMaxSize().background(MaterialTheme.colorScheme.background).touchSafeArea()
    when (val top = pages.lastOrNull()) {
        is Page.Details -> {
            Box(background.padding(horizontal = dimens.screenHorizontal, vertical = dimens.screenVertical)) {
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
            ShellFrame(dest, exitHint, onSelect = { dest = it }) {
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
                            SettingsPane(state, onLogout, onChangeServer, onProfiles)
                        }
                    }
                }
            }
        }
    }
}
