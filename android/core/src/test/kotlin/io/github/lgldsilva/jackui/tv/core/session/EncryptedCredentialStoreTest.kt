package io.github.lgldsilva.jackui.tv.core.session

import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class EncryptedCredentialStoreTest {
    private val kv = MemoryKv()
    private val cipher = FakeCipher()
    private var ids = 0
    private val store = EncryptedCredentialStore(kv, cipher, newId = { "id-${++ids}" })

    @Test
    fun `round trip seals the device key`() =
        runTest {
            assertNull(store.load())
            val creds = StoredCredentials("https://a.com", "jkd_secret", 7, "alice")
            store.save(creds)
            assertEquals(creds, store.load())
            assertFalse(kv.map.values.any { it.contains("jkd_secret") }, "device key must not be stored in clear")
            assertFalse(creds.toString().contains("jkd_secret"))
            assertTrue(StoredCredentials("s").toString().contains("deviceKey=null"))
        }

    @Test
    fun `server only`() =
        runTest {
            store.save(StoredCredentials("https://a.com"))
            assertEquals(StoredCredentials("https://a.com"), store.load())
        }

    @Test
    fun `an undecryptable key is dropped so the TV pairs again`() =
        runTest {
            store.save(StoredCredentials("https://a.com", "jkd_secret", 7, "alice"))
            cipher.failure = javax.crypto.AEADBadTagException("tag mismatch")
            assertEquals(StoredCredentials("https://a.com"), store.load())
            assertNull(kv.map[EncryptedCredentialStore.K_KEY])
            kv.map[EncryptedCredentialStore.K_KEY] = "%%%not-base64"
            cipher.failure = null
            assertEquals(StoredCredentials("https://a.com"), store.load())
        }

    @Test
    fun `a transient keystore failure keeps the key and propagates`() =
        runTest {
            store.save(StoredCredentials("https://a.com", "jkd_secret", 7, "alice"))
            cipher.failure = java.security.KeyStoreException("busy")
            kotlin.test.assertFailsWith<TransientStorageException> { store.load() }
            cipher.failure = java.security.ProviderException("hal")
            kotlin.test.assertFailsWith<java.security.ProviderException> { store.load() }
            cipher.failure = TransientStorageException(java.security.InvalidKeyException("keystore2 not ready"))
            kotlin.test.assertFailsWith<TransientStorageException> { store.load() }
            cipher.failure = null
            assertEquals("jkd_secret", store.load()?.deviceKey)
        }

    @Test
    fun `clear keeps the device id, which is generated once`() =
        runTest {
            val id = store.deviceId()
            assertEquals(id, store.deviceId())
            store.save(StoredCredentials("https://a.com", "k", 1, "u"))
            store.clear()
            assertNull(store.load())
            assertEquals(id, store.deviceId())
            assertEquals(1, ids)
        }
}
