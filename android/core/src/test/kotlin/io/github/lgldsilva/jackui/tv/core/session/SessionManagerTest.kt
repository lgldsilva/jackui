package io.github.lgldsilva.jackui.tv.core.session

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.PairedDevice
import io.github.lgldsilva.jackui.tv.core.api.SessionOutcome
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.test.runTest
import java.io.IOException
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertIs
import kotlin.test.assertNull

class SessionManagerTest {
    private val server = ServerUrl.parseOrNull("https://jackui.example.com")!!
    private val store = EncryptedCredentialStore(MemoryKv(), FakeCipher())
    private val probe = FakeProbe()
    private val sessions = FakeSessions()
    private var now = 1_000_000L
    private val mgr = SessionManager(probe, sessions, store) { now }

    private suspend fun paired() = store.save(StoredCredentials(server.value, "jkd_k", 7, "alice"))

    @Test
    fun `restore without saved server`() =
        runTest {
            assertEquals(SessionState.Loading, mgr.state.value)
            mgr.restore()
            assertEquals(SessionState.NoServer, mgr.state.value)
        }

    @Test
    fun `restore with an invalid saved server clears it`() =
        runTest {
            store.save(StoredCredentials("ftp://x"))
            mgr.restore()
            assertEquals(SessionState.NoServer, mgr.state.value)
            assertNull(store.load())
        }

    @Test
    fun `restore open server and unpaired server`() =
        runTest {
            store.save(StoredCredentials(server.value))
            probe.authEnabled = false
            mgr.restore()
            assertEquals(SessionState.Authenticated(server, null, open = true), mgr.state.value)
            assertEquals(null, mgr.accessToken())
            probe.authEnabled = true
            mgr.restore()
            assertEquals(SessionState.Unpaired(server), mgr.state.value)
        }

    @Test
    fun `restore paired opens a session`() =
        runTest {
            paired()
            sessions.outcomes += SessionOutcome.Opened(session("t1", 600_000))
            mgr.restore()
            assertEquals(SessionState.Authenticated(server, ALICE, open = false), mgr.state.value)
            assertEquals("t1", mgr.accessToken())
            assertEquals("m-t1", mgr.mediaToken())
            assertEquals(listOf<Pair<String, String?>>("jkd_k" to null), sessions.calls)
        }

    @Test
    fun `restore offline keeps credentials`() =
        runTest {
            paired()
            probe.failure = ApiException.Network(IOException("down"))
            mgr.restore()
            assertIs<SessionState.Unavailable>(mgr.state.value)
            assertEquals("jkd_k", store.load()?.deviceKey)
        }

    @Test
    fun `token renews near expiry`() =
        runTest {
            paired()
            sessions.outcomes += SessionOutcome.Opened(session("t1", 100_000))
            sessions.outcomes += SessionOutcome.Opened(session("t2", 700_000))
            mgr.restore()
            assertEquals("t1", mgr.accessToken())
            now += 50_000 // 50 s left < 60 s margin
            assertEquals("t2", mgr.accessToken())
            assertEquals("t2", mgr.accessToken())
            assertEquals(2, sessions.calls.size)
        }

    @Test
    fun `revoked key on renew goes back to pairing`() =
        runTest {
            paired()
            sessions.outcomes += SessionOutcome.Opened(session("t1", 10_000))
            sessions.outcomes += SessionOutcome.KeyRejected
            mgr.restore()
            assertNull(mgr.accessToken())
            assertEquals(SessionState.Unpaired(server, keptKey = true), mgr.state.value)
            // kept: a 401 may be a transient key-lookup failure; a new pairing overwrites it
            assertEquals(StoredCredentials(server.value, "jkd_k", 7, "alice"), store.load())
            assertNull(mgr.accessToken())
            assertEquals(2, sessions.calls.size)
        }

    @Test
    fun `invalid_device_key at start-up forgets the key but keeps the server and device id`() =
        runTest {
            paired()
            val deviceId = store.deviceId()
            sessions.outcomes += SessionOutcome.KeyRevoked
            mgr.restore()
            assertEquals(SessionState.Unpaired(server), mgr.state.value)
            assertEquals(StoredCredentials(server.value), store.load())
            assertEquals(deviceId, store.deviceId())
            assertNull(mgr.accessToken())
        }

