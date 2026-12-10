package io.github.lgldsilva.jackui.tv.core.session

import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.security.GeneralSecurityException
import java.security.KeyStoreException
import java.util.Base64
import java.util.UUID

/** Minimal async key/value persistence (DataStore on Android, a map in tests). */
interface KeyValueStore {
    suspend fun get(key: String): String?

    /** Writes every entry atomically; a null value removes the key. */
    suspend fun putAll(entries: Map<String, String?>)
}

/** A storage/keystore failure that may succeed later: the sealed secret must be kept. */
class TransientStorageException(
    cause: Throwable,
) : Exception("transient storage failure: ${cause.javaClass.simpleName}", cause)

/** Symmetric encryption for at-rest secrets (Android Keystore AES-GCM on device). */
interface SecretCipher {
    fun encrypt(plain: ByteArray): ByteArray

    /**
     * Throws a [java.security.GeneralSecurityException] (e.g. `AEADBadTagException`,
     * `InvalidKeyException`) or [IllegalArgumentException] when the ciphertext is
     * corrupt or the key is gone for good (restored backup, wiped keystore).
     * Throw [TransientStorageException] (or anything that is not one of the
     * above) for failures that may go away, e.g. keystore not ready after boot.
     */
    fun decrypt(sealed: ByteArray): ByteArray
}

/** What survives a restart. Only [deviceKey] is secret (encrypted at rest). */
data class StoredCredentials(
    val server: String,
    val deviceKey: String? = null,
    val deviceKeyId: Long? = null,
    val username: String? = null,
) {
    override fun toString(): String =
        "StoredCredentials(server=$server, deviceKey=${if (deviceKey == null) "null" else "***"}, " +
            "deviceKeyId=$deviceKeyId, username=$username)"
}

/** Persists the chosen server and the device key. */
interface CredentialStore {
    suspend fun load(): StoredCredentials?

    suspend fun save(credentials: StoredCredentials)

    suspend fun clear()

    /** Stable per-install id sent as `deviceId` (random UUID, not ANDROID_ID). */
    suspend fun deviceId(): String
}

/**
 * [CredentialStore] over a [KeyValueStore], sealing the device key with a
 * [SecretCipher]. A key that no longer decrypts (keystore wiped, data restored
 * onto another device) is dropped, so the TV simply pairs again.
 */
class EncryptedCredentialStore(
    private val kv: KeyValueStore,
    private val cipher: SecretCipher,
    private val newId: () -> String = { UUID.randomUUID().toString() },
    private val cryptoDispatcher: CoroutineDispatcher = Dispatchers.IO,
) : CredentialStore {
    override suspend fun load(): StoredCredentials? {
        val server = kv.get(K_SERVER) ?: return null
        val sealed = kv.get(K_KEY)
        val key = sealed?.let { unseal(it) }
        if (key == null && sealed != null) kv.putAll(mapOf(K_KEY to null, K_KEY_ID to null, K_USER to null))
        return StoredCredentials(
            server = server,
            deviceKey = key,
            deviceKeyId = key?.let { kv.get(K_KEY_ID)?.toLongOrNull() },
            username = key?.let { kv.get(K_USER) },
        )
    }

    override suspend fun save(credentials: StoredCredentials) {
        kv.putAll(
            mapOf(
                K_SERVER to credentials.server,
                K_KEY to credentials.deviceKey?.let { seal(it) },
                K_KEY_ID to credentials.deviceKeyId?.toString(),
                K_USER to credentials.username,
            ),
        )
    }

    override suspend fun clear() {
        kv.putAll(mapOf(K_SERVER to null, K_KEY to null, K_KEY_ID to null, K_USER to null))
    }

    override suspend fun deviceId(): String {
        kv.get(K_DEVICE_ID)?.let { return it }
        val id = newId()
        kv.putAll(mapOf(K_DEVICE_ID to id))
        return id
    }

    private suspend fun seal(plain: String): String =
        withContext(cryptoDispatcher) {
            Base64.getEncoder().encodeToString(cipher.encrypt(plain.toByteArray(Charsets.UTF_8)))
        }

    /** null = the key is gone for good (drop it, pair again); transient keystore failures propagate. */
    private suspend fun unseal(stored: String): String? =
        withContext(cryptoDispatcher) {
            try {
                String(cipher.decrypt(Base64.getDecoder().decode(stored)), Charsets.UTF_8)
            } catch (e: KeyStoreException) {
                throw TransientStorageException(e) // keystore unavailable right now: keep the key
            } catch (e: GeneralSecurityException) {
                null
            } catch (e: IllegalArgumentException) {
                null
            }
        }

    companion object {
        const val K_SERVER = "server_url"
        const val K_KEY = "device_key_sealed"
        const val K_KEY_ID = "device_key_id"
        const val K_USER = "username"
        const val K_DEVICE_ID = "device_id"
    }
}
