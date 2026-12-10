package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.SearchCategory
import io.github.lgldsilva.jackui.tv.core.api.SearchResult
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

sealed interface SearchResults {
    /** Nothing asked yet (or the query was cleared / is too short). */
    data object Idle : SearchResults

    data class Loading(
        val query: String,
    ) : SearchResults

    /** [items] empty = "no results for [query]". */
    data class Loaded(
        val query: String,
        val category: SearchCategory,
        val items: List<SearchResult>,
    ) : SearchResults

    data class Failed(
        val query: String,
        val error: Throwable,
    ) : SearchResults
}

data class SearchState(
    val query: String = "",
    val category: SearchCategory = SearchCategory.ALL,
    val results: SearchResults = SearchResults.Idle,
)

/**
 * Search: typing searches after [debounceMs] of quiet (≥ [MIN_QUERY] chars);
 * [submit] (keyboard "search", voice, category change) searches at once. A
 * new search cancels the one in flight, so a slow answer for an old query
 * can never overwrite a newer one.
 */
class SearchController(
    private val repo: CatalogRepository,
    private val scope: CoroutineScope,
    private val debounceMs: Long = DEFAULT_DEBOUNCE_MS,
) {
    private val _state = MutableStateFlow(SearchState())
    val state: StateFlow<SearchState> = _state.asStateFlow()
    private var job: Job? = null

    fun onQueryChange(value: String) {
        val query = clean(value)
        if (query == _state.value.query) return
        _state.update { it.copy(query = query) }
        schedule(debounceMs, force = false)
    }

    /** Search now (keyboard action / button). */
    fun submit() = schedule(0, force = true)

    fun setCategory(category: SearchCategory) {
        if (category == _state.value.category) return
        _state.update { it.copy(category = category) }
        schedule(0, force = true)
    }

    /** Voice recognizer alternatives → the best one becomes the query and is searched at once. */
    fun applyVoice(alternatives: List<String?>?) {
        val spoken = VoiceQuery.pick(alternatives) ?: return
        _state.update { it.copy(query = spoken) }
        schedule(0, force = true)
    }

    /** Re-run the current query (error screen "try again"). */
    fun retry() = submit()

    private fun schedule(
        waitMs: Long,
        force: Boolean,
    ) {
        val st = _state.value
        val query = st.query.trim()
        job?.cancel()
        if (query.length < MIN_QUERY) {
            _state.update { it.copy(results = SearchResults.Idle) }
            return
        }
        val shown = st.results
        if (!force && shown is SearchResults.Loaded && shown.query == query && shown.category == st.category) return
        job =
            scope.launch {
                if (waitMs > 0) delay(waitMs)
                _state.update { it.copy(results = SearchResults.Loading(query)) }
                val results = run(query, st.category)
                _state.update { it.copy(results = results) }
            }
    }

    @Suppress("TooGenericExceptionCaught") // session storage failures must reach the screen, not crash it
    private suspend fun run(
        query: String,
        category: SearchCategory,
    ): SearchResults =
        try {
            SearchResults.Loaded(query, category, repo.search(query, category))
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            SearchResults.Failed(query, e)
        }

    private fun clean(value: String): String = value.filterNot { it.isISOControl() }.take(MAX_QUERY)

    companion object {
        const val MIN_QUERY = 2
        const val MAX_QUERY = 200
        const val DEFAULT_DEBOUNCE_MS = 500L
    }
}

/** Picks what to search from speech-recognizer alternatives (best first). */
object VoiceQuery {
    fun pick(alternatives: List<String?>?): String? =
        alternatives
            ?.asSequence()
            ?.filterNotNull()
            ?.map { s -> s.filterNot { it.isISOControl() }.trim().take(SearchController.MAX_QUERY) }
            ?.firstOrNull { it.isNotEmpty() }
}
