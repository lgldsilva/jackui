package io.github.lgldsilva.jackui.tv.ui.player

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.catalog.Formats
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import io.github.lgldsilva.jackui.tv.ui.common.Body
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.Title
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus

/** Slice 3 replaces this with the Media3 player; it already receives the exact [PlayRequest]. */
@Composable
fun PlayerPlaceholder(
    request: PlayRequest,
    onBack: () -> Unit,
) {
    Column(verticalArrangement = Arrangement.spacedBy(16.dp)) {
        Title(request.title)
        Body(stringResource(R.string.player_placeholder, request.fileIndex, Formats.clock(request.startSeconds)))
        Body(request.infoHash)
        TextButton(stringResource(R.string.details_back), onBack, Modifier.focusRequester(rememberInitialFocus(request)))
    }
}
