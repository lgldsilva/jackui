package io.github.lgldsilva.jackui.tv.core.session

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.DeviceProfile
import io.github.lgldsilva.jackui.tv.core.api.PairedDevice
import io.github.lgldsilva.jackui.tv.core.api.ProfilesOutcome
import io.github.lgldsilva.jackui.tv.core.api.SessionOutcome
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.async
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runTest
import java.io.IOException
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Multi-profile: listing (`/api/auth/device/profiles`), switching and adding profiles. */
class SessionProfilesTest {
    private val server = ServerUrl.parseOrNull("https://jackui.example.com")!!
    private val kv = FailingWritesKv()
    private val store = EncryptedCredentialStore(kv, FakeCipher())
    private val probe = FakeProbe()
    private val sessions = FakeSessions()
    private val profilesApi = FakeProfiles()
    private val mgr = SessionManager(probe, sessions, store, profilesApi) { 0L }
    private val bob = StoredProfile("jkd_bob", 9, 4, "bob")

    private suspend fun signedInAliceWithBob() {
        store.save(StoredCredentials(server.value, "jkd_alice", 7, "alice", 3, listOf(bob)))
        sessions.outcomes += SessionOutcome.Opened(session("ta", 600_000))
        mgr.restore()
        assertIs<SessionState.Authenticated>(mgr.state.value)
    }

    private val listed =
        ProfilesOutcome.Listed(
            "tv",
            listOf(DeviceProfile(7, 3, "alice", false), DeviceProfile(9, 4, "bob", true), DeviceProfile(12, 6, "eve", false)),
        )

    @Test
    fun `profiles are listed with the active key and merged`() =
        runTest {
            signedInAliceWithBob()
            profilesApi.outcomes += listed
            val dir = mgr.profiles()
            assertTrue(dir.listed)
            assertNull(dir.error)
            assertEquals(listOf("alice", "bob", "eve"), dir.choices.map { it.username })
            assertEquals(listOf(true, true, false), dir.choices.map { it.onThisTv })
            assertEquals(listOf("jkd_alice"), profilesApi.keys)
        }

    @Test
    fun `no stored key or no server lists nothing`() =
        runTest {
            assertEquals(ProfileDirectory(emptyList(), listed = false), mgr.profiles())
            store.save(StoredCredentials("ftp://bad", others = listOf(bob)))
            assertEquals(ProfileDirectory(emptyList(), listed = false), mgr.profiles())
            store.save(StoredCredentials(server.value))
            assertEquals(ProfileDirectory(emptyList(), listed = false), mgr.profiles())
            assertTrue(profilesApi.keys.isEmpty())
        }

    @Test
    fun `503 and network keep every key and fall back to the local list`() =
        runTest {
            signedInAliceWithBob()
            profilesApi.failure = ApiException.Http(503, "unavailable", "service_unavailable")
            val dir = mgr.profiles()
            assertFalse(dir.listed)
            assertIs<ApiException.Http>(dir.error)
            assertEquals(listOf("alice", "bob"), dir.choices.map { it.username })
            profilesApi.failure = ApiException.Network(IOException("down"))
            assertIs<ApiException.Network>(mgr.profiles().error)
            assertEquals("jkd_alice", store.load()!!.deviceKey)
            assertEquals(listOf(bob), store.load()!!.others)
            assertIs<SessionState.Authenticated>(mgr.state.value)
        }

    @Test
    fun `an ambiguous 401 keeps the key`() =
        runTest {
            signedInAliceWithBob()
            profilesApi.outcomes += ProfilesOutcome.KeyRejected
            assertIs<ApiException.Unauthorized>(mgr.profiles().error)
            assertEquals("jkd_alice", store.load()!!.deviceKey)
            assertIs<SessionState.Authenticated>(mgr.state.value)
        }

    @Test
    fun `invalid_device_key on the active key ends the session but keeps the others`() =
        runTest {
            signedInAliceWithBob()
            profilesApi.outcomes += ProfilesOutcome.KeyRevoked
            val dir = mgr.profiles()
            assertEquals(listOf("bob"), dir.choices.map { it.username })
            assertEquals(SessionState.Unpaired(server, canSwitch = true), mgr.state.value)
            assertNull(store.load()!!.deviceKey)
            assertEquals(listOf(bob), store.load()!!.others)
            assertNull(mgr.mediaToken())
        }

    @Test
    fun `a revoked key that cannot be forgotten is kept and offered again`() =
        runTest {
            signedInAliceWithBob()
            kv.failWrites = true
            profilesApi.outcomes += ProfilesOutcome.KeyRevoked
            assertEquals(listOf("alice", "bob"), mgr.profiles().choices.map { it.username })
            assertEquals(SessionState.Unpaired(server, keptKey = true, canSwitch = true), mgr.state.value)
        }

