package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.ApiAuth
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.AuthProvider
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import mockwebserver3.MockResponse
import mockwebserver3.MockWebServer
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.IOException
import kotlin.test.AfterTest
import kotlin.test.BeforeTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class OwnApiBearerInterceptorTest {
    private lateinit var own: MockWebServer
    private lateinit var other: MockWebServer

    @BeforeTest
    fun setUp() {
        own = MockWebServer().apply { start() }
        other = MockWebServer().apply { start() }
    }

    @AfterTest
    fun tearDown() {
        own.close()
        other.close()
    }

    private fun client(provider: AuthProvider) =
        OkHttpClient
            .Builder()
            .followRedirects(true)
            .addNetworkInterceptor(OwnApiBearerInterceptor(provider))
            .build()

    private fun provider(
        bearer: String?,
        failure: Exception? = null,
    ) = object : AuthProvider {
        var calls = 0

        override suspend fun apiAuth(): ApiAuth? {
            calls++
            failure?.let { throw it }
            return ApiAuth(ServerUrl.parseOrNull(own.url("/").toString())!!, bearer)
        }

        override suspend fun invalidate(rejectedBearer: String) = Unit
    }

    private fun get(
        c: OkHttpClient,
        url: String,
    ) = c.newCall(Request.Builder().url(url).build()).execute().close()

    @Test
    fun `own api paths get the bearer, redirect targets do not`() {
        own.enqueue(
            MockResponse
                .Builder()
                .code(302)
                .addHeader("Location", other.url("/api/poster.jpg"))
                .build(),
        )
        other.enqueue(MockResponse.Builder().code(200).build())
        get(client(provider("tok")), own.url("/api/stream/art/x").toString())
        assertEquals("Bearer tok", own.takeRequest().headers["Authorization"])
        assertNull(other.takeRequest().headers["Authorization"])
    }

    @Test
    fun `a keystore failure loads the image without the header instead of crashing`() {
        own.enqueue(MockResponse.Builder().code(200).build())
        get(client(provider("tok", Exception("keystore busy"))), own.url("/api/x").toString())
        assertNull(own.takeRequest().headers["Authorization"])
    }

    @Test
    fun `non-api images never touch the session`() {
        own.enqueue(MockResponse.Builder().code(200).build())
        val p = provider("tok")
        get(client(p), own.url("/t/p/w500/poster.jpg").toString())
        assertEquals(0, p.calls)
        assertNull(own.takeRequest().headers["Authorization"])
    }

    @Test
    fun `no bearer for other paths, open servers, unsafe tokens or a failed renewal`() {
        repeat(4) { own.enqueue(MockResponse.Builder().code(200).build()) }
        get(client(provider("tok")), own.url("/index.html").toString())
        get(client(provider(null)), own.url("/api/x").toString())
        get(client(provider("a b")), own.url("/api/x").toString())
        get(client(provider("tok", ApiException.Network(IOException("offline")))), own.url("/api/x").toString())
        repeat(4) { assertNull(own.takeRequest().headers["Authorization"]) }
    }
}