    @Test
    fun `invalid_device_key on renew forgets the key`() =
        runTest {
            paired()
            sessions.outcomes += SessionOutcome.Opened(session("t1", 10_000))
            sessions.outcomes += SessionOutcome.KeyRevoked
            mgr.restore()
            assertNull(mgr.accessToken())
            assertEquals(SessionState.Unpaired(server), mgr.state.value)
            assertEquals(StoredCredentials(server.value), store.load())
            assertNull(mgr.mediaToken())
        }

    @Test
    fun `invalid_device_key after a PIN forgets the key`() =
        runTest {
            paired()
            sessions.outcomes += SessionOutcome.PinRequired(wrongPin = false)
            mgr.restore()
            sessions.outcomes += SessionOutcome.KeyRevoked
            mgr.submitPin("1234")
            assertEquals(SessionState.Unpaired(server), mgr.state.value)
            assertEquals(StoredCredentials(server.value), store.load())
        }

    @Test
    fun `a 503 never forgets the key, at start-up or on renew`() =
        runTest {
            paired()
            val unavailable = ApiException.Http(503, "device session temporarily unavailable", null)
            sessions.failure = unavailable
            mgr.restore()
            assertEquals(SessionState.Unavailable(server, unavailable), mgr.state.value)
            assertEquals("jkd_k", store.load()?.deviceKey)

            sessions.failure = null
            sessions.outcomes += SessionOutcome.Opened(session("t1", 10_000))
            mgr.restore()
            sessions.failure = unavailable
            assertEquals(503, assertFailsWith<ApiException.Http> { mgr.accessToken() }.status)
            assertIs<SessionState.Authenticated>(mgr.state.value)
            assertEquals(StoredCredentials(server.value, "jkd_k", 7, "alice"), store.load())
        }

    @Test
    fun `a revoked key that cannot be forgotten now is kept for the next attempt`() =
        runTest {
            val kv = FailingWritesKv()
            val s = EncryptedCredentialStore(kv, FakeCipher())
            s.save(StoredCredentials(server.value, "jkd_k", 7, "alice"))
            kv.failWrites = true
            val m = SessionManager(probe, sessions, s) { now }
            sessions.outcomes += SessionOutcome.KeyRevoked
            m.restore()
            assertEquals(SessionState.Unpaired(server, keptKey = true), m.state.value)
            assertEquals("jkd_k", s.load()?.deviceKey)

            // storage works again: the next attempt gets the same answer and forgets it
            kv.failWrites = false
            sessions.outcomes += SessionOutcome.KeyRevoked
            m.restore()
            assertEquals(SessionState.Unpaired(server), m.state.value)
            assertEquals(StoredCredentials(server.value), s.load())
        }

    @Test
    fun `media token honours its own lifetime`() =
        runTest {
            paired()
            sessions.outcomes += SessionOutcome.Opened(session("t1", 600_000))
            mgr.restore()
            assertEquals("m-t1", mgr.mediaToken())
            now += 601_001
            assertNull(mgr.mediaToken())
        }

    @Test
    fun `restore with a failing credential store`() =
        runTest {
            val kv = MemoryKv()
            val cipher = FakeCipher()
            val broken = EncryptedCredentialStore(kv, cipher)
            broken.save(StoredCredentials(server.value, "jkd_k", 7, "alice"))
            cipher.failure = java.security.KeyStoreException("busy")
            val m = SessionManager(probe, sessions, broken) { now }
            m.restore()
            assertIs<SessionState.StorageUnavailable>(m.state.value)

            cipher.failure = null
            sessions.outcomes += SessionOutcome.PinRequired(wrongPin = false)
            m.restore()
            cipher.failure = java.security.KeyStoreException("busy")
            m.submitPin("1234")
            assertIs<SessionState.StorageUnavailable>(m.state.value)
            m.logout()
            assertEquals(SessionState.NoServer, m.state.value)
        }

    @Test
    fun `renew with the key gone from storage`() =
        runTest {
            paired()
            sessions.outcomes += SessionOutcome.Opened(session("t1", 10_000))
            mgr.restore()
            store.save(StoredCredentials(server.value))
            assertNull(mgr.accessToken())
            assertEquals(SessionState.Unpaired(server), mgr.state.value)
        }