    @Test
    fun `with no active key another stored key asks, and is forgotten if revoked`() =
        runTest {
            store.save(StoredCredentials(server.value, others = listOf(bob, StoredProfile("jkd_c", 11, 5, "carol"))))
            mgr.restore()
            assertEquals(SessionState.Unpaired(server, canSwitch = true), mgr.state.value)
            profilesApi.outcomes += ProfilesOutcome.KeyRevoked
            assertEquals(listOf("carol"), mgr.profiles().choices.map { it.username })
            assertEquals(listOf("jkd_bob"), profilesApi.keys)
            assertEquals(listOf("carol"), store.load()!!.others.map { it.username })
            assertEquals(SessionState.Unpaired(server, canSwitch = true), mgr.state.value) // unchanged
        }

    @Test
    fun `switching opens the other profile and keeps the previous one`() =
        runTest {
            signedInAliceWithBob()
            sessions.outcomes += SessionOutcome.Opened(session("tb", 600_000).copy(user = BOB))
            mgr.switchProfile(9)
            assertEquals(SessionState.Authenticated(server, BOB, open = false), mgr.state.value)
            assertEquals("jkd_bob", sessions.calls.last().first)
            val saved = store.load()!!
            assertEquals("jkd_bob", saved.deviceKey)
            assertEquals(listOf("alice"), saved.others.map { it.username })
            assertEquals("tb", mgr.accessToken())
        }

    @Test
    fun `switching to a profile with a PIN asks for it and can switch back`() =
        runTest {
            signedInAliceWithBob()
            sessions.outcomes += SessionOutcome.PinRequired(wrongPin = false)
            mgr.switchProfile(9)
            assertEquals(SessionState.PinRequired(server, "bob", canSwitch = true), mgr.state.value)
            sessions.outcomes += SessionOutcome.PinLocked
            mgr.submitPin("0000")
            assertEquals(SessionState.PinRequired(server, "bob", locked = true, canSwitch = true), mgr.state.value)
            sessions.outcomes += SessionOutcome.Opened(session("ta2", 600_000))
            mgr.switchProfile(7)
            assertEquals(SessionState.Authenticated(server, ALICE, open = false), mgr.state.value)
            assertEquals("jkd_alice" to null, sessions.calls.last()) // the PIN entered for bob is not reused
        }

    @Test
    fun `switching to the active profile is a no-op when signed in, a renewal otherwise`() =
        runTest {
            signedInAliceWithBob()
            val calls = sessions.calls.size
            mgr.switchProfile(7)
            assertEquals(calls, sessions.calls.size)
            sessions.outcomes += SessionOutcome.PinRequired(wrongPin = false)
            mgr.switchProfile(9)
            sessions.outcomes += SessionOutcome.Opened(session("tb", 600_000).copy(user = BOB))
            mgr.switchProfile(9) // active but waiting for the PIN: renews
            assertEquals(SessionState.Authenticated(server, BOB, open = false), mgr.state.value)
        }

    @Test
    fun `unknown profiles and missing credentials are ignored`() =
        runTest {
            mgr.switchProfile(9)
            assertEquals(SessionState.Loading, mgr.state.value)
            store.save(StoredCredentials("ftp://bad", others = listOf(bob)))
            mgr.switchProfile(9)
            assertEquals(SessionState.Loading, mgr.state.value)
            signedInAliceWithBob()
            mgr.switchProfile(99)
            assertEquals("jkd_alice", store.load()!!.deviceKey)
        }

    @Test
    fun `switch failures keep the keys`() =
        runTest {
            signedInAliceWithBob()
            sessions.failure = ApiException.Network(IOException("down"))
            mgr.switchProfile(9)
            assertIs<SessionState.Unavailable>(mgr.state.value)
            assertEquals("jkd_bob", store.load()!!.deviceKey)
            sessions.failure = null
            kv.failWrites = true
            mgr.switchProfile(7)
            assertIs<SessionState.StorageUnavailable>(mgr.state.value)
        }

    @Test
    fun `a revoked profile is forgotten on switch, the rest stays`() =
        runTest {
            signedInAliceWithBob()
            sessions.outcomes += SessionOutcome.KeyRevoked
            mgr.switchProfile(9)
            assertEquals(SessionState.Unpaired(server, canSwitch = true), mgr.state.value)
            assertNull(store.load()!!.deviceKey)
            assertEquals(listOf("alice"), store.load()!!.others.map { it.username })
        }

