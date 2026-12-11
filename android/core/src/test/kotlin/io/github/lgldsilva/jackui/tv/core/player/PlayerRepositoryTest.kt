package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.api.ApiAuth
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.catalog.FakeAuth
import io.github.lgldsilva.jackui.tv.core.catalog.H1
import io.github.lgldsilva.jackui.tv.core.catalog.SERVER
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith

class PlayerRepositoryTest {
    @Test
    fun `drops the access token only when there is one`() =
        runTest {
            val auth = FakeAuth()
            val repo = PlayerRepository(FakePlayerApi(), auth)
            assertEquals(SERVER, repo.server())
            repo.dropAccessToken()
            assertEquals(listOf("t1"), auth.rejected)
            auth.auth = ApiAuth(SERVER, null)
            repo.dropAccessToken()
            auth.auth = null
            repo.dropAccessToken()
            assertEquals(1, auth.invalidations)
            assertFailsWith<ApiException.Unauthorized> { repo.server() }
        }

    @Test
    fun `a 401 renews and retries once`() =
        runTest {
            val auth = FakeAuth()
            val api = FakePlayerApi()
            var first = true
            api.save = {
                if (first) {
                    first = false
                    throw ApiException.Http(401, null, null)
                }
            }
            PlayerRepository(api, auth).saveProgress(H1, 0, 1.0, 2.0)
            assertEquals(1, auth.invalidations)
            assertEquals(2, api.calls.count { it == "save" })
        }
}
