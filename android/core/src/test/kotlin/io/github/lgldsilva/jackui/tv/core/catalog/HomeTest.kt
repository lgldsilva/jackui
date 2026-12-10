package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertSame
import kotlin.test.assertTrue

class HomeRulesTest {
    @Test
    fun `unfinished mirrors the web rule`() {
        assertTrue(HomeRules.isUnfinished(entry("a", 10.0, 100.0)))
        assertFalse(HomeRules.isUnfinished(entry("b", 95.0, 100.0)))
        assertFalse(HomeRules.isUnfinished(entry("c", 0.0, 100.0)))
        assertTrue(HomeRules.isUnfinished(entry("d", 5.0, 0.0)))
        assertFalse(HomeRules.isUnfinished(entry("e", 0.0, 0.0)))
    }

    @Test
    fun `continue watching keeps unfinished in order, capped`() {
        val list = listOf(entry("a", 10.0, 100.0), entry("done", 99.0, 100.0), entry("b", 1.0, 0.0), entry("c", 2.0, 10.0))
        assertEquals(listOf("a", "b", "c"), HomeRules.pickContinueWatching(list).map { it.name })
        assertEquals(listOf("a", "b"), HomeRules.pickContinueWatching(list, limit = 2).map { it.name })
    }

    @Test
    fun `progress and play file`() {
        assertEquals(0.25f, HomeRules.progress(entry("a", 25.0, 100.0)))
        assertEquals(1f, HomeRules.progress(entry("a", 250.0, 100.0)))
        assertNull(HomeRules.progress(entry("a", 25.0, 0.0)))
        assertEquals(0, HomeRules.playFileIndex(entry("a", 1.0, 2.0, last = 0, primary = 3)))
        assertEquals(3, HomeRules.playFileIndex(entry("a", 1.0, 2.0, last = -1, primary = 3)))
        assertNull(HomeRules.playFileIndex(entry("a", 1.0, 2.0, last = -1, primary = 0)))
    }

    @Test
    fun `trending seeds the search with original title and year`() {
        assertEquals("Amélie 2001", HomeRules.searchQuery(trending("O Fabuloso", original = " Amélie ", year = 2001)))
        assertEquals("Local", HomeRules.searchQuery(trending("Local", original = "  ", year = 0)))
        assertEquals("T 2024", HomeRules.searchQuery(trending("T")))
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class HomeControllerTest {
    private val api = FakeCatalogApi()
    private val repo = CatalogRepository(api, FakeAuth())

    private fun TestScope.controller() = HomeController(repo, this)

    @Test
    fun `rails load independently`() =
        runTest {
            api.library = { listOf(entry("a", 10.0, 100.0), entry("done", 100.0, 100.0)) }
            api.trending = { List(30) { trending("t$it") } }
            api.favorites = { throw ApiException.Http(500, null, null) }
            val home = controller()
            assertEquals(HomeState(), home.state.value)
            home.load()
            advanceUntilIdle()
            val st = home.state.value
            assertEquals(listOf("a"), (st.continueWatching as RowState.Loaded).items.map { it.name })
            assertEquals(HomeRules.TRENDING_LIMIT, (st.trending as RowState.Loaded).items.size)
            assertIs<RowState.Failed>(st.favorites)
            assertFalse(st.allEmpty)
        }

    @Test
    fun `trending 503 hides the rail and everything empty is reported`() =
        runTest {
            api.trending = { throw ApiException.Http(503, "TMDB disabled", null) }
            val home = controller()
            home.load()
            advanceUntilIdle()
            assertEquals(RowState.Disabled, home.state.value.trending)
            assertTrue(home.state.value.allEmpty)
        }

    @Test
    fun `503 elsewhere and non-api failures are errors`() =
        runTest {
            api.library = { throw ApiException.Http(503, null, null) }
            api.favorites = { error("keystore busy") }
            val home = controller()
            home.load()
            advanceUntilIdle()
            assertIs<RowState.Failed>(home.state.value.continueWatching)
            assertIs<IllegalStateException>((home.state.value.favorites as RowState.Failed).error)
            assertFalse(home.state.value.allEmpty)
        }

    @Test
    fun `refresh keeps content when the re-fetch fails and skips while loading`() =
        runTest {
            api.favorites = { listOf(favorite("f")) }
            val home = controller()
            home.load()
            advanceUntilIdle()
            val before = home.state.value.favorites
            api.favorites = { throw ApiException.Http(500, null, null) }
            api.trending = { throw ApiException.Http(500, null, null) }
            home.refresh()
            advanceUntilIdle()
            assertSame(before, home.state.value.favorites)
            assertIs<RowState.Loaded<*>>(home.state.value.trending)

            val gate = Gate<List<io.github.lgldsilva.jackui.tv.core.api.Favorite>>()
            api.favorites = { gate.await() }
            home.load()
            runCurrent()
            val calls = api.calls.size
            home.refresh()
            runCurrent()
            assertEquals(calls, api.calls.size)
            gate.complete(listOf(favorite("g")))
            advanceUntilIdle()
            assertEquals("g", (home.state.value.favorites as RowState.Loaded).items.single().name)
        }
}
