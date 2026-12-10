package io.github.lgldsilva.jackui.tv.core.api

import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import mockwebserver3.MockResponse
import mockwebserver3.MockWebServer
import kotlin.test.AfterTest
import kotlin.test.BeforeTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNull
import kotlin.test.assertTrue

class CatalogClientTest {
    private lateinit var mock: MockWebServer
    private lateinit var auth: ApiAuth
    private val api = CatalogClient(defaultApiClient("test-agent"))

    @BeforeTest
    fun setUp() {
        mock = MockWebServer()
        mock.start()
        auth = ApiAuth(ServerUrl.parseOrNull(mock.url("/").toString())!!, "tok-1")
    }

    @AfterTest
    fun tearDown() = mock.close()

    private fun respond(
        code: Int,
        body: String,
    ) = mock.enqueue(
        MockResponse
            .Builder()
            .code(code)
            .body(body)
            .build(),
    )

    @Test
    fun `search sends query, category and bearer, parses the array`() =
        runTest {
            respond(
                200,
                """[{"title":"Movie 2024 1080p","magnetUri":"magnet:?xt=urn:btih:abc","seeders":12,"infoHash":"${HASH.uppercase()}"}]""",
            )
            val list = api.search(auth, "  the movie ", SearchCategory.MOVIES)
            assertEquals(1, list.size)
            assertEquals(HASH, list[0].infoHash)
            val req = mock.takeRequest()
            assertEquals("/api/search", req.url.encodedPath)
            assertEquals("the movie", req.url.queryParameter("q"))
            assertEquals("2000", req.url.queryParameter("category"))
            assertEquals("Bearer tok-1", req.headers["Authorization"])
            assertEquals("application/json", req.headers["Accept"])
        }

    @Test
    fun `search without category or bearer`() =
        runTest {
            respond(200, "null")
            assertTrue(api.search(auth.copy(bearer = null), "x").isEmpty())
            val req = mock.takeRequest()
            assertNull(req.url.queryParameter("category"))
            assertNull(req.headers["Authorization"])
        }

    @Test
    fun `search rejects an empty query and a header-unsafe token`() =
        runTest {
            assertFailsWith<IllegalArgumentException> { api.search(auth, "   ") }
            assertFailsWith<IllegalArgumentException> { api.search(auth.copy(bearer = "a b"), "x") }
        }

    @Test
    fun `http errors carry the server message`() =
        runTest {
            respond(502, """{"error":"jackett down"}""")
            val e = assertFailsWith<ApiException.Http> { api.search(auth, "x") }
            assertEquals(502, e.status)
            assertEquals("jackett down", e.serverMessage)
            respond(500, "<html>oops</html>")
            assertNull(assertFailsWith<ApiException.Http> { api.favorites(auth) }.serverMessage)
            respond(500, "[1]")
            assertEquals(500, assertFailsWith<ApiException.Http> { api.favorites(auth) }.status)
            respond(500, "")
            assertEquals(500, assertFailsWith<ApiException.Http> { api.favorites(auth) }.status)
        }

    @Test
    fun `off-contract bodies are protocol errors`() =
        runTest {
            respond(200, """{"not":"a list"}""")
            assertFailsWith<ApiException.Protocol> { api.favorites(auth) }
            respond(200, "<html>")
            assertFailsWith<ApiException.Protocol> { api.trending(auth) }
        }

    @Test
    fun `redirects are refused`() =
        runTest {
            mock.enqueue(
                MockResponse
                    .Builder()
                    .code(302)
                    .addHeader("Location", "https://evil.example/")
                    .build(),
            )
            assertFailsWith<ApiException.Redirect> { api.trending(auth) }
        }

    @Test
    fun `library passes the limit`() =
        runTest {
            respond(200, """[{"infoHash":"$HASH","name":"A","resumeSeconds":10,"durationSeconds":100}]""")
            assertEquals("A", api.library(auth, 40).single().name)
            assertEquals("40", mock.takeRequest().url.queryParameter("limit"))
            assertFailsWith<IllegalArgumentException> { api.library(auth, 0) }
        }

    @Test
    fun `trending and favorites`() =
        runTest {
            respond(200, """[{"tmdbId":1,"title":"T","year":2024,"posterUrl":"https://image.tmdb.org/p.jpg","kind":"movie"}]""")
            assertEquals("T", api.trending(auth).single().title)
            assertEquals("/api/tmdb/trending", mock.takeRequest().url.encodedPath)
            respond(200, """[{"name":"Fav","infoHash":"$HASH","magnet":"magnet:?x"}]""")
            assertEquals("Fav", api.favorites(auth).single().name)
            assertEquals("/api/stream/favorites", mock.takeRequest().url.encodedPath)
        }

    @Test
    fun `add favorite posts the web's payload`() =
        runTest {
            respond(200, """{"message":"favorited"}""")
            api.addFavorite(auth, "Name", HASH, "magnet:?xt=urn:btih:$HASH")
            val req = mock.takeRequest()
            assertEquals("POST", req.method)
            assertEquals("/api/stream/favorite", req.url.encodedPath)
            val body = Json.parseToJsonElement(req.body!!.utf8()).jsonObject
            assertEquals("Name", body["name"]!!.jsonPrimitive.content)
            assertEquals(HASH, body["infoHash"]!!.jsonPrimitive.content)
            assertEquals("manual", body["reason"]!!.jsonPrimitive.content)
            assertFailsWith<IllegalArgumentException> { api.addFavorite(auth, " ", HASH, "") }
        }

    @Test
    fun `remove favorite encodes the name as one path segment`() =
        runTest {
            respond(200, """{"message":"unfavorited"}""")
            api.removeFavorite(auth, "Show S01/E02 ? #1")
            val req = mock.takeRequest()
            assertEquals("DELETE", req.method)
            assertEquals("/api/stream/favorite/Show%20S01%2FE02%20%3F%20%231", req.url.encodedPath)
            assertFailsWith<IllegalArgumentException> { api.removeFavorite(auth, "") }
        }

    @Test
    fun `torrent details posts magnet and normalized hash`() =
        runTest {
            respond(
                200,
                """{"infoHash":"$HASH","name":"Pack","totalSize":30,"peers":4,"seeders":2,"primaryFile":1,
                   "files":[{"index":0,"path":"Pack/a.srt","size":10},{"index":1,"path":"Pack/b.mkv","size":20,"isVideo":true}]}""",
            )
            val d = api.torrentDetails(auth, "magnet:?xt=urn:btih:$HASH", HASH.uppercase())
            assertEquals(2, d.files.size)
            assertEquals(1, d.primaryFile)
            val req = mock.takeRequest()
            assertEquals("/api/stream/add", req.url.encodedPath)
            val body = Json.parseToJsonElement(req.body!!.utf8()).jsonObject
            assertEquals(HASH, body["infoHash"]!!.jsonPrimitive.content)

            respond(200, """{"infoHash":"$HASH","files":[]}""")
            api.torrentDetails(auth, "https://jackett/dl/1", "nope")
            assertNull(Json.parseToJsonElement(mock.takeRequest().body!!.utf8()).jsonObject["infoHash"])
            assertFailsWith<IllegalArgumentException> { api.torrentDetails(auth, " ", null) }
        }

    companion object {
        const val HASH = "0123456789abcdef0123456789abcdef01234567"
    }
}