    @Test
    fun `a storage failure while switching is reported`() =
        runTest {
            val broken =
                object : CredentialStore by store {
                    override suspend fun load(): StoredCredentials? = throw TransientStorageException(IOException("busy"))
                }
            val m = SessionManager(probe, sessions, broken, profilesApi) { 0L }
            m.switchProfile(9)
            assertIs<SessionState.StorageUnavailable>(m.state.value)
        }

    @Test
    fun `adding a profile pairs another user and keeps the current one`() =
        runTest {
            signedInAliceWithBob()
            mgr.addProfile()
            assertEquals(SessionState.Unpaired(server, adding = true), mgr.state.value)
            assertNull(mgr.mediaToken())
            val carolUser =
                io.github.lgldsilva.jackui.tv.core.api
                    .UserInfo(5, "carol", "user")
            mgr.completePairing(server, PairedDevice("jkd_carol", 11, "tv", session("tc", 600_000).copy(user = carolUser)))
            assertEquals(SessionState.Authenticated(server, carolUser, open = false), mgr.state.value)
            val saved = store.load()!!
            assertEquals("jkd_carol", saved.deviceKey)
            assertEquals(listOf("alice", "bob"), saved.others.map { it.username })
        }

    @Test
    fun `cancelling an added profile reopens the active one`() =
        runTest {
            signedInAliceWithBob()
            mgr.addProfile()
            sessions.outcomes += SessionOutcome.Opened(session("ta2", 600_000))
            mgr.restore()
            assertEquals(SessionState.Authenticated(server, ALICE, open = false), mgr.state.value)
        }

    @Test
    fun `adding without a server does nothing, re-pairing a user replaces its key`() =
        runTest {
            mgr.addProfile()
            assertEquals(SessionState.Loading, mgr.state.value)
            signedInAliceWithBob()
            mgr.completePairing(server, PairedDevice("jkd_bob2", 20, "tv", session("tb", 600_000).copy(user = BOB)))
            val saved = store.load()!!
            assertEquals("jkd_bob2", saved.deviceKey)
            assertEquals(listOf("alice"), saved.others.map { it.username })
        }

    @Test
    fun `pairing on another server starts a fresh keyring`() =
        runTest {
            signedInAliceWithBob()
            val other = ServerUrl.parseOrNull("https://other.example.com")!!
            mgr.completePairing(other, PairedDevice("jkd_x", 1, "tv", session("tx", 600_000)))
            assertEquals(StoredCredentials(other.value, "jkd_x", 1, "alice", 3), store.load())
        }

    @Test
    fun `logout forgets every profile`() =
        runTest {
            signedInAliceWithBob()
            mgr.logout()
            assertEquals(StoredCredentials(server.value), store.load())
            assertEquals(SessionState.Unpaired(server), mgr.state.value)
        }

    @Test
    fun `an expired access token with only other keys left goes back to pairing with the picker`() =
        runTest {
            signedInAliceWithBob()
            store.save(StoredCredentials(server.value, others = listOf(bob)))
            mgr.invalidate("ta")
            assertNull(mgr.accessToken())
            assertEquals(SessionState.Unpaired(server, canSwitch = true), mgr.state.value)
            sessions.outcomes += SessionOutcome.Opened(session("x", 600_000))
            mgr.submitPin("1") // not in PinRequired: ignored
            assertEquals(SessionState.Unpaired(server, canSwitch = true), mgr.state.value)
        }

    @Test
    fun `the picker is offered only where it can help`() {
        assertTrue(SessionState.Authenticated(server, ALICE, open = false).offersProfiles)
        assertFalse(SessionState.Authenticated(server, null, open = true).offersProfiles)
        assertTrue(SessionState.PinRequired(server, "a", canSwitch = true).offersProfiles)
        assertFalse(SessionState.PinRequired(server, "a").offersProfiles)
        assertTrue(SessionState.Unpaired(server, canSwitch = true).offersProfiles)
        assertFalse(SessionState.Unpaired(server, adding = true).offersProfiles)
        assertFalse(SessionState.NoServer.offersProfiles)
        assertFalse(SessionState.Loading.offersProfiles)
    }

    @Test
    fun `the previous profile's screens are gone while the new key renews`() =
        runTest {
            signedInAliceWithBob()
            val seen = mutableListOf<SessionState>()
            sessions.onCall = { seen += mgr.state.value }
            sessions.outcomes += SessionOutcome.Opened(session("tb", 600_000).copy(user = BOB))
            mgr.switchProfile(9)
            assertEquals(listOf<SessionState>(SessionState.Loading), seen)
        }

