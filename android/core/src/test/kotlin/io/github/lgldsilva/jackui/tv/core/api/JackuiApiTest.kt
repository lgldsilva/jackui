package io.github.lgldsilva.jackui.tv.core.api

import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runTest
import mockwebserver3.MockResponse
import mockwebserver3.MockWebServer
import okhttp3.OkHttpClient
import java.time.Duration
import kotlin.test.AfterTest
import kotlin.test.BeforeTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

class JackuiApiTest {
    private lateinit var mock: MockWebServer
    private lateinit var server: ServerUrl
    private val api = JackuiApi(defaultApiClient("test-agent"))

    @BeforeTest
    fun setUp() {
        mock = MockWebServer()
        mock.start()
        server = ServerUrl.parseOrNull(mock.url("/").toString())!!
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
    fun `status parses public build info`() =
        runTest {
            respond(200, """{"status":"ok","version":"v1.2.3","commit":"abc","role":"primary","degraded":true,"db":"ok"}""")
            val st = api.status(server)
            assertEquals(ServerStatus("v1.2.3", "abc", "primary", degraded = true), st)
            val req = mock.takeRequest()
            assertEquals("/status", req.url.encodedPath)
            assertEquals("test-agent", req.headers["User-Agent"])
        }

    @Test
    fun `status rejects a non JackUI body and http errors`() =
        runTest {
            respond(200, """{"hello":"world"}""")
            assertFailsWith<ApiException.Protocol> { api.status(server) }
            respond(200, """[1,2]""")
            assertFailsWith<ApiException.Protocol> { api.status(server) }
            respond(200, "<html>")
            assertFailsWith<ApiException.Protocol> { api.status(server) }
            respond(503, """{"error":"db down","code":"unavailable"}""")
            val e = assertFailsWith<ApiException.Http> { api.status(server) }
            assertEquals(503, e.status)
            assertEquals("db down", e.serverMessage)
            assertEquals("unavailable", e.code)
            assertTrue(e.transient)
        }

    @Test
    fun `status minimal body defaults`() =
        runTest {
            respond(200, """{"status":"ok"}""")
            assertEquals(ServerStatus("", null, null, false), api.status(server))
        }

    @Test
    fun `auth config`() =
        runTest {
            respond(200, """{"enabled":true}""")
            assertTrue(api.authEnabled(server))
            respond(200, """{}""")
            assertFailsWith<ApiException.Protocol> { api.authEnabled(server) }
            respond(404, "")
            assertEquals(404, assertFailsWith<ApiException.Http> { api.authEnabled(server) }.status)
            respond(500, "not json")
            assertNull(assertFailsWith<ApiException.Http> { api.authEnabled(server) }.serverMessage)
        }

    @Test
    fun `redirects are never followed`() =
        runTest {
            mock.enqueue(
                MockResponse
                    .Builder()
                    .code(302)
                    .addHeader("Location", "http://evil.example/")
                    .build(),
            )
            assertEquals(302, assertFailsWith<ApiException.Redirect> { api.status(server) }.status)
        }

    @Test
    fun `slow bodies are read off the caller thread`() =
        runTest {
            mock.enqueue(
                MockResponse
                    .Builder()
                    .body("""{"status":"ok","version":"v9"}""")
                    .bodyDelay(300, java.util.concurrent.TimeUnit.MILLISECONDS)
                    .throttleBody(4, 10, java.util.concurrent.TimeUnit.MILLISECONDS)
                    .build(),
            )
            assertEquals("v9", api.status(server).version)
        }

    @Test
    fun `cancelling the coroutine cancels the call`() =
        runTest {
            mock.enqueue(
                MockResponse
                    .Builder()
                    .body("{}")
                    .headersDelay(5, java.util.concurrent.TimeUnit.SECONDS)
                    .build(),
            )
            val job = launch(kotlinx.coroutines.Dispatchers.IO) { api.status(server) }
            mock.takeRequest()
            job.cancelAndJoin()
            assertTrue(job.isCancelled)
        }

    @Test
    fun `oversized bodies are refused`() =
        runTest {
            respond(200, """{"status":"${"x".repeat(MAX_BODY_BYTES.toInt())}"}""")
            assertFailsWith<ApiException.Protocol> { api.status(server) }
        }

    @Test
    fun `network and timeout failures are mapped`() =
        runTest {
            val dead = ServerUrl.parseOrNull("http://127.0.0.1:1")!!
            val e = assertFailsWith<ApiException.Network> { api.status(dead) }
            assertTrue(e.transient)
            assertEquals(false, e.unknownHost)

            val slow = JackuiApi(OkHttpClient.Builder().readTimeout(Duration.ofMillis(100)).build())
            mock.enqueue(
                MockResponse
                    .Builder()
                    .body("{}")
                    .headersDelay(2, java.util.concurrent.TimeUnit.SECONDS)
                    .build(),
            )
            assertIs<ApiException.Timeout>(assertFailsWith<ApiException> { slow.status(server) })
        }

    @Test
    fun `start pairing sends the device and validates the offer`() =
        runTest {
            respond(200, PairingFixtures.START)
            val offer = api.startPairing(server, DeviceDescriptor("tv-1", "Sala", "Shield"))
            assertEquals("dc-123", offer.deviceCode)
            assertEquals("ABCD-EFGH", offer.userCode)
            assertEquals(server.value + "/link?code=ABCD-EFGH", offer.verificationUrl)
            assertEquals(600, offer.expiresInSeconds)
            assertEquals(5, offer.intervalSeconds)
            assertTrue("dc-123" !in offer.toString())
            val req = mock.takeRequest()
            assertEquals("POST", req.method)
            assertEquals("/api/auth/device/start", req.url.encodedPath)
            assertEquals("""{"deviceId":"tv-1","name":"Sala","model":"Shield"}""", req.body?.utf8())
        }

    @Test
    fun `start pairing rejects off-contract offers`() =
        runTest {
            val bad =
                listOf(
                    PairingFixtures.START.replace("\"/link?code=ABCD-EFGH\"", "\"https://evil.example/link\""),
                    PairingFixtures.START.replace("\"/link?code=ABCD-EFGH\"", "null"),
                    PairingFixtures.START.replace("ABCD-EFGH\",\"verification", "abcd efgh\",\"verification"),
                    PairingFixtures.START.replace("\"expiresIn\":600", "\"expiresIn\":0"),
                    PairingFixtures.START.replace("\"interval\":5", "\"interval\":9999"),
                    PairingFixtures.START.replace("\"dc-123\"", "\"dc 123\""),
                    PairingFixtures.START.replace("\"dc-123\"", "\"\""),
                    PairingFixtures.START.replace("\"dc-123\"", "123"),
                    PairingFixtures.START.replace("\"interval\":5", "\"interval\":\"x\""),
                )
            for (body in bad) {
                respond(200, body)
                assertFailsWith<ApiException.Protocol>(body) { api.startPairing(server, DeviceDescriptor("tv", "n", "m")) }
            }
            respond(429, """{"error":"too many pending pairings","code":"rate_limited"}""")
            val e = assertFailsWith<ApiException.Http> { api.startPairing(server, DeviceDescriptor("tv", "n", "m")) }
            assertEquals(429, e.status)
            assertTrue(e.transient)
        }

    @Test
    fun `poll maps RFC 8628 errors`() =
        runTest {
            respond(400, """{"error":"authorization_pending"}""")
            assertEquals(PairingPoll.Pending, api.pollPairing(server, "dc"))
            respond(400, """{"error":"slow_down","interval":10}""")
            assertEquals(PairingPoll.SlowDown(10), api.pollPairing(server, "dc"))
            respond(400, """{"error":"slow_down"}""")
            assertEquals(PairingPoll.SlowDown(null), api.pollPairing(server, "dc"))
            respond(400, """{"error":"expired_token"}""")
            assertEquals(PairingPoll.Expired, api.pollPairing(server, "dc"))
            respond(400, """{"error":"access_denied"}""")
            assertEquals(PairingPoll.Denied, api.pollPairing(server, "dc"))
            respond(400, """{"error":"deviceCode required"}""")
            assertEquals(400, assertFailsWith<ApiException.Http> { api.pollPairing(server, "dc") }.status)
            respond(502, "")
            assertEquals(502, assertFailsWith<ApiException.Http> { api.pollPairing(server, "dc") }.status)
            repeat(5) { mock.takeRequest() }
            assertEquals("""{"deviceCode":"dc"}""", mock.takeRequest().body?.utf8())
        }

    @Test
    fun `poll approval returns the device key bundle`() =
        runTest {
            respond(200, PairingFixtures.APPROVED)
            val approved = assertIs<PairingPoll.Approved>(api.pollPairing(server, "dc")).device
            assertEquals("jkd_secret", approved.deviceKey)
            assertEquals(7L, approved.deviceKeyId)
            assertEquals("tv-1", approved.deviceId)
            assertEquals("acc.jwt", approved.session.accessToken)
            assertEquals(
                java.time.Instant
                    .parse("2026-09-21T13:33:20Z")
                    .toEpochMilli(),
                approved.session.expiresAtEpochMs,
            )
            assertEquals(UserInfo(3, "alice", "user"), approved.session.user)
            assertTrue("jkd_secret" !in approved.toString())
        }

    @Test
    fun `poll approval rejects malformed bundles`() =
        runTest {
            val bad =
                listOf(
                    PairingFixtures.APPROVED.replace("\"jkd_secret\"", "\"\""),
                    PairingFixtures.APPROVED.replace("\"deviceKeyId\":7", "\"deviceKeyId\":\"7\""),
                    PairingFixtures.APPROVED.replace("\"deviceId\":\"tv-1\",", ""),
                    PairingFixtures.APPROVED.replace("2026-09-21T13:33:20Z\",\"mediaToken", "yesterday\",\"mediaToken"),
                    PairingFixtures.APPROVED.replace("\"username\":\"alice\",", ""),
                    PairingFixtures.APPROVED.replace("\"acc.jwt\"", "\"" + "a".repeat(9000) + "\""),
                )
            for (body in bad) {
                respond(200, body)
                assertFailsWith<ApiException.Protocol>(body) { api.pollPairing(server, "dc") }
            }
        }

    @Test
    fun `open session sends the device key and maps outcomes`() =
        runTest {
            respond(200, PairingFixtures.SESSION)
            val opened = assertIs<SessionOutcome.Opened>(api.openSession(server, "jkd_k", null))
            assertNull(opened.session.user)
            assertTrue("acc2.jwt" !in opened.session.toString() && "media2.jwt" !in opened.session.toString())
            val req = mock.takeRequest()
            assertEquals("Device jkd_k", req.headers["Authorization"])
            assertEquals("{}", req.body?.utf8())

            respond(401, """{"error":"device PIN required","pinRequired":true}""")
            assertEquals(SessionOutcome.PinRequired(wrongPin = false), api.openSession(server, "jkd_k", ""))
            respond(401, """{"error":"invalid device PIN","pinRequired":true}""")
            assertEquals(SessionOutcome.PinRequired(wrongPin = true), api.openSession(server, "jkd_k", "1234"))
            assertEquals(2, mock.requestCount - 1)
            mock.takeRequest()
            assertEquals("""{"pin":"1234"}""", mock.takeRequest().body?.utf8())

            respond(401, """{"error":"invalid device key"}""")
            assertEquals(SessionOutcome.KeyRejected, api.openSession(server, "jkd_k", null))
            respond(429, """{"error":"locked","pinRequired":true}""")
            assertEquals(SessionOutcome.PinLocked, api.openSession(server, "jkd_k", "1"))
            respond(403, """{"error":"account disabled","status":"disabled"}""")
            assertEquals(SessionOutcome.AccountInactive("disabled"), api.openSession(server, "jkd_k", null))
            respond(429, """{"error":"slow"}""")
            assertEquals(429, assertFailsWith<ApiException.Http> { api.openSession(server, "jkd_k", null) }.status)
        }

    @Test
    fun `open session refuses a key that could inject headers`() =
        runTest {
            assertFailsWith<IllegalArgumentException> { api.openSession(server, "jkd\r\nX: y", null) }
            assertFailsWith<IllegalArgumentException> { api.openSession(server, "jkd k", null) }
        }

    @Test
    fun `exception messages and transient flags`() {
        assertEquals("HTTP 500", ApiException.Http(500, null, null).message)
        assertEquals("HTTP 400: nope", ApiException.Http(400, "nope", null).message)
        assertEquals(false, ApiException.Http(400, null, null).transient)
        assertEquals(false, ApiException.Redirect(301).transient)
        assertEquals(false, ApiException.Protocol("x").transient)
        assertEquals(false, ApiException.Tls(javax.net.ssl.SSLHandshakeException("x")).transient)
        assertTrue(ApiException.Network(java.net.UnknownHostException("h")).unknownHost)
        assertIs<ApiException.Tls>(mapIoException(javax.net.ssl.SSLPeerUnverifiedException("x")))
        assertIs<ApiException.Timeout>(mapIoException(java.net.SocketTimeoutException("x")))
        assertIs<ApiException.Timeout>(mapIoException(java.io.InterruptedIOException("x")))
        assertIs<ApiException.Network>(mapIoException(java.io.IOException("x")))
    }
}
