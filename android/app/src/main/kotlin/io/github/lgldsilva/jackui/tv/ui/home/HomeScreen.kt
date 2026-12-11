package io.github.lgldsilva.jackui.tv.ui.home

import androidx.annotation.StringRes
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRestorer
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.hilt.lifecycle.viewmodel.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.Favorite
import io.github.lgldsilva.jackui.tv.core.api.LibraryEntry
import io.github.lgldsilva.jackui.tv.core.api.TrendingTitle
import io.github.lgldsilva.jackui.tv.core.catalog.ArtUrls
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.Formats
import io.github.lgldsilva.jackui.tv.core.catalog.HomeRules
import io.github.lgldsilva.jackui.tv.core.catalog.HomeState
import io.github.lgldsilva.jackui.tv.core.catalog.RowState
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.ui.adaptive.LocalFormFactor
import io.github.lgldsilva.jackui.tv.ui.adaptive.dimens
import io.github.lgldsilva.jackui.tv.ui.catalog.FocusMemory
import io.github.lgldsilva.jackui.tv.ui.catalog.HomeViewModel
import io.github.lgldsilva.jackui.tv.ui.catalog.PosterCard
import io.github.lgldsilva.jackui.tv.ui.catalog.rememberFocusMemory
import io.github.lgldsilva.jackui.tv.ui.catalog.restoreFocus
import io.github.lgldsilva.jackui.tv.ui.common.Body
import io.github.lgldsilva.jackui.tv.ui.common.ErrorLine
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.errorText

/**
 * Home: Continue Watching, Trending and Favorites rails. D-pad: up/down moves
 * between rails (each rail restores its last focused card), left/right within
 * a rail; the leftmost card hands focus back to the side rail. On touch
 * layouts the rails scroll sideways under the finger and a tap opens a card.
 */
@Composable
fun HomeScreen(
    server: ServerUrl,
    onOpen: (DetailsTarget) -> Unit,
    onSearch: (String) -> Unit,
    vm: HomeViewModel = hiltViewModel(),
) {
    val state by vm.state.collectAsStateWithLifecycle()
    LaunchedEffect(Unit) { vm.refresh() }
    HomeContent(state, server, HomeActions(onOpen, onSearch, vm::reload))
}

/** What the Home rails can ask for. */
internal data class HomeActions(
    val onOpen: (DetailsTarget) -> Unit,
    val onSearch: (String) -> Unit,
    val onRetry: () -> Unit,
)

/** Stateless Home: the three rails for [state]; an empty / failed rail shows its message (failed: + Retry). */
@Composable
internal fun HomeContent(
    state: HomeState,
    server: ServerUrl,
    actions: HomeActions,
) {
    val memory = rememberFocusMemory()
    LazyColumn(
        Modifier.fillMaxSize(),
        verticalArrangement = Arrangement.spacedBy(if (LocalFormFactor.current.touch) 20.dp else 28.dp),
        contentPadding = PaddingValues(bottom = 48.dp),
    ) {
        item(key = "cw") {
            Rail(R.string.home_continue, state.continueWatching, R.string.home_continue_empty, actions.onRetry) { items ->
                ContinueRow(items, server, memory, actions.onOpen)
            }
        }
        item(key = "trending") {
            Rail(R.string.home_trending, state.trending, R.string.home_trending_empty, actions.onRetry) { items ->
                TrendingRow(items, memory, actions.onSearch)
            }
        }
        item(key = "favorites") {
            Rail(R.string.home_favorites, state.favorites, R.string.home_favorites_empty, actions.onRetry) { items ->
                FavoritesRow(items, server, memory, actions.onOpen)
            }
        }
    }
}

@Composable
private fun <T> Rail(
    @StringRes title: Int,
    state: RowState<T>,
    @StringRes empty: Int,
    onRetry: () -> Unit,
    content: @Composable (List<T>) -> Unit,
) {
    if (state is RowState.Disabled) return
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(stringResource(title), style = MaterialTheme.typography.titleLarge, color = MaterialTheme.colorScheme.onBackground)
        when (state) {
            RowState.Loading -> {
                Body(stringResource(R.string.loading))
            }

            is RowState.Failed -> {
                ErrorLine(errorText(state.error))
                TextButton(stringResource(R.string.retry), onRetry)
            }

            is RowState.Loaded -> {
                if (state.items.isEmpty()) Body(stringResource(empty)) else content(state.items)
            }

            RowState.Disabled -> {
                Unit
            }
        }
    }
}

@Composable
private fun <T> CardRow(
    items: List<T>,
    key: (T) -> String,
    card: @Composable (T, Modifier) -> Unit,
) {
    LazyRow(
        Modifier.focusRestorer(),
        horizontalArrangement = Arrangement.spacedBy(dimens.railGap),
        contentPadding = PaddingValues(end = if (LocalFormFactor.current.touch) dimens.screenHorizontal else 48.dp),
    ) {
        items(items, key = key) { item -> card(item, Modifier) }
    }
}

@Composable
private fun ContinueRow(
    items: List<LibraryEntry>,
    server: ServerUrl,
    memory: FocusMemory,
    onOpen: (DetailsTarget) -> Unit,
) {
    CardRow(items, key = { "cw:${it.infoHash}:${it.id}" }) { e, mod ->
        val key = "cw:${e.infoHash}:${e.id}"
        PosterCard(
            title = e.name,
            imageUrl = ArtUrls.torrentArt(server, e.infoHash),
            subtitle = stringResource(R.string.home_resume_at, Formats.clock(e.resumeSeconds)),
            progress = HomeRules.progress(e),
            onClick = {
                memory.remember(key)
                onOpen(DetailsTarget.from(e))
            },
            modifier = mod.restoreFocus(memory, key),
        )
    }
}

@Composable
private fun TrendingRow(
    items: List<TrendingTitle>,
    memory: FocusMemory,
    onSearch: (String) -> Unit,
) {
    CardRow(items, key = { "tr:${it.kind}:${it.tmdbId}:${it.title}" }) { t, mod ->
        val key = "tr:${t.kind}:${t.tmdbId}:${t.title}"
        PosterCard(
            title = t.title,
            imageUrl = t.posterUrl,
            subtitle = if (t.year > 0) t.year.toString() else null,
            onClick = {
                memory.remember(key)
                onSearch(HomeRules.searchQuery(t))
            },
            modifier = mod.restoreFocus(memory, key),
        )
    }
}

@Composable
private fun FavoritesRow(
    items: List<Favorite>,
    server: ServerUrl,
    memory: FocusMemory,
    onOpen: (DetailsTarget) -> Unit,
) {
    CardRow(items, key = { "fav:${it.name}" }) { f, mod ->
        val key = "fav:${f.name}"
        val target = DetailsTarget.from(f)
        PosterCard(
            title = f.displayName,
            imageUrl = ArtUrls.torrentArt(server, f.infoHash),
            subtitle = Formats.bytes(f.totalSize),
            onClick = {
                if (target != null) {
                    memory.remember(key)
                    onOpen(target)
                }
            },
            modifier = mod.restoreFocus(memory, key),
        )
    }
}
