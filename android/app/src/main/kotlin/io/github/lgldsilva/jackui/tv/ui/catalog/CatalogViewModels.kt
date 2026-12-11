package io.github.lgldsilva.jackui.tv.ui.catalog

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import io.github.lgldsilva.jackui.tv.core.api.LibraryEntry
import io.github.lgldsilva.jackui.tv.core.api.SearchCategory
import io.github.lgldsilva.jackui.tv.core.catalog.CatalogRepository
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsController
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.HomeController
import io.github.lgldsilva.jackui.tv.core.catalog.HomeState
import io.github.lgldsilva.jackui.tv.core.catalog.RowState
import io.github.lgldsilva.jackui.tv.core.catalog.SearchController
import io.github.lgldsilva.jackui.tv.core.catalog.SearchState
import io.github.lgldsilva.jackui.tv.core.session.SessionManager
import io.github.lgldsilva.jackui.tv.core.watchnext.WatchNextSync
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.filterIsInstance
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import javax.inject.Inject

// Thin Android wrappers: all state and rules live in the :core controllers
// (unit-tested on the JVM); these only bind them to viewModelScope.

@HiltViewModel
class HomeViewModel
    @Inject
    constructor(
        repo: CatalogRepository,
        watchNext: WatchNextSync,
        session: SessionManager,
    ) : ViewModel() {
        private val controller = HomeController(repo, viewModelScope)
        val state: StateFlow<HomeState> = controller.state

        init {
            controller.load()
            // The launcher's Watch Next row mirrors this rail whenever the server answers, for the
            // profile this Home belongs to only (a late answer after a switch/sign-out is dropped).
            val owner = WatchNextSync.ownerOf(session.state.value)
            viewModelScope.launch {
                controller.state
                    .map { it.continueWatching }
                    .distinctUntilChanged()
                    .filterIsInstance<RowState.Loaded<LibraryEntry>>()
                    .collect {
                        watchNext.onSession(session.state.value)
                        watchNext.replaceAll(owner, it.items)
                    }
            }
        }

        fun reload() = controller.load()

        fun refresh() = controller.refresh()
    }

@HiltViewModel
class SearchViewModel
    @Inject
    constructor(
        repo: CatalogRepository,
    ) : ViewModel() {
        private val controller = SearchController(repo, viewModelScope)
        val state: StateFlow<SearchState> = controller.state

        fun onQueryChange(value: String) = controller.onQueryChange(value)

        fun submit() = controller.submit()

        fun setCategory(category: SearchCategory) = controller.setCategory(category)

        fun applyVoice(alternatives: List<String?>?) = controller.applyVoice(alternatives)

        fun retry() = controller.retry()

        /** A query seeded from outside (a Trending poster): show it and search at once. */
        fun seed(query: String) = controller.applyVoice(listOf(query))
    }

/**
 * Holds the Details page that is on screen. Each page gets its own child
 * scope: [close] (the page left the composition) cancels its in-flight
 * `/api/stream/add` and drops its state, so showing the page again reloads it
 * and nothing accumulates per opened title.
 */
@HiltViewModel
class DetailsViewModel
    @Inject
    constructor(
        private val repo: CatalogRepository,
    ) : ViewModel() {
        private var controller: DetailsController? = null
        private var pageScope: CoroutineScope? = null

        fun controllerFor(target: DetailsTarget): DetailsController {
            controller?.takeIf { it.target.samePage(target) }?.let { return it }
            controller?.let { close(it.target) }
            val scope = CoroutineScope(viewModelScope.coroutineContext + SupervisorJob(viewModelScope.coroutineContext[Job]))
            pageScope = scope
            return DetailsController(repo, scope, target).also {
                controller = it
                it.load()
            }
        }

        /** Page for [target] left the screen; ignored if another page already replaced it. */
        fun close(target: DetailsTarget) {
            if (controller?.target?.samePage(target) != true) return
            pageScope?.cancel()
            pageScope = null
            controller = null
        }
    }

/** A target restored from saved state carries a bare magnet: same torrent = same page. */
private fun DetailsTarget.samePage(other: DetailsTarget): Boolean =
    this == other || (infoHash != null && infoHash.equals(other.infoHash, ignoreCase = true))
