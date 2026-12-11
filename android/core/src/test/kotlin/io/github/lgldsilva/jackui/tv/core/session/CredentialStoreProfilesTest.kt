package io.github.lgldsilva.jackui.tv.core.session

import kotlinx.coroutines.test.runTest
import java.security.KeyStoreException
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The other profiles' keys (multi-profile) in [EncryptedCredentialStore]. */
class CredentialStoreProfilesTest {
    private val kv = MemoryKv()
    private val cipher = FakeCipher()
    private val store = EncryptedCredentialStore(kv, cipher)
    private val bob = StoredProfile("jkd_bob", 9, 4, "bob")
    private val carol = StoredProfile("jkd_carol", 11, null, null)

    @Test
    fun `other profiles round trip sealed`() =
        runTest {
            val creds = StoredCredentials("https://a.com", "jkd_alice", 7, "alice", 3, listOf(bob, carol))
            store.save(creds)
            assertEquals(creds, store.load())
            assertFalse(kv.map.values.any { it.contains("jkd_bob") || it.contains("jkd_carol") })
            assertFalse(creds.toString().contains("jkd_"))
            assertTrue(bob.toString().contains("deviceKey=***"))
            store.save(creds.copy(others = emptyList()))
            assertNull(kv.map[EncryptedCredentialStore.K_OTHERS])
        }

    @Test
    fun `clear forgets every profile but not the device id`() =
        runTest {
            val id = store.deviceId()
            store.save(StoredCredentials("https://a.com", "jkd_alice", 7, "alice", 3, listOf(bob)))
            store.clear()
            assertNull(store.load())
            assertEquals(setOf(EncryptedCredentialStore.K_DEVICE_ID), kv.map.keys)
            assertEquals(id, store.deviceId())
        }

    @Test
    fun `a corrupt record list is dropped`() =
        runTest {
            store.save(StoredCredentials("https://a.com", "jkd_alice", 7, "alice"))
            kv.map[EncryptedCredentialStore.K_OTHERS] = "{not json"
            assertEquals(emptyList(), store.load()!!.others)
            assertNull(kv.map[EncryptedCredentialStore.K_OTHERS])
            assertEquals("jkd_alice", store.load()!!.deviceKey)
        }

    @Test
    fun `an undecryptable other key is dropped, the readable ones stay`() =
        runTest {
            store.save(StoredCredentials("https://a.com", others = listOf(bob, carol)))
            val raw = kv.map.getValue(EncryptedCredentialStore.K_OTHERS)
            kv.map[EncryptedCredentialStore.K_OTHERS] = raw.replaceFirst(Regex("\"sealedKey\":\"[^\"]+\""), "\"sealedKey\":\"%%%\"")
            assertEquals(listOf(carol), store.load()!!.others)
            assertEquals(listOf(carol), store.load()!!.others) // persisted
            cipher.failure = javax.crypto.AEADBadTagException("gone")
            assertEquals(emptyList(), store.load()!!.others)
            assertNull(kv.map[EncryptedCredentialStore.K_OTHERS])
        }

    @Test
    fun `a busy keystore keeps every key`() =
        runTest {
            store.save(StoredCredentials("https://a.com", others = listOf(bob)))
            cipher.failure = KeyStoreException("busy")
            assertFailsWith<TransientStorageException> { store.load() }
            cipher.failure = null
            assertEquals(listOf(bob), store.load()!!.others)
        }

    @Test
    fun `legacy single-key data still loads`() =
        runTest {
            store.save(StoredCredentials("https://a.com", "jkd_alice", 7, "alice"))
            kv.map.remove(EncryptedCredentialStore.K_USER_ID)
            val loaded = store.load()!!
            assertNull(loaded.userId)
            assertEquals(emptyList(), loaded.others)
            assertEquals(StoredProfile("jkd_alice", 7, null, "alice"), loaded.active)
            assertEquals(StoredCredentials.NO_ID, StoredCredentials("s", "k").active!!.deviceKeyId)
        }
}
