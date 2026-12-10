package io.github.lgldsilva.jackui.tv.ui.details

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.focusRestorer
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.hilt.lifecycle.viewmodel.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.tv.material3.ListItem
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsController
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsState
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.FileRow
import io.github.lgldsilva.jackui.tv.core.catalog.Formats
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import io.github.lgldsilva.jackui.tv.core.player.PlaybackResult
import io.github.lgldsilva.jackui.tv.ui.catalog.DetailsViewModel
import io.github.lgldsilva.jackui.tv.ui.common.Actions
import io.github.lgldsilva.jackui.tv.ui.common.Body
import io.github.lgldsilva.jackui.tv.ui.common.ErrorLine
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.Title
import io.github.lgldsilva.jackui.tv.ui.common.errorText
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus

/**
 * Details: header (title, size, seeders) shown at once from the [target],
 * then Watch / Favorite and the torrent's file tree. Selecting a file plays it.
 * [lastPlayback] (the player's exit position) moves "Resume" to where it stopped.
 */
@Composable
fun DetailsScreen(
    target: DetailsTarget,
    lastPlayback: PlaybackResult?,
    onPlay: (PlayRequest) -> Unit,
    onBack: () -> Unit,
    vm: DetailsViewModel = hiltViewModel(),
) {
    val controller = remember(target) { vm.controllerFor(target) }
    DisposableEffect(target) { onDispose { vm.close(target) } }
    val state by controller.state.collectAsStateWithLifecycle()
    // Back from the player (and again once the file list is in): Resume = where the viewer stopped.
    LaunchedEffect(lastPlayback, state is DetailsState.Loaded) { lastPlayback?.let(controller::applyPlayback) }
    Column(Modifier.fillMaxSize(), verticalArrangement = Arrangement.spacedBy(16.dp)) {
        Title(target.title)
        Body(headerLine(target, state))
        when (val s = state) {
            DetailsState.Loading -> {
                Body(stringResource(R.string.details_loading))
                TextButton(stringResource(R.string.details_back), onBack, Modifier.focusRequester(rememberInitialFocus(s)))
            }

            is DetailsState.Failed -> {
                ErrorLine(errorText(s.error))
                Actions {
                    TextButton(stringResource(R.string.retry), controller::load, Modifier.focusRequester(rememberInitialFocus(s)))
                    TextButton(stringResource(R.string.details_back), onBack)
                }
            }

            is DetailsState.Loaded -> {
                Loaded(s, controller, onPlay)
            }
        }
    }
}

@Composable
private fun headerLine(
    target: DetailsTarget,
    state: DetailsState,
): String {
    val loaded = (state as? DetailsState.Loaded)?.details
    val size = Formats.bytes(loaded?.totalSize ?: target.size)
    val seeders = loaded?.seeders ?: target.seeders
    val files = loaded?.files?.size
    return listOfNotNull(
        size,
        seeders?.let { pluralStringResource(R.plurals.search_seeders, it, it) },
        files?.let { pluralStringResource(R.plurals.details_files, it, it) },
    ).joinToString(" · ")
}

@Composable
private fun Loaded(
    s: DetailsState.Loaded,
    controller: DetailsController,
    onPlay: (PlayRequest) -> Unit,
) {
    val watchFocus = rememberInitialFocus(s.details.infoHash)
    Actions {
        val play = controller.playRequest()
        if (play != null) {
            val label =
                if (play.startSeconds > 0) {
                    stringResource(R.string.details_resume, Formats.clock(play.startSeconds))
                } else {
                    stringResource(R.string.details_watch)
                }
            TextButton(label, { onPlay(play) }, Modifier.focusRequester(watchFocus))
        }
        val fav = s.favorite
        val favLabel = if (fav.isFavorite) R.string.details_unfavorite else R.string.details_favorite
        // Stays enabled while busy (a disabled tv-material button drops D-pad focus); the controller ignores repeats.
        TextButton(stringResource(favLabel), controller::toggleFavorite)
    }
    s.favorite.error?.let { ErrorLine(stringResource(R.string.details_favorite_failed, errorText(it))) }
    if (s.rows.isEmpty()) {
        Body(stringResource(R.string.details_no_files))
        return
    }
    LazyColumn(Modifier.focusRestorer(), verticalArrangement = Arrangement.spacedBy(4.dp), contentPadding = PaddingValues(bottom = 48.dp)) {
        items(s.rows, key = { rowKey(it) }) { row ->
            when (row) {
                is FileRow.Folder -> {
                    Text(
                        "▸ ${row.name}",
                        style = MaterialTheme.typography.titleSmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.padding(start = (row.depth * INDENT).dp, top = 8.dp),
                    )
                }

                is FileRow.File -> {
                    FileItem(row, isDefault = row.file.index == s.defaultFile?.index) { controller.playRequest(row.file)?.let(onPlay) }
                }
            }
        }
    }
}

private const val INDENT = 24

private fun rowKey(row: FileRow): String =
    when (row) {
        is FileRow.Folder -> "d:${row.path}"
        is FileRow.File -> "f:${row.file.index}"
    }

@Composable
private fun FileItem(
    row: FileRow.File,
    isDefault: Boolean,
    onClick: () -> Unit,
) {
    val f = row.file
    val meta =
        listOfNotNull(
            Formats.bytes(f.size),
            if (f.progress >= 1.0) stringResource(R.string.details_on_server) else null,
            if (isDefault) stringResource(R.string.details_suggested) else null,
        ).joinToString(" · ")
    ListItem(
        selected = isDefault,
        onClick = onClick,
        headlineContent = { Text(row.name, maxLines = 1, overflow = TextOverflow.Ellipsis) },
        supportingContent = { Text(meta) },
        leadingContent = { Text(if (f.isVideo) "▶" else "•") },
        modifier = Modifier.padding(start = (row.depth * INDENT).dp),
    )
}
