package io.github.lgldsilva.jackui.tv.core.session

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.DeviceSession
import io.github.lgldsilva.jackui.tv.core.api.DeviceSessionApi
import io.github.lgldsilva.jackui.tv.core.api.ServerProbeApi
import io.github.lgldsilva.jackui.tv.core.api.ServerStatus
import io.github.lgldsilva.jackui.tv.core.api.SessionOutcome
import io.github.lgldsilva.jackui.tv.core.api.UserInfo
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl

class MemoryKv : KeyValueStore {
    val map = mutableMapOf<String, String>()

    override suspend fun get(key: String): String? = map[key]

    override suspend fun putAll(entries: Map<String, String?>) {
        entries.forEach { (k, v) -> if (v == null) map.remove(k) else map[k] = v }
    }
}

/** [MemoryKv] whose writes fail while [failWrites] (DataStore I/O error). */
class FailingWritesKv : KeyValueStore {
    private val inner = MemoryKv()
    var failWrites = false

    override suspend fun get(key: String): String? = inner.get(key)

    override suspend fun putAll(entries: Map<String, String?>) {
        if (failWrites) throw java.io.IOException("disk full")
        inner.putAll(entries)
    }
}

/** XOR "cipher"; [failure] simulates a wiped (permanent) or busy (transient) keystore. */
class FakeCipher : SecretCipher {
    var failure: Exception? = null

    override fun encrypt(plain: ByteArray): ByteArray = plain.map { (it.toInt() xor 0x5A).toByte() }.toByteArray()

    override fun decrypt(sealed: ByteArray): ByteArray {
        failure?.let { throw it }
        return encrypt(sealed)
    }
}

class FakeProbe(
    var authEnabled: Boolean = true,
    var failure: ApiException? = null,
) : ServerProbeApi {
    override suspend fun status(server: ServerUrl): ServerStatus {
        failure?.let { throw it }
        return ServerStatus("v1", null, "primary", false)
    }

    override suspend fun authEnabled(server: ServerUrl): Boolean {
        failure?.let { throw it }
        return authEnabled
    }
}

class FakeSessions : DeviceSessionApi {
    val outcomes = ArrayDeque<SessionOutcome>()
    val calls = mutableListOf<Pair<String, String?>>()
    var failure: ApiException? = null

    /** Runs on every call, before the answer (e.g. to look at the session state mid-renewal). */
    var onCall: () -> Unit = {}

    /** When set, the next call waits for it (holding the session lock, like a slow network). */
    var gate: kotlinx.coroutines.CompletableDeferred<Unit>? = null

    override suspend fun openSession(
        server: ServerUrl,
        deviceKey: String,
        pin: String?,
    ): SessionOutcome {
        calls += deviceKey to pin
        onCall()
        gate?.let {
            gate = null
            it.await()
        }
        failure?.let { throw it }
        return outcomes.removeFirst()
    }
}

val ALICE = UserInfo(3, "alice", "user")

/** A session whose access token lives [ttlMs] (media token 1 s longer) from receipt. */
fun session(
    token: String,
    ttlMs: Long,
) = DeviceSession(token, 0, "m-$token", 0, ALICE, accessTtlMs = ttlMs, mediaTtlMs = ttlMs + 1000)

class FakeProfiles : io.github.lgldsilva.jackui.tv.core.api.DeviceProfilesApi {
    val outcomes = ArrayDeque<io.github.lgldsilva.jackui.tv.core.api.ProfilesOutcome>()
    val keys = mutableListOf<String>()
    var failure: ApiException? = null

    /** When set, the next call waits for it (a slow server). */
    var gate: kotlinx.coroutines.CompletableDeferred<Unit>? = null

    override suspend fun listProfiles(
        server: ServerUrl,
        deviceKey: String,
    ): io.github.lgldsilva.jackui.tv.core.api.ProfilesOutcome {
        keys += deviceKey
        gate?.let {
            gate = null
            it.await()
        }
        failure?.let { throw it }
        return outcomes.removeFirst()
    }
}

val BOB = UserInfo(4, "bob", "user")
