package io.github.lgldsilva.jackui.tv.core.session

import io.github.lgldsilva.jackui.tv.core.api.ApiAuth
import io.github.lgldsilva.jackui.tv.core.api.SessionOutcome
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

class SessionAuthProviderTest {
    private val server = ServerUrl.parseOrNull("https://jackui.example.com")!!
    private val store = EncryptedCredentialStore(MemoryKv(), FakeCipher())
    private val probe = FakeProbe()
    private val sessions = FakeSessions()
    private val mgr = SessionManager(probe, sessions, store) { 1_000L }

    @Test
    fun `no session means no auth`() =
        runTest {
            assertNull(mgr.apiAuth())
            mgr.restore()
            assertNull(mgr.apiAuth())
        }

    @Test
    fun `open server gives auth without bearer`() =
        runTest {
            mgr.useServer(server, authEnabled = false)
            assertEquals(ApiAuth(server, null), mgr.apiAuth())
            assertTrue(mgr.apiAuth().toString().contains("bearer=none"))
        }

    @Test
    fun `paired session gives the bearer and invalidate forces a renewal`() =
        runTest {
            store.save(StoredCredentials(server.value, "jkd_k", 7, "alice"))
            sessions.outcomes += SessionOutcome.Opened(session("t1", 600_000))
            mgr.restore()
            val auth = mgr.apiAuth()
            assertEquals(ApiAuth(server, "t1"), auth)
            assertTrue(!auth.toString().contains("t1"))
            assertEquals(1, sessions.calls.size)

            // A stale rejection (another caller already renewed) does not force another renewal.
            mgr.invalidate("t0")
            assertEquals(ApiAuth(server, "t1"), mgr.apiAuth())
            assertEquals(1, sessions.calls.size)

            mgr.invalidate("t1")
            sessions.outcomes += SessionOutcome.Opened(session("t2", 600_000))
            assertEquals(ApiAuth(server, "t2"), mgr.apiAuth())
            assertEquals(2, sessions.calls.size)

            // Key revoked on renewal: no auth, state says why.
            mgr.invalidate("t2")
            sessions.outcomes += SessionOutcome.KeyRejected
            assertNull(mgr.apiAuth())
            assertIs<SessionState.Unpaired>(mgr.state.value)
        }
}
