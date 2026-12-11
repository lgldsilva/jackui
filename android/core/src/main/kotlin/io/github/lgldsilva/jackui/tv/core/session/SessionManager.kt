package io.github.lgldsilva.jackui.tv.core.session

import io.github.lgldsilva.jackui.tv.core.api.ApiAuth
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.AuthProvider
import io.github.lgldsilva.jackui.tv.core.api.DeviceSession
import io.github.lgldsilva.jackui.tv.core.api.DeviceSessionApi
import io.github.lgldsilva.jackui.tv.core.api.PairedDevice
import io.github.lgldsilva.jackui.tv.core.api.ServerProbeApi
import io.github.lgldsilva.jackui.tv.core.api.SessionOutcome
import io.github.lgldsilva.jackui.tv.core.api.UserInfo
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

/** Where the app is in the setup → pairing → signed-in lifecycle. */
sealed interface SessionState {
    data object Loading : SessionState

    /** No server chosen yet → Server Setup. */
    data object NoServer : SessionState

    /**
     * Server chosen, auth on, no usable device key → Pairing. [keptKey]: a
     * key is still stored but the server refused it ambiguously (a bare 401
     * from a server before #379, or the key could not be forgotten locally);
     * the UI offers to try it again.
     */
    data class Unpaired(
        val server: ServerUrl,
        val keptKey: Boolean = false,
    ) : SessionState

    /** The paired profile has a PIN. */
    data class PinRequired(
        val server: ServerUrl,
        val username: String?,
        val wrongPin: Boolean = false,
        val locked: Boolean = false,
    ) : SessionState

    /** Ready: [user] is null when the server runs without auth ([open]). */
    data class Authenticated(
        val server: ServerUrl,
        val user: UserInfo?,
        val open: Boolean,
    ) : SessionState

    /** Saved server unreachable at start-up; credentials are kept for a retry. */
    data class Unavailable(
        val server: ServerUrl,
        val error: ApiException,
    ) : SessionState

    /** The local credential store failed transiently (e.g. keystore busy); retry or start over. */
    data class StorageUnavailable(
        val error: Exception,
    ) : SessionState

    /** The account behind the device key is pending/disabled. */
    data class AccountInactive(
        val server: ServerUrl,
        val status: String?,
    ) : SessionState
}

/**
 * Owns the session: restores it at start-up, persists a fresh pairing, keeps a
 * valid access token (renewing it from the device key shortly before expiry)
 * and forgets credentials on logout or server change.
 *
 * The access/media JWTs and an entered PIN live only in memory; only the
 * device key is persisted (encrypted, see [EncryptedCredentialStore]).
 */
