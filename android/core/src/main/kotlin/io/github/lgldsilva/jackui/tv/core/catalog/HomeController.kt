package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.Favorite
import io.github.lgldsilva.jackui.tv.core.api.LibraryEntry
import io.github.lgldsilva.jackui.tv.core.api.TrendingTitle
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/** One Home rail. [Loaded] with an empty list is the "nothing here yet" state. */
sealed interface RowState<out T> {
    data object Loading : RowState<Nothing>

    data class Loaded<T>(
        val items: List<T>,
    ) : RowState<T>

    data class Failed(
        val error: Throwable,
    ) : RowState<Nothing>

    /** The feature is off on this server (TMDB without an API key → 503): the rail is hidden. */
    data object Disabled : RowState<Nothing>
}

data class HomeState(
    val continueWatching: RowState<LibraryEntry> = RowState.Loading,
    val trending: RowState<TrendingTitle> = RowState.Loading,
    val favorites: RowState<Favorite> = RowState.Loading,
) {
    /** Every rail finished and none has anything to show. */
    val allEmpty: Boolean
        get() =
            listOf(
                continueWatching,
                trending,
                favorites,
            ).all { it is RowState.Disabled || (it is RowState.Loaded && it.items.isEmpty()) }
}

/**
 * Home: three independent rails (Continue Watching, Trending, Favorites) —
 * one failing never blanks the others. [refresh] keeps what is on screen
 * while re-fetching, so returning to Home does not flash spinners.
 */
class HomeController(
    private val repo: CatalogRepository,
    private val scope: CoroutineScope,
) {
    private val _state = MutableStateFlow(HomeState())
    val state: StateFlow<HomeState> = _state.asStateFlow()
    private var job: Job? = null

    /** Full reload: every rail back to Loading. */
    fun load() {
        _state.value = HomeState()
        fetchAll()
    }

    /** Background re-fetch; rails that already show content keep it until the new answer lands. */
    fun refresh() {
        if (job?.isActive == true) return
        fetchAll()
    }

    private fun fetchAll() {
        job?.cancel()
        job =
            scope.launch {
                launch {
                    val row = fetch { HomeRules.pickContinueWatching(repo.library()) }
                    _state.update { it.copy(continueWatching = keep(it.continueWatching, row)) }
                }
                launch {
                    val row = fetch(disabledOn503 = true) { repo.trending().take(HomeRules.TRENDING_LIMIT) }
                    _state.update { it.copy(trending = keep(it.trending, row)) }
                }
                launch {
                    val row = fetch { repo.favorites().take(HomeRules.FAVORITES_LIMIT) }
                    _state.update { it.copy(favorites = keep(it.favorites, row)) }
                }
            }
    }

    /** A failed (or 503-disabled, e.g. a proxy hiccup) background refresh does not replace content already on screen. */
    private fun <T> keep(
        old: RowState<T>,
        new: RowState<T>,
    ): RowState<T> = if (new !is RowState.Loaded && old is RowState.Loaded) old else new

    @Suppress("TooGenericExceptionCaught") // local storage (session) failures must land on the rail, not crash
    private suspend fun <T> fetch(
        disabledOn503: Boolean = false,
        block: suspend () -> List<T>,
    ): RowState<T> =
        try {
            RowState.Loaded(block())
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiException.Http) {
            if (disabledOn503 && e.status == HTTP_UNAVAILABLE) RowState.Disabled else RowState.Failed(e)
        } catch (e: Exception) {
            RowState.Failed(e)
        }

    private companion object {
        const val HTTP_UNAVAILABLE = 503
    }
}
