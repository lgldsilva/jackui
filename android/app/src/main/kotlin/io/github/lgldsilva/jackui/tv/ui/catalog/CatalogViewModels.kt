package io.github.lgldsilva.jackui.tv.ui.catalog

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import io.github.lgldsilva.jackui.tv.core.api.SearchCategory
import io.github.lgldsilva.jackui.tv.core.catalog.CatalogRepository
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsController
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.HomeController
import io.github.lgldsilva.jackui.tv.core.catalog.HomeState
import io.github.lgldsilva.jackui.tv.core.catalog.SearchController
import io.github.lgldsilva.jackui.tv.core.catalog.SearchState
import kotlinx.coroutines.flow.StateFlow
import javax.inject.Inject

// Thin Android wrappers: all state and rules live in the :core controllers
// (unit-tested on the JVM); these only bind them to viewModelScope.

@HiltViewModel
class HomeViewModel
    @Inject
    constructor(
        repo: CatalogRepository,
    ) : ViewModel() {
        private val controller = HomeController(repo, viewModelScope)
        val state: StateFlow<HomeState> = controller.state

        init {
            controller.load()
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

/** One per opened title (keyed by the target's source in the composable). */
@HiltViewModel
class DetailsViewModel
    @Inject
    constructor(
        private val repo: CatalogRepository,
    ) : ViewModel() {
        private var controller: DetailsController? = null

        fun controllerFor(target: DetailsTarget): DetailsController {
            controller?.takeIf { it.target == target }?.let { return it }
            return DetailsController(repo, viewModelScope, target).also {
                controller = it
                it.load()
            }
        }
    }