class SessionManager(
    private val probe: ServerProbeApi,
    private val sessions: DeviceSessionApi,
    private val store: CredentialStore,
    /** Monotonic clock (ms): token lifetimes are anchored to it, never to the wall clock. */
    private val nowMs: () -> Long = { System.nanoTime() / NANOS_PER_MS },
) : AuthProvider {
    private val mutex = Mutex()
    private val _state = MutableStateFlow<SessionState>(SessionState.Loading)
    val state: StateFlow<SessionState> = _state.asStateFlow()

    private var current: DeviceSession? = null
    private var receivedAt = 0L
    private var pin: String? = null

    /** Called once at start-up (and on "retry" from [SessionState.Unavailable]). */
    @Suppress("TooGenericExceptionCaught") // DataStore/keystore failures come as many unrelated types
    suspend fun restore() =
        mutex.withLock {
            val saved =
                try {
                    store.load()
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    return@withLock publish(SessionState.StorageUnavailable(e))
                }
            val server = saved?.server?.let(ServerUrl::parseOrNull)
            if (saved == null || server == null) {
                store.clear()
                return@withLock publish(SessionState.NoServer)
            }
            try {
                if (!probe.authEnabled(server)) return@withLock publish(SessionState.Authenticated(server, null, open = true))
                val key = saved.deviceKey ?: return@withLock publish(SessionState.Unpaired(server))
                renewLocked(server, key, saved.username)
            } catch (e: ApiException) {
                publish(SessionState.Unavailable(server, e))
            }
        }

    /** Setup finished: remember [server]; open servers go straight to Authenticated. */
    suspend fun useServer(
        server: ServerUrl,
        authEnabled: Boolean,
    ) = mutex.withLock {
        resetMemory()
        store.save(StoredCredentials(server.value))
        publish(if (authEnabled) SessionState.Unpaired(server) else SessionState.Authenticated(server, null, open = true))
    }

    /** Pairing approved: persist the key first, then expose the session. */
    suspend fun completePairing(
        server: ServerUrl,
        paired: PairedDevice,
    ) = mutex.withLock {
        val user = paired.session.user
        store.save(StoredCredentials(server.value, paired.deviceKey, paired.deviceKeyId, user?.username))
        setCurrent(paired.session)
        publish(SessionState.Authenticated(server, user, open = false))
    }

    /** Retries the session with a profile PIN. */
    suspend fun submitPin(entered: String) =
        mutex.withLock {
            val st = _state.value as? SessionState.PinRequired ?: return@withLock
            val saved =
                try {
                    store.load()
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    return@withLock publish(SessionState.StorageUnavailable(e))
                }
            val key = saved?.deviceKey ?: return@withLock publish(SessionState.Unpaired(st.server))
            pin = entered
            try {
                renewLocked(st.server, key, saved.username)
            } catch (e: ApiException) {
                publish(SessionState.Unavailable(st.server, e))
            }
        }

    /**
     * A valid access token for `Authorization: Bearer`, renewed when it is
     * within [REFRESH_MARGIN_MS] of expiry; null for open servers or when the
     * session is gone (the state then says why). Throws [ApiException] when
     * the renewal itself fails (network): the session is kept for a retry.
     */
    suspend fun accessToken(): String? =
        mutex.withLock {
            val st = _state.value as? SessionState.Authenticated ?: return@withLock null
            if (st.open) return@withLock null
            current?.takeIf { remaining(it.accessTtlMs) > REFRESH_MARGIN_MS }?.let { return@withLock it.accessToken }
            val saved = store.load()
            val key = saved?.deviceKey
            if (key == null) {
                publish(SessionState.Unpaired(st.server))
                return@withLock null
            }
            renewLocked(st.server, key, saved.username)
            current?.accessToken
        }

    /**
     * [AuthProvider] view: the server + bearer for API calls while
     * [SessionState.Authenticated] (bearer null on open servers); null otherwise.
     */
    override suspend fun apiAuth(): ApiAuth? {
        val st = _state.value as? SessionState.Authenticated ?: return null
        if (st.open) return ApiAuth(st.server, null)
        val token = accessToken() ?: return null
        return ApiAuth(st.server, token)
    }

    /** The server refused our access token: drop it so the next [accessToken] renews from the device key. */
    override suspend fun invalidate(rejectedBearer: String) =
        mutex.withLock {
            if (current?.accessToken == rejectedBearer) current = null
        }

    /** Media token for `?token=` URLs (players) while still valid; null otherwise. */
    suspend fun mediaToken(): String? =
        mutex.withLock { current?.takeIf { remaining(it.mediaTtlMs) > 0 }?.mediaToken }

    /**
     * Logout: forget the device key on this TV but keep the server. The key
     * stays valid server-side until revoked from the web UI (device tokens may
     * not manage devices).
     */
    suspend fun logout() =
        mutex.withLock {
            val server = serverOf(_state.value)
            resetMemory()
            if (server == null) {
                store.clear()
                return@withLock publish(SessionState.NoServer)
            }
            store.save(StoredCredentials(server.value))
            publish(SessionState.Unpaired(server))
        }

    /** Change server: forget everything (the device id is kept). */
    suspend fun forgetServer() =
        mutex.withLock {
            resetMemory()
            store.clear()
            publish(SessionState.NoServer)
        }

    private suspend fun renewLocked(
        server: ServerUrl,
        key: String,
        username: String?,
    ) {
        when (val outcome = sessions.openSession(server, key, pin)) {
            is SessionOutcome.Opened -> {
                setCurrent(outcome.session)
                publish(SessionState.Authenticated(server, outcome.session.user, open = false))
            }

            is SessionOutcome.PinRequired -> {
                current = null
                pin = null
                publish(SessionState.PinRequired(server, username, wrongPin = outcome.wrongPin))
            }

            SessionOutcome.PinLocked -> {
                current = null
                pin = null
                publish(SessionState.PinRequired(server, username, locked = true))
            }

            SessionOutcome.KeyRevoked -> {
                resetMemory()
                publish(SessionState.Unpaired(server, keptKey = !forgetKeyLocked(server)))
            }

            SessionOutcome.KeyRejected -> {
                // A bare 401 (server before #379) is also what a failed key lookup
                // (DB restarting) looked like — so the key is kept: a new pairing
                // overwrites it, logout/change server deletes it, and the next
                // start-up simply tries it again. 503s never get here (they throw).
                resetMemory()
                publish(SessionState.Unpaired(server, keptKey = true))
            }

            is SessionOutcome.AccountInactive -> {
                current = null
                publish(SessionState.AccountInactive(server, outcome.status))
            }
        }
    }

    /**
     * Drops the revoked key (server and device id stay). False when the store
     * could not be written: the key is then still there and the next attempt
     * gets the same definitive answer and tries again.
     */
    @Suppress("TooGenericExceptionCaught") // DataStore/keystore failures come as many unrelated types
    private suspend fun forgetKeyLocked(server: ServerUrl): Boolean =
        try {
            store.save(StoredCredentials(server.value))
            true
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            false
        }

    private fun setCurrent(session: DeviceSession) {
        current = session
        receivedAt = nowMs()
    }

    private fun remaining(ttlMs: Long): Long = receivedAt + ttlMs - nowMs()

    private fun resetMemory() {
        current = null
        pin = null
    }

    private fun publish(s: SessionState) {
        _state.value = s
    }

    private fun serverOf(s: SessionState): ServerUrl? =
        when (s) {
            is SessionState.Unpaired -> s.server
            is SessionState.PinRequired -> s.server
            is SessionState.Authenticated -> s.server
            is SessionState.Unavailable -> s.server
            is SessionState.AccountInactive -> s.server
            SessionState.Loading, SessionState.NoServer, is SessionState.StorageUnavailable -> null
        }

    companion object {
        const val REFRESH_MARGIN_MS = 60_000L
        private const val NANOS_PER_MS = 1_000_000L
    }
}
