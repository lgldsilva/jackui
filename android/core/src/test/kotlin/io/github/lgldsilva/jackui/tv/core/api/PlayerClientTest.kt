package io.github.lgldsilva.jackui.tv.core.api

import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.double
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import mockwebserver3.MockResponse
import mockwebserver3.MockWebServer
import kotlin.test.AfterTest
import kotlin.test.BeforeTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class PlayerClientTest {
    private lateinit var mock: MockWebServer
    private lateinit var auth: ApiAuth
    private val api = PlayerClient(defaultApiClient("test-agent"))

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
    fun `subtitle text is fetched with the bearer from this server only`() =
        runTest {
            respond(200, "WEBVTT\n\n00:00.000 --> 00:01.000\nolá\n")
            val url = mock.url("/api/stream/subtrack/$HASH/1/4").toString()
            assertTrue(api.subtitleText(auth, url).contains("olá"))
            val req = mock.takeRequest()
            assertEquals("Bearer tok-1", req.headers["Authorization"])
            respond(502, "{\"error\":\"ffmpeg\"}")
            assertEquals(502, assertFailsWith<ApiException.Http> { api.subtitleText(auth, url) }.status)
            assertFailsWith<IllegalArgumentException> { api.subtitleText(auth, "https://evil.example/api/x") }
            assertFailsWith<IllegalArgumentException> { api.subtitleText(auth, mock.url("/other").toString()) }
            assertFailsWith<IllegalArgumentException> { api.subtitleText(auth, "not a url") }
            assertFailsWith<IllegalArgumentException> { api.subtitleText(ApiAuth(auth.server, "bad token"), url) }
            respond(200, "x".repeat((8 shl 20) + 1))
            assertFailsWith<ApiException.Protocol> { api.subtitleText(auth, url) }
            mock.close()
            assertFailsWith<ApiException> { api.subtitleText(auth, url) }
        }

    @Test
    fun `subtitle text works behind a path prefix`() =
        runTest {
            val prefixed = ApiAuth(ServerUrl.parseOrNull(mock.url("/jackui/").toString())!!, "tok-1")
            respond(200, "WEBVTT\n")
            assertEquals("WEBVTT\n", api.subtitleText(prefixed, mock.url("/jackui/api/stream/sidecar/$HASH/7").toString()))
            assertFailsWith<IllegalArgumentException> { api.subtitleText(prefixed, mock.url("/api/stream/sidecar/$HASH/7").toString()) }
        }

    @Test
    fun `active torrent is read without adding it`() =
        runTest {
            val catalog = CatalogClient(defaultApiClient("test-agent"))
            respond(200, """{"infoHash":"$HASH","name":"Pack","files":[{"index":0,"path":"Pack/a.mkv","size":10}]}""")
            assertEquals("Pack", catalog.activeTorrent(auth, HASH.uppercase()).name)
            val req = mock.takeRequest()
            assertEquals("GET", req.method)
            assertEquals("/api/stream/info/$HASH", req.url.encodedPath)
            assertFailsWith<IllegalArgumentException> { catalog.activeTorrent(auth, "nope") }
        }

    @Test
    fun `probe sends caps and parses the decision`() =
        runTest {
            respond(
                200,
                """{"audio":[{"index":1,"type":"audio","codec":"EAC3","language":"eng","default":true,"channels":6}],
                   "subtitles":[{"index":2,"codec":"subrip","language":"por","forced":true},{"index":3,"codec":"hdmv_pgs_subtitle","image":true}],
                   "chapters":[],"durationSec":5400.5,"videoCodec":"hevc","container":"matroska","audioCodec":"eac3",
                   "needsTranscode":true,"videoWidth":3840,"videoHeight":2160,"playMethod":"direct"}""",
            )
            val p = api.probe(auth, HASH.uppercase(), 3, "hevc,mkv")
            assertEquals("direct", p.playMethod)
            assertEquals(5400.5, p.durationSec)
            assertEquals("matroska", p.container)
            assertEquals(2160, p.videoHeight)
            assertEquals("eac3", p.audio[0].codec)
            assertTrue(p.audio[0].isDefault)
            assertTrue(p.subtitles[0].forced)
            assertTrue(p.subtitles[1].image)
            val req = mock.takeRequest()
            assertEquals("/api/stream/probe/$HASH/3", req.url.encodedPath)
            assertEquals("hevc,mkv", req.url.queryParameter("caps"))
            assertEquals("Bearer tok-1", req.headers["Authorization"])
        }

    @Test
    fun `probe without caps sends no caps parameter`() =
        runTest {
            respond(200, """{"audio":null,"subtitles":null,"durationSec":0}""")
            val p = api.probe(auth, HASH, 0, " ")
            assertNull(p.playMethod)
            assertTrue(p.audio.isEmpty())
            assertNull(mock.takeRequest().url.queryParameter("caps"))
        }

    @Test
    fun `probe errors become http exceptions`() =
        runTest {
            respond(502, """{"error":"torrent not active"}""")
            val e = assertFailsWith<ApiException.Http> { api.probe(auth, HASH, 0, "") }
            assertEquals(502, e.status)
            assertTrue(e.transient)
        }

    @Test
    fun `sidecars and online subtitles`() =
        runTest {
            respond(200, """[{"index":4,"path":"Movie/Subs/pt.srt","size":10,"language":"pt","format":"srt"}]""")
            assertEquals(4, api.sidecars(auth, HASH, 1).single().index)
            assertEquals("/api/stream/sidecars/$HASH/1", mock.takeRequest().url.encodedPath)

            respond(200, """{"osHash":"x","results":[{"id":"777","language":"pt-BR","release":"Movie.2024","downloads":9}]}""")
            val online = api.onlineSubtitles(auth, HASH, 1, "pt-BR,pt")
            assertEquals("777", online.single().id)
            val req = mock.takeRequest()
            assertEquals("/api/subtitles/auto/$HASH/1", req.url.encodedPath)
            assertEquals("pt-BR,pt", req.url.queryParameter("langs"))

            respond(200, """{"results":[]}""")
            assertTrue(api.onlineSubtitles(auth, HASH, 1, "").isEmpty())
            assertNull(mock.takeRequest().url.queryParameter("langs"))
        }

    @Test
    fun `viewer lease is owner-keyed by playback id`() =
        runTest {
            respond(200, """{"message":"viewing"}""")
            api.openViewer(auth, HASH, "pb_1")
            val open = mock.takeRequest()
            assertEquals("POST", open.method)
            assertEquals("/api/stream/$HASH/viewer", open.url.encodedPath)
            assertEquals("pb_1", open.url.queryParameter("playback"))

            respond(200, """{"message":"released"}""")
            api.closeViewer(auth, HASH, "pb_1")
            val close = mock.takeRequest()
            assertEquals("DELETE", close.method)
            assertEquals("pb_1", close.url.queryParameter("playback"))

            assertFailsWith<IllegalArgumentException> { api.openViewer(auth, HASH, "bad id") }
            assertFailsWith<IllegalArgumentException> { api.closeViewer(auth, HASH, "") }
        }

    @Test
    fun `progress is a PUT with the native-client body`() =
        runTest {
            respond(200, """{"message":"saved"}""")
            api.saveProgress(auth, HASH, 2, 61.5, -1.0)
            val req = mock.takeRequest()
            assertEquals("PUT", req.method)
            assertEquals("/api/library/progress", req.url.encodedPath)
            val body = Json.parseToJsonElement(req.body!!.utf8()).jsonObject
            assertEquals(HASH, body["infoHash"]!!.jsonPrimitive.content)
            assertEquals(2, body["fileIndex"]!!.jsonPrimitive.int)
            assertEquals(61.5, body["position"]!!.jsonPrimitive.double)
            assertEquals(0.0, body["duration"]!!.jsonPrimitive.double)
            assertFailsWith<IllegalArgumentException> { api.saveProgress(auth, HASH, 2, Double.NaN, 1.0) }
        }

    @Test
    fun `invalid hash or file index never reach the network`() =
        runTest {
            assertFailsWith<IllegalArgumentException> { api.probe(auth, "nope", 0, "") }
            assertFailsWith<IllegalArgumentException> { api.sidecars(auth, HASH, -1) }
            assertEquals(0, mock.requestCount)
        }

    @Test
    fun `playback ids`() {
        assertTrue(PlaybackIds.isValid("a-B_9"))
        assertFalse(PlaybackIds.isValid("x".repeat(65)))
        assertFalse(PlaybackIds.isValid("a/b"))
    }

    companion object {
        const val HASH = "0123456789abcdef0123456789abcdef01234567"
    }
}
