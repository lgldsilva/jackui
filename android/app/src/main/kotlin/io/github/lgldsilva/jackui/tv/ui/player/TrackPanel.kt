package io.github.lgldsilva.jackui.tv.ui.player

import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.tv.material3.ListItem
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.player.AudioOption
import io.github.lgldsilva.jackui.tv.core.player.OnlineSearch
import io.github.lgldsilva.jackui.tv.core.player.SubtitleKind
import io.github.lgldsilva.jackui.tv.core.player.SubtitleOption
import io.github.lgldsilva.jackui.tv.core.player.TracksState
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus
import io.github.lgldsilva.jackui.tv.ui.common.tapToClick

enum class Panel { AUDIO, SUBTITLES }

// 420 dp on a TV; a phone held upright gets the whole width.
private val PanelModifier =
    Modifier
        .widthIn(max = 420.dp)
        .fillMaxWidth()
        .fillMaxHeight()
        .background(Color(0xF2111827))

/** Right-side panel listing the audio tracks; the current one is selected and gets focus. */
@Composable
fun AudioPanel(
    tracks: TracksState,
    onSelect: (AudioOption) -> Unit,
    modifier: Modifier = Modifier,
) {
    LazyColumn(modifier.then(PanelModifier), contentPadding = PaddingValues(24.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        item { Header(stringResource(R.string.player_audio)) }
        if (tracks.audio.isEmpty()) item { Text(stringResource(R.string.player_no_audio_tracks), color = Color.White) }
        items(tracks.audio, key = { it.id }) { option ->
            val selected = option == tracks.selectedAudio
            val first = selected || (tracks.selectedAudio == null && option.ordinal == 0)
            Choice(option.label, selected, initialFocus = first) { onSelect(option) }
        }
    }
}

/** Off + embedded + sidecar + OpenSubtitles results, and the button that searches OpenSubtitles. */
@Composable
fun SubtitlePanel(
    tracks: TracksState,
    onSelect: (SubtitleOption?) -> Unit,
    onSearchOnline: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val selected = tracks.selectedSubtitle
    LazyColumn(modifier.then(PanelModifier), contentPadding = PaddingValues(24.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        item { Header(stringResource(R.string.player_subtitles)) }
        item {
            Choice(stringResource(R.string.player_subtitles_off), selected == null, initialFocus = selected == null) { onSelect(null) }
        }
        items(tracks.subtitles, key = { it.id }) { option ->
            Choice(option.label, option == selected, icon = kindIcon(option.kind), initialFocus = option == selected) { onSelect(option) }
        }
        item {
            val label =
                when (tracks.online) {
                    OnlineSearch.LOADING -> R.string.player_subtitles_online_loading
                    OnlineSearch.EMPTY -> R.string.player_subtitles_online_empty
                    OnlineSearch.FAILED -> R.string.player_subtitles_online_failed
                    OnlineSearch.IDLE, OnlineSearch.DONE -> R.string.player_subtitles_online
                }
            Choice(stringResource(label), selected = false, onClick = onSearchOnline, icon = "⌕")
        }
    }
}

private fun kindIcon(kind: SubtitleKind): String =
    when (kind) {
        SubtitleKind.EMBEDDED -> "▣"
        SubtitleKind.SIDECAR -> "▤"
        SubtitleKind.ONLINE -> "☁"
    }

@Composable
private fun Header(text: String) {
    Text(text, style = MaterialTheme.typography.titleLarge, color = Color.White)
}

@Composable
private fun Choice(
    label: String,
    selected: Boolean,
    icon: String? = null,
    initialFocus: Boolean = false,
    onClick: () -> Unit,
) {
    // Requested from inside the lazy item: the panel's own composition runs before the item exists.
    val modifier = if (initialFocus) Modifier.focusRequester(rememberInitialFocus()) else Modifier
    val source = remember { MutableInteractionSource() }
    ListItem(
        selected = selected,
        onClick = onClick,
        interactionSource = source,
        headlineContent = { Text(label, maxLines = 2, overflow = TextOverflow.Ellipsis) },
        leadingContent = { Text(if (selected) "✓" else icon ?: " ") },
        modifier = modifier.tapToClick(source, onClick = onClick),
    )
}
