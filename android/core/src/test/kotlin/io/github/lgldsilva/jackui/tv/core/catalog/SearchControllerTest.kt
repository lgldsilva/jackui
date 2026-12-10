package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.SearchCategory
import io.github.lgldsilva.jackui.tv.core.api.SearchResult
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs
import kotlin.test.assertNull

@OptIn(ExperimentalCoroutinesApi::class)
class SearchControllerTest {
    private val api = FakeCatalogApi()
    private val repo = CatalogRepository(api, FakeAuth())

    private fun TestScope.controller() = SearchController(repo, this, debounceMs = 500)

    @Test
    fun `typing is debounced into one search`() =
        runTest {
            api.search = { q, _ -> listOf(result("r-$q")) }
            val s = controller()
            s.onQueryChange("ma")
            advanceTimeBy(200)
            s.onQueryChange("mat")
            advanceTimeBy(200)
            s.onQueryChange("matrix")
            advanceTimeBy(499)
            assertEquals(SearchResults.Idle, s.state.value.results)
            assertEquals(emptyList(), api.calls)
            advanceTimeBy(2)
            runCurrent()
            val loaded = s.state.value.results as SearchResults.Loaded
            assertEquals("matrix", loaded.query)
            assertEquals(listOf("r-matrix"), loaded.items.map { it.title })
            assertEquals(listOf("search:matrix:ALL"), api.calls)
        }

    @Test
    fun `short or blank queries go idle and cancel the pending search`() =
        runTest {
            val s = controller()
            s.onQueryChange("matrix")
            s.onQueryChange("m")
            advanceUntilIdle()
            assertEquals(SearchResults.Idle, s.state.value.results)
            s.onQueryChange("m")
            s.submit()
            advanceUntilIdle()
            assertEquals(emptyList(), api.calls)
        }

    @Test
    fun `same query does not search again unless submitted`() =
        runTest {
            val s = controller()
            s.onQueryChange("matrix")
            advanceUntilIdle()
            s.onQueryChange("matrix ")
            advanceUntilIdle()
            assertEquals(1, api.calls.size)
            s.submit()
            advanceUntilIdle()
            assertEquals(2, api.calls.size)
            s.retry()
            advanceUntilIdle()
            assertEquals(3, api.calls.size)
        }

    @Test
    fun `a new query cancels the slow old one`() =
        runTest {
            val slow = Gate<List<SearchResult>>()
            api.search = { q, _ -> if (q == "old") slow.await() else listOf(result("new")) }
            val s = controller()
            s.onQueryChange("old")
            s.submit()
            runCurrent()
            assertEquals(SearchResults.Loading("old"), s.state.value.results)
            s.onQueryChange("new")
            s.submit()
            advanceUntilIdle()
            slow.complete(listOf(result("stale")))
            advanceUntilIdle()
            assertEquals("new", (s.state.value.results as SearchResults.Loaded).items.single().title)
        }

    @Test
    fun `category change searches at once, unchanged category is ignored`() =
        runTest {
            val s = controller()
            s.setCategory(SearchCategory.ALL)
            s.setCategory(SearchCategory.SERIES)
            advanceUntilIdle()
            assertEquals(emptyList(), api.calls)
            s.onQueryChange("dark")
            advanceUntilIdle()
            s.setCategory(SearchCategory.MOVIES)
            advanceUntilIdle()
            assertEquals(listOf("search:dark:SERIES", "search:dark:MOVIES"), api.calls)
            assertEquals(SearchCategory.MOVIES, (s.state.value.results as SearchResults.Loaded).category)
        }

    @Test
    fun `errors and empty results`() =
        runTest {
            api.search = { _, _ -> throw ApiException.Http(502, "jackett down", null) }
            val s = controller()
            s.onQueryChange("x\u0007y")
            assertEquals("xy", s.state.value.query)
            s.submit()
            advanceUntilIdle()
            assertIs<ApiException.Http>((s.state.value.results as SearchResults.Failed).error)
            api.search = { _, _ -> emptyList() }
            s.retry()
            advanceUntilIdle()
            assertEquals(emptyList(), (s.state.value.results as SearchResults.Loaded).items)
        }

    @Test
    fun `query is bounded`() =
        runTest {
            val s = controller()
            s.onQueryChange("a".repeat(500))
            assertEquals(SearchController.MAX_QUERY, s.state.value.query.length)
        }

    @Test
    fun `voice picks the first usable alternative and searches`() =
        runTest {
            val s = controller()
            s.applyVoice(null)
            s.applyVoice(listOf(null, "  "))
            advanceUntilIdle()
            assertEquals("", s.state.value.query)
            s.applyVoice(listOf(null, " ", " breaking bad\n"))
            advanceUntilIdle()
            assertEquals("breaking bad", s.state.value.query)
            assertEquals(listOf("search:breaking bad:ALL"), api.calls)
        }

    @Test
    fun `voice query helper`() {
        assertNull(VoiceQuery.pick(emptyList()))
        assertEquals("x", VoiceQuery.pick(listOf("x", "y")))
    }
}
