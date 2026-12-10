package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.ApiAuth
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.SearchCategory
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith

class CatalogRepositoryTest {
    private val api = FakeCatalogApi()
    private val auth = FakeAuth()
    private val repo = CatalogRepository(api, auth)

    @Test
    fun `every call goes through with the session auth`() =
        runTest {
            repo.search("q", SearchCategory.SERIES)
            repo.library()
            repo.trending()
            repo.favorites()
            repo.addFavorite("n", H1, "m")
            repo.removeFavorite("n")
            repo.torrentDetails("src", H1)
            assertEquals(
                listOf(
                    "search:q:SERIES",
                    "library:${HomeRules.LIBRARY_FETCH_LIMIT}",
                    "trending",
                    "favorites",
                    "add:n:$H1:m",
                    "remove:n",
                    "details:src",
                ),
                api.calls,
            )
            assertEquals(setOf(ApiAuth(SERVER, "t1")), api.auths.toSet())
        }

    @Test
    fun `no session is Unauthorized without calling the server`() =
        runTest {
            auth.auth = null
            assertFailsWith<ApiException.Unauthorized> { repo.favorites() }
            assertEquals(emptyList(), api.calls)
        }

    @Test
    fun `401 renews the token once and retries`() =
        runTest {
            var n = 0
            api.favorites = { if (n++ == 0) throw ApiException.Http(401, "expired", null) else listOf(favorite("f")) }
            assertEquals("f", repo.favorites().single().name)
            assertEquals(listOf("t1"), auth.rejected)
            assertEquals(listOf("t1", "t2"), api.auths.map { it.bearer })
        }

    @Test
    fun `a second 401 surfaces`() =
        runTest {
            api.favorites = { throw ApiException.Http(401, null, null) }
            assertEquals(401, assertFailsWith<ApiException.Http> { repo.favorites() }.status)
            assertEquals(1, auth.invalidations)
        }

    @Test
    fun `401 when the renewal loses the session is Unauthorized`() =
        runTest {
            auth.renewed = null
            api.favorites = { throw ApiException.Http(401, null, null) }
            assertFailsWith<ApiException.Unauthorized> { repo.favorites() }
        }

    @Test
    fun `open servers and other errors are not retried`() =
        runTest {
            api.favorites = { throw ApiException.Http(500, null, null) }
            assertFailsWith<ApiException.Http> { repo.favorites() }
            auth.auth = ApiAuth(SERVER, null)
            api.favorites = { throw ApiException.Http(401, null, null) }
            assertFailsWith<ApiException.Http> { repo.favorites() }
            assertEquals(0, auth.invalidations)
        }
}
