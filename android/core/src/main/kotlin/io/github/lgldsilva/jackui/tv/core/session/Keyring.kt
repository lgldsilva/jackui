package io.github.lgldsilva.jackui.tv.core.session

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.DeviceProfile

/** One row of the profile picker. */
data class ProfileChoice(
    val deviceKeyId: Long,
    val username: String,
    /** null when the server did not list this profile (only known locally). */
    val hasPin: Boolean?,
    /** This TV holds the profile's device key: switching needs no pairing. */
    val onThisTv: Boolean,
    /** The active profile. */
    val current: Boolean,
)

/**
 * The picker's content: the server's list merged with the keys stored on this
 * TV. [error] says why only the local part is shown (server unreachable, key
 * refused); the stored keys are kept in that case.
 */
data class ProfileDirectory(
    val choices: List<ProfileChoice>,
    val listed: Boolean,
    val error: ApiException? = null,
)

/** Pure keyring transitions over [StoredCredentials] (active key + the others). */
internal object Keyring {
    /** Same person: the same key, else the same user id, else (legacy rows without ids) the same username. */
    fun samePerson(
        a: StoredProfile,
        b: StoredProfile,
    ): Boolean =
        when {
            a.deviceKeyId == b.deviceKeyId && a.deviceKeyId != StoredCredentials.NO_ID -> true
            a.userId != null && b.userId != null -> a.userId == b.userId
            else -> a.username != null && a.username == b.username
        }

    /** A fresh pairing becomes the active profile; the previous one joins the others, and any older key of the same user is dropped. */
    fun withNewActive(
        saved: StoredCredentials,
        new: StoredProfile,
    ): StoredCredentials =
        saved.copy(
            deviceKey = new.deviceKey,
            deviceKeyId = new.deviceKeyId,
            username = new.username,
            userId = new.userId,
            others = (listOfNotNull(saved.active) + saved.others).filterNot { samePerson(it, new) },
        )

    /** Makes the stored profile [deviceKeyId] active (the current one joins the others); null when this TV has no such key. */
    fun activate(
        saved: StoredCredentials,
        deviceKeyId: Long,
    ): StoredCredentials? {
        val target = saved.others.firstOrNull { it.deviceKeyId == deviceKeyId } ?: return null
        return saved.copy(
            deviceKey = target.deviceKey,
            deviceKeyId = target.deviceKeyId,
            username = target.username,
            userId = target.userId,
            others = listOfNotNull(saved.active) + saved.others.filterNot { it === target },
        )
    }

    /** Forgets the active key (revoked); the other profiles stay. */
    fun withoutActive(saved: StoredCredentials): StoredCredentials =
        saved.copy(deviceKey = null, deviceKeyId = null, username = null, userId = null)

    /** Forgets one of the other profiles' keys (revoked). */
    fun withoutOther(
        saved: StoredCredentials,
        deviceKeyId: Long,
    ): StoredCredentials = saved.copy(others = saved.others.filterNot { it.deviceKeyId == deviceKeyId })

    /** [deviceKey] is still stored here, active or not. */
    fun holds(
        saved: StoredCredentials,
        deviceKey: String,
    ): Boolean = saved.deviceKey == deviceKey || saved.others.any { it.deviceKey == deviceKey }

    /** What this TV knows without asking the server. */
    fun local(saved: StoredCredentials): List<ProfileChoice> {
        val active = saved.active
        return (listOfNotNull(active) + saved.others).mapIndexed { i, p ->
            ProfileChoice(p.deviceKeyId, p.username ?: "#${p.deviceKeyId}", null, onThisTv = true, current = active != null && i == 0)
        }
    }

    /**
     * The server's list, each marked as stored here or not (by key id: a
     * local key of the same user under another id is stale), plus the local
     * keys the server did not list (kept: only a 401 invalid_device_key
     * forgets a key). Current first, then the ones this TV can switch to.
     */
    fun merge(
        saved: StoredCredentials,
        listed: List<DeviceProfile>,
    ): List<ProfileChoice> {
        val activeId = saved.active?.deviceKeyId
        val localIds = (listOfNotNull(saved.active) + saved.others).map { it.deviceKeyId }.toSet()
        val fromServer =
            listed.map { p ->
                ProfileChoice(
                    p.deviceKeyId,
                    p.username,
                    p.hasPin,
                    onThisTv = p.deviceKeyId in localIds,
                    current = p.deviceKeyId == activeId,
                )
            }
        val serverIds = listed.map { it.deviceKeyId }.toSet()
        return ordered(fromServer + local(saved).filterNot { it.deviceKeyId in serverIds })
    }

    private fun ordered(choices: List<ProfileChoice>): List<ProfileChoice> =
        choices.sortedWith(compareByDescending<ProfileChoice> { it.current }.thenByDescending { it.onThisTv })
}