    @Test
    fun `renew network failure propagates and keeps the state`() =
        runTest {
            paired()
            sessions.outcomes += SessionOutcome.Opened(session("t1", 10_000))
            mgr.restore()
            sessions.failure = ApiException.Timeout(IOException("slow"))
            assertFailsWith<ApiException.Timeout> { mgr.accessToken() }
            assertIs<SessionState.Authenticated>(mgr.state.value)
        }

    @Test
    fun `pin flow`() =
        runTest {
            paired()
            sessions.outcomes += SessionOutcome.PinRequired(wrongPin = false)
            mgr.restore()
            assertEquals(SessionState.PinRequired(server, "alice"), mgr.state.value)
            assertNull(mgr.accessToken())

            sessions.outcomes += SessionOutcome.PinRequired(wrongPin = true)
            mgr.submitPin("0000")
            assertEquals(SessionState.PinRequired(server, "alice", wrongPin = true), mgr.state.value)

            sessions.outcomes += SessionOutcome.Opened(session("t1", 10_000))
            mgr.submitPin("2468")
            assertIs<SessionState.Authenticated>(mgr.state.value)
            // the PIN is remembered in memory for silent renewals
            sessions.outcomes += SessionOutcome.Opened(session("t2", 900_000))
            assertEquals("t2", mgr.accessToken())
            assertEquals("2468", sessions.calls.last().second)
        }

    @Test
    fun `pin locked, inactive account and pin edge cases`() =
        runTest {
            mgr.submitPin("1") // not in PinRequired: ignored
            assertEquals(SessionState.Loading, mgr.state.value)
            paired()
            sessions.outcomes += SessionOutcome.PinLocked
            mgr.restore()
            assertEquals(SessionState.PinRequired(server, "alice", locked = true), mgr.state.value)

            sessions.failure = ApiException.Network(IOException("x"))
            mgr.submitPin("1")
            assertIs<SessionState.Unavailable>(mgr.state.value)

            sessions.failure = null
            sessions.outcomes += SessionOutcome.AccountInactive("disabled")
            mgr.restore()
            assertEquals(SessionState.AccountInactive(server, "disabled"), mgr.state.value)
        }

    @Test
    fun `submit pin after the key vanished`() =
        runTest {
            paired()
            sessions.outcomes += SessionOutcome.PinRequired(wrongPin = false)
            mgr.restore()
            store.save(StoredCredentials(server.value))
            mgr.submitPin("1")
            assertEquals(SessionState.Unpaired(server), mgr.state.value)
        }

    @Test
    fun `use server, complete pairing, logout, forget`() =
        runTest {
            mgr.useServer(server, authEnabled = false)
            assertEquals(SessionState.Authenticated(server, null, open = true), mgr.state.value)
            mgr.useServer(server, authEnabled = true)
            assertEquals(SessionState.Unpaired(server), mgr.state.value)

            val dev = PairedDevice("jkd_new", 9, "tv", session("t1", 900_000))
            mgr.completePairing(server, dev)
            assertEquals(SessionState.Authenticated(server, ALICE, open = false), mgr.state.value)
            assertEquals(StoredCredentials(server.value, "jkd_new", 9, "alice", userId = 3), store.load())
            assertEquals("t1", mgr.accessToken())

            mgr.logout()
            assertEquals(SessionState.Unpaired(server), mgr.state.value)
            assertEquals(StoredCredentials(server.value), store.load())
            assertNull(mgr.mediaToken())

            mgr.forgetServer()
            assertEquals(SessionState.NoServer, mgr.state.value)
            assertNull(store.load())
            mgr.logout() // no server: stays NoServer
            assertEquals(SessionState.NoServer, mgr.state.value)
        }

    @Test
    fun `logout from every server-bearing state keeps the server`() =
        runTest {
            val states =
                listOf<suspend () -> Unit>(
                    { sessions.outcomes += SessionOutcome.PinLocked },
                    { sessions.outcomes += SessionOutcome.AccountInactive(null) },
                    { probe.failure = ApiException.Network(IOException("x")) },
                )
            for (setup in states) {
                probe.failure = null
                paired()
                setup()
                mgr.restore()
                mgr.logout()
                assertEquals(SessionState.Unpaired(server), mgr.state.value)
            }
        }

    @Test
    fun `pairing without user info`() =
        runTest {
            val dev = PairedDevice("jkd_new", 9, "tv", session("t1", 900_000).copy(user = null))
            mgr.completePairing(server, dev)
            assertEquals(StoredCredentials(server.value, "jkd_new", 9, null), store.load())
        }
}
