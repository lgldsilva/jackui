package io.github.lgldsilva.jackui.tv.core.api

/** Public build info from `GET /status`. */
data class ServerStatus(
    val version: String,
    val commit: String?,
    val role: String?,
    val degraded: Boolean,
)

/** What the TV tells the server about itself on `POST /api/auth/device/start`. */
data class DeviceDescriptor(
    val deviceId: String,
    val name: String,
    val model: String,
)

/** A pairing offer: show [userCode] / QR of [verificationUrl], poll with [deviceCode]. */
data class PairingOffer(
    val deviceCode: String,
    val userCode: String,
    val verificationUrl: String,
    val expiresInSeconds: Int,
    val intervalSeconds: Int,
) {
    override fun toString(): String =
        "PairingOffer(deviceCode=***, userCode=$userCode, expiresInSeconds=$expiresInSeconds, intervalSeconds=$intervalSeconds)"
}

/** The signed-in user as the server reports it (subset). */
data class UserInfo(
    val id: Long,
    val username: String,
    val role: String,
)

/** Short-lived credentials minted for a paired device (amr=device). */
data class DeviceSession(
    val accessToken: String,
    val expiresAtEpochMs: Long,
    val mediaToken: String,
    val mediaExpiresAtEpochMs: Long,
    val user: UserInfo?,
    /** Access-token lifetime at receipt, measured on the server's clock. */
    val accessTtlMs: Long = 0,
    /** Media-token lifetime at receipt, measured on the server's clock. */
    val mediaTtlMs: Long = 0,
) {
    override fun toString(): String = "DeviceSession(accessToken=***, mediaToken=***, expiresAtEpochMs=$expiresAtEpochMs, user=$user)"
}

/** The long-lived, revocable device key plus the first session (returned once). */
data class PairedDevice(
    val deviceKey: String,
    val deviceKeyId: Long,
    val deviceId: String,
    val session: DeviceSession,
) {
    override fun toString(): String = "PairedDevice(deviceKeyId=$deviceKeyId, deviceId=$deviceId, user=${session.user?.username})"
}

/** One poll of `POST /api/auth/device/token` (RFC 8628 §3.5). */
sealed interface PairingPoll {
    data object Pending : PairingPoll

    data class SlowDown(
        val intervalSeconds: Int?,
    ) : PairingPoll

    data object Expired : PairingPoll

    data object Denied : PairingPoll

    /**
     * The server consumed the single-use code but failed to finish
     * (`code: pairing_consumed` — 503 while loading the approver / storing the
     * key, 500 signing the session): polling it again can only answer
     * `expired_token`, so a new code is needed.
     */
    data object Spent : PairingPoll

    data class Approved(
        val device: PairedDevice,
    ) : PairingPoll
}

/** Result of trading the device key on `POST /api/auth/device/session`. */
sealed interface SessionOutcome {
    data class Opened(
        val session: DeviceSession,
    ) : SessionOutcome

    /** The profile has a PIN; [wrongPin] when one was sent and refused. */
    data class PinRequired(
        val wrongPin: Boolean,
    ) : SessionOutcome

    /** Too many wrong PINs; the server locked the profile for a while. */
    data object PinLocked : SessionOutcome

    /**
     * 401 `code: invalid_device_key` (#379): the key is unknown or revoked, or
     * its user is gone. The ONLY answer on which the TV forgets its key.
     */
    data object KeyRevoked : SessionOutcome

    /**
     * Any other 401 without a PIN flag. Servers before #379 answered this for a
     * revoked key AND for a failed key lookup (database restarting), so it is
     * ambiguous: the key is kept and the user may try it again.
     */
    data object KeyRejected : SessionOutcome

    /** The account is pending or disabled. */
    data class AccountInactive(
        val status: String?,
    ) : SessionOutcome
}

/** One profile paired on this TV (`GET /api/auth/device/profiles`). */
data class DeviceProfile(
    val deviceKeyId: Long,
    val userId: Long,
    val username: String,
    val hasPin: Boolean,
)

/** Result of listing this TV's profiles with a device key. */
sealed interface ProfilesOutcome {
    data class Listed(
        val deviceId: String,
        val profiles: List<DeviceProfile>,
    ) : ProfilesOutcome

    /** 401 `code: invalid_device_key`: the key used to ask is gone for good (see [SessionOutcome.KeyRevoked]). */
    data object KeyRevoked : ProfilesOutcome

    /** Any other 401: ambiguous, the key is kept (see [SessionOutcome.KeyRejected]). */
    data object KeyRejected : ProfilesOutcome
}
