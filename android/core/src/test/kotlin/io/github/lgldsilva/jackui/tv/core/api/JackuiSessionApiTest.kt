package io.github.lgldsilva.jackui.tv.core.api

import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.test.runTest
import mockwebserver3.MockResponse
import mockwebserver3.MockWebServer
import java.time.Instant
import kotlin.test.AfterTest
import kotlin.test.BeforeTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** `POST /api/auth/device/session` (device key → session). */
class JackuiSessionApiTest {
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
    fun `lifetimes are measured on the server clock`() =
        runTest {
            // server clock: 10 min before the token's expiry; the TV clock is irrelevant
            mock.enqueue(
                MockResponse
                    .Builder()
                    .body(PairingFixtures.SESSION)
                    .addHeader("Date", "Mon, 21 Sep 2026 13:23:20 GMT")
                    .build(),
            )
            val s = assertIs<SessionOutcome.Opened>(api.openSession(server, "jkd_k", null)).session
            assertEquals(600_123L, s.accessTtlMs)
            assertEquals(
                Instant.parse("2026-09-21T13:46:40Z").toEpochMilli() - Instant.parse("2026-09-21T13:23:20Z").toEpochMilli(),
                s.mediaTtlMs,
            )
        }

    @Test
    fun `lifetimes fall back to the local clock and never go negative`() {
        val body =
            kotlinx.serialization.json.Json
                .parseToJsonElement(PairingFixtures.SESSION) as kotlinx.serialization.json.JsonObject
        val expires = Instant.parse("2026-09-21T13:33:20.123Z").toEpochMilli()
        assertEquals(1_000L, Parsers.session(body, null, localNowMs = expires - 1_000).accessTtlMs)
        assertEquals(0L, Parsers.session(body, expires + 5_000).accessTtlMs)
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
            respond(403, """{"error":"forbidden by proxy"}""")
            assertEquals(403, assertFailsWith<ApiException.Http> { api.openSession(server, "jkd_k", null) }.status)
            respond(403, """{"error":"account disabled","status":"disabled"}""")
            assertEquals(SessionOutcome.AccountInactive("disabled"), api.openSession(server, "jkd_k", null))
            respond(429, """{"error":"slow"}""")
            assertEquals(429, assertFailsWith<ApiException.Http> { api.openSession(server, "jkd_k", null) }.status)
        }

    @Test
    fun `only 401 invalid_device_key revokes the key, transient failures never do (#379)`() =
        runTest {
            respond(401, """{"error":"invalid device key","code":"invalid_device_key"}""")
            assertEquals(SessionOutcome.KeyRevoked, api.openSession(server, "jkd_k", null))
            // pre-#379 servers: a bare 401 may be a failed key lookup → ambiguous, keep the key
            respond(401, """{"error":"invalid device key","code":"unauthorized"}""")
            assertEquals(SessionOutcome.KeyRejected, api.openSession(server, "jkd_k", null))
            respond(401, "")
            assertEquals(SessionOutcome.KeyRejected, api.openSession(server, "jkd_k", null))
            // a PIN answer never revokes, whatever else it carries
            respond(401, """{"error":"device PIN required","pinRequired":true,"code":"invalid_device_key"}""")
            assertEquals(SessionOutcome.PinRequired(wrongPin = false), api.openSession(server, "jkd_k", null))
            // the code only counts on a 401
            respond(503, """{"error":"device session temporarily unavailable","code":"invalid_device_key"}""")
            val unavailable = assertFailsWith<ApiException.Http> { api.openSession(server, "jkd_k", null) }
            assertEquals(503, unavailable.status)
            assertTrue(unavailable.transient)
            respond(500, """{"error":"boom"}""")
            assertTrue(assertFailsWith<ApiException.Http> { api.openSession(server, "jkd_k", null) }.transient)
        }

    @Test
    fun `open session refuses a key that could inject headers`() =
        runTest {
            assertFailsWith<IllegalArgumentException> { api.openSession(server, "jkd\r\nX: y", null) }
            assertFailsWith<IllegalArgumentException> { api.openSession(server, "jkd k", null) }
        }
}
