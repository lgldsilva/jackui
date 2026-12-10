package io.github.lgldsilva.jackui.tv.core.session

import java.util.Base64
import java.util.UUID

/** Minimal async key/value persistence (DataStore on Android, a map in tests). */
interface KeyValueStore {
    suspend fun get(key: String): String?

    /** Writes every entry atomically; a null value removes the key. */
    suspend fun putAll(entries: Map<String, String?>)
}

/** Symmetric encryption for at-rest secrets (Android Keystore AES-GCM on device). */
interface SecretCipher {
    fun encrypt(plain: ByteArray): ByteArray

    /** Throws when the ciphertext is corrupt or the key is gone (restored backup, wiped keystore). */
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
) : CredentialStore {
    override suspend fun load(): StoredCredentials? {
        val server = kv.get(K_SERVER) ?: return null
        val key = kv.get(K_KEY)?.let(::unseal)
        if (key == null && kv.get(K_KEY) != null) kv.putAll(mapOf(K_KEY to null, K_KEY_ID to null, K_USER to null))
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
                K_KEY to credentials.deviceKey?.let(::seal),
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

    private fun seal(plain: String): String = Base64.getEncoder().encodeToString(cipher.encrypt(plain.toByteArray(Charsets.UTF_8)))

    @Suppress("TooGenericExceptionCaught") // keystore/cipher failures come as many unrelated types
    private fun unseal(stored: String): String? =
        try {
            String(cipher.decrypt(Base64.getDecoder().decode(stored)), Charsets.UTF_8)
        } catch (e: Exception) {
            null
        }

    companion object {
        const val K_SERVER = "server_url"
        const val K_KEY = "device_key_sealed"
        const val K_KEY_ID = "device_key_id"
        const val K_USER = "username"
        const val K_DEVICE_ID = "device_id"
    }
}
