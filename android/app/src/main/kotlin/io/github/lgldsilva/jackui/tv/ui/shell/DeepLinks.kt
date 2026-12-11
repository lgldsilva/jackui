package io.github.lgldsilva.jackui.tv.ui.shell

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.hilt.lifecycle.viewmodel.compose.hiltViewModel
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import dagger.hilt.android.lifecycle.HiltViewModel
import io.github.lgldsilva.jackui.tv.core.session.SessionManager
import io.github.lgldsilva.jackui.tv.core.watchnext.DeepLink
import io.github.lgldsilva.jackui.tv.core.watchnext.WatchNextSync
import io.github.lgldsilva.jackui.tv.core.watchnext.detailsTarget
import io.github.lgldsilva.jackui.tv.core.watchnext.playRequest
import io.github.lgldsilva.jackui.tv.ui.DeepLinkInbox
import kotlinx.coroutines.flow.StateFlow
import javax.inject.Inject

@HiltViewModel
class DeepLinkViewModel
    @Inject
    constructor(
        private val inbox: DeepLinkInbox,
        private val watchNext: WatchNextSync,
        private val session: SessionManager,
    ) : ViewModel() {
        val pending: StateFlow<String?> = inbox.pending

        /**
         * Takes [link] out of the inbox; non-null only for a well-formed link this install signed
         * for the CURRENT profile: the owner check runs first, so a link left over from another
         * profile meets the rotated secret instead of racing it.
         */
        suspend fun take(link: String): DeepLink? {
            inbox.take(link)
            watchNext.onSession(session.state.value)
            return watchNext.resolve(link)
        }
    }

/** The page stack a launcher row opens: the player (or Details) alone, so Back returns Home. */
internal fun pagesFor(link: DeepLink): List<Page>? =
    link.playRequest()?.let { listOf(Page.Player(it)) } ?: link.detailsTarget()?.let { listOf(Page.Details(it)) }

/** Opens the pending Watch Next link (if valid) once the signed-in shell is up. */
@Composable
internal fun DeepLinkEffect(
    onOpen: (List<Page>) -> Unit,
    vm: DeepLinkViewModel = hiltViewModel(),
) {
    val pending by vm.pending.collectAsStateWithLifecycle()
    LaunchedEffect(pending) {
        val link = pending ?: return@LaunchedEffect
        vm.take(link)?.let(::pagesFor)?.let(onOpen)
    }
}
