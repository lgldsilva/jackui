package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.ApiAuth
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.AuthProvider
import io.github.lgldsilva.jackui.tv.core.api.CatalogClient
import io.github.lgldsilva.jackui.tv.core.api.SearchCategory
import io.github.lgldsilva.jackui.tv.core.api.defaultApiClient
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.runBlocking
import okhttp3.Request
import org.junit.Assume.assumeTrue
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/**
 * Contract smoke against a REAL JackUI server (skipped unless configured):
 *
 *   JACKUI_SMOKE_URL=http://127.0.0.1:8989 JACKUI_SMOKE_TOKEN=<device access JWT> \
 *     ./gradlew :core:test --tests '*CatalogSmokeTest*'
 *
 * The token should be a paired device's (`amr=device`) so the device route
 * restrictions are exercised too. Optional JACKUI_SMOKE_MAGNET adds a
 * `/api/stream/add` round trip (needs a reachable swarm). It writes one
 * favorite and removes it again.
 */
class CatalogSmokeTest {
    private val url = System.getenv("JACKUI_SMOKE_URL")
    private val token = System.getenv("JACKUI_SMOKE_TOKEN")

    private fun auth(): ApiAuth {
        assumeTrue("JACKUI_SMOKE_URL not set", !url.isNullOrBlank())
        return ApiAuth(ServerUrl.parseOrNull(url!!)!!, token?.ifBlank { null })
    }

    /** Some rails depend on optional integrations (TMDB, Jackett); an explicit 5xx answer still proves the contract. */
    private fun <T> answered(block: suspend () -> T): Result<T> =
        runBlocking {
            try {
                Result.success(block())
            } catch (e: ApiException.Http) {
                assertTrue(e.status == 502 || e.status == 503, "unexpected HTTP ${e.status}: ${e.serverMessage}")
                Result.failure(e)
            }
        }

    @Test
    fun `catalog endpoints answer in the shape the client expects`() {
        val a = auth()
        val provider =
            object : AuthProvider {
                override suspend fun apiAuth() = a

                override suspend fun invalidate(rejectedBearer: String) = Unit
            }
        val repo = CatalogRepository(CatalogClient(defaultApiClient("smoke")), provider)
        runBlocking {
            repo.library()
            val name = "jackui-tv-smoke ${System.nanoTime()}"
            val hash = "0123456789abcdef0123456789abcdef01234567"
            repo.addFavorite(name, hash, DetailsTarget.bareMagnet(hash))
            val saved = repo.favorites().single { it.name == name }
            assertEquals(hash, saved.infoHash)
            repo.removeFavorite(name)
            assertTrue(repo.favorites().none { it.name == name })
        }
        answered { repo.trending() }
        answered { repo.search("ubuntu", SearchCategory.ALL) }
        System.getenv("JACKUI_SMOKE_MAGNET")?.takeIf { it.isNotBlank() }?.let { magnet ->
            val d = runBlocking { repo.torrentDetails(magnet, null) }
            assertTrue(d.files.isNotEmpty())
        }

        // Card art: the bearer is accepted on /api/stream/art (204 = no art yet), refused without it.
        val art = ArtUrls.torrentArt(a.server, "0123456789abcdef0123456789abcdef01234567")!!
        val images =
            defaultApiClient("smoke")
                .newBuilder()
                .addNetworkInterceptor(OwnApiBearerInterceptor(provider))
                .build()
        val withBearer = images.newCall(Request.Builder().url(art).build()).execute().use { it.code }
        assertTrue(withBearer == 204 || withBearer == 200 || withBearer == 302, "art with bearer: $withBearer")
        if (a.bearer != null) {
            val anonymous = defaultApiClient("smoke").newCall(Request.Builder().url(art).build()).execute().use { it.code }
            assertEquals(401, anonymous)
        }
    }
}
