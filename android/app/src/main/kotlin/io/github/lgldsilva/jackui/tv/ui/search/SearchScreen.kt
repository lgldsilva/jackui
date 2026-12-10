package io.github.lgldsilva.jackui.tv.ui.search

import androidx.annotation.StringRes
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.focusRestorer
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.hilt.lifecycle.viewmodel.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.tv.material3.Button
import androidx.tv.material3.ListItem
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.OutlinedButton
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.SearchCategory
import io.github.lgldsilva.jackui.tv.core.api.SearchResult
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.Formats
import io.github.lgldsilva.jackui.tv.core.catalog.SearchResults
import io.github.lgldsilva.jackui.tv.ui.catalog.SearchViewModel
import io.github.lgldsilva.jackui.tv.ui.catalog.rememberFocusMemory
import io.github.lgldsilva.jackui.tv.ui.catalog.restoreFocus
import io.github.lgldsilva.jackui.tv.ui.common.Body
import io.github.lgldsilva.jackui.tv.ui.common.ErrorLine
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.TvTextField
import io.github.lgldsilva.jackui.tv.ui.common.errorText
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus

/**
 * Search: text field (on-screen keyboard; typing searches after a pause, the
 * keyboard's search key at once), voice button, category chips and a D-pad
 * list of results. [seed] (from a Trending poster) is searched once.
 */
@Composable
fun SearchScreen(
    seed: String?,
    onSeedConsumed: () -> Unit,
    onOpen: (DetailsTarget) -> Unit,
    vm: SearchViewModel = hiltViewModel(),
) {
    val state by vm.state.collectAsStateWithLifecycle()
    LaunchedEffect(seed) {
        if (seed != null) {
            vm.seed(seed)
            onSeedConsumed()
        }
    }
    val fieldFocus = rememberInitialFocus()
    var voiceFailed by remember { mutableStateOf(false) }
    val voice = rememberVoiceSearch(stringResource(R.string.search_voice_prompt)) { vm.applyVoice(it) }
    Column(Modifier.fillMaxSize(), verticalArrangement = Arrangement.spacedBy(16.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(16.dp), verticalAlignment = Alignment.CenterVertically) {
            TvTextField(
                value = state.query,
                onValueChange = vm::onQueryChange,
                placeholder = stringResource(R.string.search_hint),
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                onDone = vm::submit,
                modifier = Modifier.weight(1f).focusRequester(fieldFocus),
            )
            TextButton(stringResource(R.string.search_go), vm::submit)
            if (voice.available) TextButton(stringResource(R.string.search_voice), { voiceFailed = !voice.start() })
        }
        if (voiceFailed) ErrorLine(stringResource(R.string.search_voice_unavailable))
        CategoryChips(state.category, vm::setCategory)
        Results(state.results, vm::retry, onOpen)
    }
}

@StringRes
private fun SearchCategory.label(): Int =
    when (this) {
        SearchCategory.ALL -> R.string.search_cat_all
        SearchCategory.MOVIES -> R.string.search_cat_movies
        SearchCategory.SERIES -> R.string.search_cat_series
        SearchCategory.MUSIC -> R.string.search_cat_music
        SearchCategory.OTHER -> R.string.search_cat_other
    }

@Composable
private fun CategoryChips(
    selected: SearchCategory,
    onSelect: (SearchCategory) -> Unit,
) {
    Row(Modifier.focusRestorer(), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        SearchCategory.entries.forEach { c ->
            // FilterChip is still experimental in tv-material 1.1: a filled button marks the selection.
            if (c == selected) {
                Button(onClick = { onSelect(c) }) { Text(stringResource(c.label())) }
            } else {
                OutlinedButton(onClick = { onSelect(c) }) { Text(stringResource(c.label())) }
            }
        }
    }
}

@Composable
private fun Results(
    results: SearchResults,
    onRetry: () -> Unit,
    onOpen: (DetailsTarget) -> Unit,
) {
    when (results) {
        SearchResults.Idle -> {
            Body(stringResource(R.string.search_idle))
        }

        is SearchResults.Loading -> {
            Body(stringResource(R.string.search_loading, results.query))
        }

        is SearchResults.Failed -> {
            ErrorLine(errorText(results.error))
            TextButton(stringResource(R.string.retry), onRetry)
        }

        is SearchResults.Loaded -> {
            if (results.items.isEmpty()) {
                Body(stringResource(R.string.search_empty, results.query))
            } else {
                ResultList(results.items, onOpen)
            }
        }
    }
}

@Composable
private fun ResultList(
    items: List<SearchResult>,
    onOpen: (DetailsTarget) -> Unit,
) {
    val memory = rememberFocusMemory()
    LazyColumn(
        Modifier.focusRestorer(),
        verticalArrangement = Arrangement.spacedBy(8.dp),
        contentPadding = PaddingValues(bottom = 48.dp),
    ) {
        itemsIndexed(items, key = { i, r -> "$i:${r.infoHash ?: r.title}" }) { i, r ->
            val key = "$i:${r.infoHash ?: r.title}"
            val target = DetailsTarget.from(r)
            ListItem(
                selected = false,
                onClick = {
                    if (target != null) {
                        memory.remember(key)
                        onOpen(target)
                    }
                },
                headlineContent = { Text(r.title, maxLines = 2, overflow = TextOverflow.Ellipsis) },
                supportingContent = { Text(resultMeta(r), maxLines = 1, overflow = TextOverflow.Ellipsis) },
                trailingContent = {
                    Text(pluralStringResource(R.plurals.search_seeders, r.seeders, r.seeders), color = MaterialTheme.colorScheme.primary)
                },
                modifier = Modifier.restoreFocus(memory, key),
            )
        }
    }
}

@Composable
private fun resultMeta(r: SearchResult): String {
    val parts =
        listOfNotNull(
            Formats.bytes(r.size),
            r.quality.resolution,
            r.quality.codec,
            r.quality.source,
            r.tracker.ifEmpty { null },
            if (r.isFavorited) stringResource(R.string.search_favorited) else null,
            if (r.isDownloaded) stringResource(R.string.search_downloaded) else null,
        )
    return parts.joinToString(" · ")
}
