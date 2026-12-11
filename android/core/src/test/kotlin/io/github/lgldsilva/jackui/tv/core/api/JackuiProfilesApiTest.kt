package io.github.lgldsilva.jackui.tv.core.api

import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.test.runTest
import mockwebserver3.MockResponse
import mockwebserver3.MockWebServer
import kotlin.test.AfterTest
import kotlin.test.BeforeTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertTrue

/** `GET /api/auth/device/profiles` (docs/api/openapi.yaml `deviceProfiles`). */
class JackuiProfilesApiTest {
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
    fun `lists the profiles with the device key`() =
        runTest {
            respond(
                200,
                """{"deviceId":"tv-1","profiles":[
                    {"deviceKeyId":7,"userId":3,"username":"alice","hasPin":false},
                    {"deviceKeyId":9,"userId":4,"username":"bob","hasPin":true}]}""",
            )
            val out = api.listProfiles(server, "jkd_k")
            assertEquals(
                ProfilesOutcome.Listed(
                    "tv-1",
                    listOf(DeviceProfile(7, 3, "alice", false), DeviceProfile(9, 4, "bob", true)),
                ),
                out,
            )
            val req = mock.takeRequest()
            assertEquals("GET", req.method)
            assertEquals("/api/auth/device/profiles", req.url.encodedPath)
            assertEquals("Device jkd_k", req.headers["Authorization"])
        }

    @Test
    fun `malformed entries are skipped, duplicates dropped`() =
        runTest {
            respond(
                200,
                """{"deviceId":"tv-1","profiles":[
                    {"deviceKeyId":"7","userId":3,"username":"str-id","hasPin":false},
                    {"deviceKeyId":8,"userId":"3","username":"str-user","hasPin":false},
                    {"deviceKeyId":9,"userId":3,"username":"  ","hasPin":false},
                    {"deviceKeyId":10,"userId":3,"username":"nopin"},
                    {"deviceKeyId":11,"userId":3,"username":"pin-string","hasPin":"true"},
                    {"deviceKeyId":12,"userId":3,"username":"${"x".repeat(129)}","hasPin":false},
                    "not-an-object",
                    {"deviceKeyId":13,"userId":5,"username":" carol ","hasPin":true},
                    {"deviceKeyId":13,"userId":5,"username":"dup","hasPin":true}]}""",
            )
            val out = api.listProfiles(server, "jkd_k") as ProfilesOutcome.Listed
            assertEquals(listOf(DeviceProfile(13, 5, "carol", true)), out.profiles)
        }

    @Test
    fun `at most 50 profiles are kept`() =
        runTest {
            val items = (1..60).joinToString(",") { """{"deviceKeyId":$it,"userId":$it,"username":"u$it","hasPin":false}""" }
            respond(200, """{"deviceId":"tv","profiles":[$items]}""")
            assertEquals(50, (api.listProfiles(server, "k") as ProfilesOutcome.Listed).profiles.size)
        }

    @Test
    fun `off-contract bodies are protocol errors`() =
        runTest {
            for (body in listOf("""{"profiles":[]}""", """{"deviceId":"","profiles":[]}""", """{"deviceId":"tv"}""")) {
                respond(200, body)
                assertFailsWith<ApiException.Protocol> { api.listProfiles(server, "k") }
            }
        }

    @Test
    fun `only invalid_device_key revokes, other 401s are ambiguous`() =
        runTest {
            respond(401, """{"error":"invalid device key","code":"invalid_device_key"}""")
            assertEquals(ProfilesOutcome.KeyRevoked, api.listProfiles(server, "k"))
            respond(401, """{"error":"unauthorized","code":"unauthorized"}""")
            assertEquals(ProfilesOutcome.KeyRejected, api.listProfiles(server, "k"))
        }

    @Test
    fun `503 and other failures throw so the key is kept`() =
        runTest {
            respond(503, """{"error":"device keys unavailable","code":"service_unavailable"}""")
            val e = assertFailsWith<ApiException.Http> { api.listProfiles(server, "k") }
            assertEquals(503, e.status)
            assertTrue(e.transient)
            respond(403, """{"error":"forbidden","code":"forbidden"}""")
            assertEquals(403, assertFailsWith<ApiException.Http> { api.listProfiles(server, "k") }.status)
        }

    @Test
    fun `a key that is not a single header token is refused locally`() =
        runTest {
            assertFailsWith<IllegalArgumentException> { api.listProfiles(server, "a b") }
            assertFailsWith<IllegalArgumentException> { api.listProfiles(server, "a\nb") }
            assertEquals(0, mock.requestCount)
        }
}