    @Test
    fun `an inactive account still offers the other stored profiles`() =
        runTest {
            store.save(StoredCredentials(server.value, "jkd_alice", 7, "alice", 3, listOf(bob)))
            sessions.outcomes += SessionOutcome.AccountInactive("disabled")
            mgr.restore()
            assertEquals(SessionState.AccountInactive(server, "disabled", canSwitch = true), mgr.state.value)
            assertTrue(mgr.state.value.offersProfiles)
            assertFalse(SessionState.AccountInactive(server, null).offersProfiles)
        }

    @Test
    fun `a slow profile list does not hold the session lock`() =
        runTest {
            signedInAliceWithBob()
            mgr.invalidate("ta") // the next API call needs a renewal (it takes the lock)
            sessions.outcomes += SessionOutcome.Opened(session("ta2", 600_000))
            val slow = kotlinx.coroutines.CompletableDeferred<Unit>()
            profilesApi.gate = slow
            profilesApi.outcomes += listed
            val list = async { mgr.profiles() }
            testScheduler.runCurrent()
            val call = async { mgr.apiAuth() }
            // Real-time bound (the store encrypts on Dispatchers.IO): with the lock held this would never finish.
            val auth =
                kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.Default) {
                    kotlinx.coroutines.withTimeout(10_000) { call.await() }
                }
            assertEquals("ta2", auth?.bearer, "the renewal ran while the list was in flight")
            assertTrue(list.isActive)
            slow.complete(Unit)
            assertTrue(list.await().listed)
        }

    @Test
    fun `a key revoked while the viewer switched away is forgotten without ending the new session`() =
        runTest {
            signedInAliceWithBob()
            val slow = kotlinx.coroutines.CompletableDeferred<Unit>()
            profilesApi.gate = slow
            profilesApi.outcomes += ProfilesOutcome.KeyRevoked // alice's key, asked before the switch
            val list = async { mgr.profiles() }
            testScheduler.runCurrent()
            sessions.outcomes += SessionOutcome.Opened(session("tb", 600_000).copy(user = BOB))
            mgr.switchProfile(9)
            assertEquals(BOB, (mgr.state.value as SessionState.Authenticated).user)
            slow.complete(Unit)
            assertEquals(listOf("bob"), list.await().choices.map { it.username })
            assertEquals("jkd_bob", store.load()!!.deviceKey)
            assertTrue(store.load()!!.others.isEmpty(), "alice's revoked key is gone from the others")
            assertEquals(BOB, (mgr.state.value as SessionState.Authenticated).user, "bob stays signed in")
        }

    @Test
    fun `a list that comes back after a logout or a server change is dropped`() =
        runTest {
            signedInAliceWithBob()
            val slow = kotlinx.coroutines.CompletableDeferred<Unit>()
            profilesApi.gate = slow
            profilesApi.outcomes += ProfilesOutcome.KeyRevoked
            val list = async { mgr.profiles() }
            testScheduler.runCurrent()
            mgr.logout()
            slow.complete(Unit)
            assertEquals(ProfileDirectory(emptyList(), listed = false), list.await())
            assertEquals(SessionState.Unpaired(server), mgr.state.value, "a late revocation republishes nothing")

            signedInAliceWithBob()
            val again = kotlinx.coroutines.CompletableDeferred<Unit>()
            profilesApi.gate = again
            profilesApi.outcomes += listed
            val other = async { mgr.profiles() }
            testScheduler.runCurrent()
            store.save(StoredCredentials("https://other.example.com", "jkd_x", 1, "x", 1))
            again.complete(Unit)
            assertEquals(ProfileDirectory(emptyList(), listed = false), other.await())
        }

    @Test
    fun `a call that waited through a switch gets no token for the new profile`() =
        runTest {
            signedInAliceWithBob()
            mgr.invalidate("ta") // alice's next token needs a renewal
            val slow = kotlinx.coroutines.CompletableDeferred<Unit>()
            sessions.gate = slow
            sessions.outcomes += SessionOutcome.Opened(session("ta2", 600_000))
            sessions.outcomes += SessionOutcome.Opened(session("tb", 600_000).copy(user = BOB))
            val first = async { mgr.apiAuth() } // holds the lock in alice's slow renewal
            testScheduler.runCurrent()
            val switch = launch { mgr.switchProfile(9) } // queued behind it
            val late = async { mgr.apiAuth() } // read alice's state, now waits for the lock
            testScheduler.runCurrent()
            slow.complete(Unit)
            switch.join()
            assertEquals("ta2", first.await()?.bearer)
            assertNull(late.await()) // never bob's token on alice's behalf
            assertEquals("tb", mgr.apiAuth()?.bearer)
        }
}
