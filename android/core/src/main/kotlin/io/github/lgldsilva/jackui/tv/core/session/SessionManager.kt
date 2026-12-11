package io.github.lgldsilva.jackui.tv.core.session

import io.github.lgldsilva.jackui.tv.core.api.ApiAuth
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.AuthProvider
import io.github.lgldsilva.jackui.tv.core.api.DeviceProfilesApi
import io.github.lgldsilva.jackui.tv.core.api.DeviceSession
import io.github.lgldsilva.jackui.tv.core.api.DeviceSessionApi
import io.github.lgldsilva.jackui.tv.core.api.PairedDevice
import io.github.lgldsilva.jackui.tv.core.api.ProfilesOutcome
import io.github.lgldsilva.jackui.tv.core.api.ServerProbeApi
import io.github.lgldsilva.jackui.tv.core.api.SessionOutcome
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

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
    private val profilesApi: DeviceProfilesApi = DeviceProfilesApi { _, _ -> throw ApiException.Unauthorized() },
    /** Monotonic clock (ms): token lifetimes are anchored to it, never to the wall clock. */
    private val nowMs: () -> Long = { System.nanoTime() / NANOS_PER_MS },
) : AuthProvider,
    ProfileSessions {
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
                if (saved.deviceKey == null) return@withLock publish(unpaired(server, saved))
                renewLocked(server, saved)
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

    /**
     * Pairing approved: persist the key first, then expose the session. The
     * new profile becomes the active one; profiles already stored for this
     * server stay (an older key of the same user is replaced).
     */
    suspend fun completePairing(
        server: ServerUrl,
        paired: PairedDevice,
    ) = mutex.withLock {
        val user = paired.session.user
        val saved = store.load()?.takeIf { it.server == server.value } ?: StoredCredentials(server.value)
        val new = StoredProfile(paired.deviceKey, paired.deviceKeyId, user?.id, user?.username)
        store.save(Keyring.withNewActive(saved, new))
        resetMemory()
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
            if (saved?.deviceKey == null) return@withLock publish(unpaired(st.server, saved))
            pin = entered
            try {
                renewLocked(st.server, saved)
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
    suspend fun accessToken(): String? = accessTokenFor(null)

    /** [accessToken], but null when the session is no longer [expected] (a profile switch happened meanwhile). */
    private suspend fun accessTokenFor(expected: SessionState.Authenticated?): String? =
        mutex.withLock {
            val st = _state.value as? SessionState.Authenticated ?: return@withLock null
            if (st.open || (expected != null && st != expected)) return@withLock null
            current?.takeIf { remaining(it.accessTtlMs) > REFRESH_MARGIN_MS }?.let { return@withLock it.accessToken }
            val saved = store.load()
            if (saved?.deviceKey == null) {
                publish(unpaired(st.server, saved))
                return@withLock null
            }
            renewLocked(st.server, saved)
            current?.accessToken
        }

    /**
     * [AuthProvider] view: the server + bearer for API calls while
     * [SessionState.Authenticated] (bearer null on open servers); null otherwise.
     */
    override suspend fun apiAuth(): ApiAuth? {
        val st = _state.value as? SessionState.Authenticated ?: return null
        if (st.open) return ApiAuth(st.server, null)
        // A call that read profile A's state, then waited through a switch, must not get B's token.
        val token = accessTokenFor(st) ?: return null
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
     * Logout: forget every profile's device key on this TV but keep the
     * server. The keys stay valid server-side until revoked from the web UI
     * (device tokens may not manage devices).
     */
    suspend fun logout() =
        mutex.withLock {
            val server = _state.value.serverOrNull()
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

    /**
     * The profile picker's list: `GET /api/auth/device/profiles` asked with
     * the active key (or another stored one when none is active), merged with
     * the keys stored here. Network/5xx/ambiguous 401 → the local list with
     * the error (keys kept); `401 invalid_device_key` → that key is forgotten
     * (the active one: the session ends like on renewal).
     */
    override suspend fun profiles(): ProfileDirectory =
        mutex.withLock {
            val saved = store.load() ?: return@withLock ProfileDirectory(emptyList(), listed = false)
            val server = ServerUrl.parseOrNull(saved.server) ?: return@withLock ProfileDirectory(emptyList(), listed = false)
            val asker = saved.active ?: saved.others.firstOrNull() ?: return@withLock ProfileDirectory(emptyList(), listed = false)
            val outcome =
                try {
                    profilesApi.listProfiles(server, asker.deviceKey)
                } catch (e: ApiException) {
                    return@withLock ProfileDirectory(Keyring.local(saved), listed = false, error = e)
                }
            when (outcome) {
                is ProfilesOutcome.Listed -> ProfileDirectory(Keyring.merge(saved, outcome.profiles), listed = true)
                ProfilesOutcome.KeyRejected -> ProfileDirectory(Keyring.local(saved), listed = false, error = ApiException.Unauthorized())
                ProfilesOutcome.KeyRevoked -> forgetAskerLocked(server, saved, asker)
            }
        }

    private suspend fun forgetAskerLocked(
        server: ServerUrl,
        saved: StoredCredentials,
        asker: StoredProfile,
    ): ProfileDirectory {
        val wasActive = saved.deviceKey != null
        val next = if (wasActive) Keyring.withoutActive(saved) else Keyring.withoutOther(saved, asker.deviceKeyId)
        val forgotten = saveQuietly(next)
        val kept = if (forgotten) next else saved
        if (wasActive) {
            resetMemory()
            publish(SessionState.Unpaired(server, keptKey = !forgotten, canSwitch = kept.others.isNotEmpty()))
        }
        return ProfileDirectory(Keyring.local(kept), listed = false, error = ApiException.Unauthorized())
    }

    /**
     * Makes the stored profile [deviceKeyId] active and opens its session
     * (its PIN, if any, is asked like at start-up). Unknown ids are ignored.
     */
    @Suppress("TooGenericExceptionCaught") // DataStore/keystore failures come as many unrelated types
    override suspend fun switchProfile(deviceKeyId: Long) =
        mutex.withLock {
            val saved =
                try {
                    store.load()
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    return@withLock publish(SessionState.StorageUnavailable(e))
                } ?: return@withLock
            val server = ServerUrl.parseOrNull(saved.server) ?: return@withLock
            val alreadyActive = saved.deviceKey != null && saved.deviceKeyId == deviceKeyId
            if (alreadyActive && _state.value is SessionState.Authenticated) return@withLock
            val next = if (alreadyActive) saved else Keyring.activate(saved, deviceKeyId) ?: return@withLock
            resetMemory()
            // The previous profile's screens must be gone before the new key is in use: until the
            // renewal answers, nothing may call the API with this profile's token on their behalf.
            publish(SessionState.Loading)
            try {
                if (next !== saved) store.save(next)
                renewLocked(server, next)
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiException) {
                publish(SessionState.Unavailable(server, e))
            } catch (e: Exception) {
                publish(SessionState.StorageUnavailable(e))
            }
        }

    /**
     * Pair another profile on this TV: shows the pairing screen while the
     * stored profiles stay; going back ([restore]) reopens the active one.
     */
    override suspend fun addProfile() =
        mutex.withLock {
            val server = _state.value.serverOrNull() ?: return@withLock
            resetMemory()
            publish(SessionState.Unpaired(server, adding = true))
        }

    /** Renews the ACTIVE profile of [saved] (its key must be set). */
    private suspend fun renewLocked(
        server: ServerUrl,
        saved: StoredCredentials,
    ) {
        val key = requireNotNull(saved.deviceKey)
        val username = saved.username
        val canSwitch = saved.others.isNotEmpty()
        when (val outcome = sessions.openSession(server, key, pin)) {
            is SessionOutcome.Opened -> {
                setCurrent(outcome.session)
                publish(SessionState.Authenticated(server, outcome.session.user, open = false))
            }

            is SessionOutcome.PinRequired -> {
                current = null
                pin = null
                publish(SessionState.PinRequired(server, username, wrongPin = outcome.wrongPin, canSwitch = canSwitch))
            }

            SessionOutcome.PinLocked -> {
                current = null
                pin = null
                publish(SessionState.PinRequired(server, username, locked = true, canSwitch = canSwitch))
            }

            SessionOutcome.KeyRevoked -> {
                resetMemory()
                val forgotten = saveQuietly(Keyring.withoutActive(saved))
                publish(SessionState.Unpaired(server, keptKey = !forgotten, canSwitch = canSwitch))
            }

            SessionOutcome.KeyRejected -> {
                // A bare 401 (server before #379) is also what a failed key lookup
                // (DB restarting) looked like — so the key is kept: a new pairing
                // overwrites it, logout/change server deletes it, and the next
                // start-up simply tries it again. 503s never get here (they throw).
                resetMemory()
                publish(SessionState.Unpaired(server, keptKey = true, canSwitch = canSwitch))
            }

            is SessionOutcome.AccountInactive -> {
                current = null
                publish(SessionState.AccountInactive(server, outcome.status, canSwitch = canSwitch))
            }
        }
    }

    /**
     * Persists [next] (a revoked key dropped; server, device id and the other
     * profiles stay). False when the store could not be written: the key is
     * then still there and the next attempt gets the same definitive answer
     * and tries again.
     */
    @Suppress("TooGenericExceptionCaught") // DataStore/keystore failures come as many unrelated types
    private suspend fun saveQuietly(next: StoredCredentials): Boolean =
        try {
            store.save(next)
            true
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            false
        }

    private fun unpaired(
        server: ServerUrl,
        saved: StoredCredentials?,
    ): SessionState.Unpaired = SessionState.Unpaired(server, canSwitch = saved?.others.orEmpty().isNotEmpty())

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

    companion object {
        const val REFRESH_MARGIN_MS = 60_000L
        private const val NANOS_PER_MS = 1_000_000L
    }
}
