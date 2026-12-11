package io.github.lgldsilva.jackui.tv.core.session

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.UserInfo
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl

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
        /** Pairing ANOTHER profile while the current one stays stored: the UI offers to go back. */
        val adding: Boolean = false,
        /** Other profiles' keys are stored on this TV: the UI offers the profile picker. */
        val canSwitch: Boolean = false,
    ) : SessionState

    /** The paired profile has a PIN. */
    data class PinRequired(
        val server: ServerUrl,
        val username: String?,
        val wrongPin: Boolean = false,
        val locked: Boolean = false,
        /** Other profiles' keys are stored on this TV: the UI offers the profile picker. */
        val canSwitch: Boolean = false,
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
        /** Other profiles' keys are stored on this TV: the UI offers the profile picker. */
        val canSwitch: Boolean = false,
    ) : SessionState
}

/** The server the state is about; null before one is chosen. */
internal fun SessionState.serverOrNull(): ServerUrl? =
    when (this) {
        is SessionState.Unpaired -> server
        is SessionState.PinRequired -> server
        is SessionState.Authenticated -> server
        is SessionState.Unavailable -> server
        is SessionState.AccountInactive -> server
        SessionState.Loading, SessionState.NoServer, is SessionState.StorageUnavailable -> null
    }

/** The profile picker can be offered: signed in on a server with auth, or a PIN / pairing screen with other stored profiles. */
val SessionState.offersProfiles: Boolean
    get() =
        when (this) {
            is SessionState.Authenticated -> !open
            is SessionState.PinRequired -> canSwitch
            is SessionState.Unpaired -> canSwitch
            is SessionState.AccountInactive -> canSwitch
            else -> false
        }
