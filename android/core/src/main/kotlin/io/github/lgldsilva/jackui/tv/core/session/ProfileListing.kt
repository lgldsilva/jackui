package io.github.lgldsilva.jackui.tv.core.session

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.ProfilesOutcome
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl

/**
 * The pure half of [SessionManager.profiles]: which stored key asks
 * `GET /api/auth/device/profiles`, and what its answer means for what is
 * stored once it arrives. The request runs without the session lock, so the
 * keyring may have changed meanwhile (switch, logout, another server).
 */
internal object ProfileListing {
    val EMPTY = ProfileDirectory(emptyList(), listed = false)

    /** The server and the key that asks: the active one, else the first other; null = nothing to ask with. */
    fun asker(saved: StoredCredentials?): Pair<ServerUrl, StoredProfile>? {
        val server = saved?.let { ServerUrl.parseOrNull(it.server) } ?: return null
        val asker = saved.active ?: saved.others.firstOrNull() ?: return null
        return server to asker
    }

    sealed interface Verdict {
        data class Show(
            val directory: ProfileDirectory,
        ) : Verdict

        /** `invalid_device_key`: store [next] (without the asking key); [endsSession] when it was the active one. */
        data class Forget(
            val saved: StoredCredentials,
            val next: StoredCredentials,
            val endsSession: Boolean,
        ) : Verdict
    }

    /**
     * Judges [answer] (asked by [asker] of [server]) against [saved], what is
     * stored now: another server / no credentials → nothing; the asking key
     * forgotten meanwhile → the local list (a stale answer changes nothing);
     * a failure / ambiguous 401 → the local list with the error; a listing →
     * merged; a revoked key → forgotten wherever it is now (a switch made
     * meanwhile moved it to the others: the new session is not ended).
     */
    fun judge(
        saved: StoredCredentials?,
        server: ServerUrl,
        asker: StoredProfile,
        answer: Result<ProfilesOutcome>,
    ): Verdict {
        val now = saved?.takeIf { it.server == server.value } ?: return Verdict.Show(EMPTY)
        if (!Keyring.holds(now, asker.deviceKey)) return Verdict.Show(ProfileDirectory(Keyring.local(now), listed = false))
        val outcome =
            // Only ApiException is ever caught into [answer] (SessionManager.profiles).
            answer.getOrElse { e -> return Verdict.Show(ProfileDirectory(Keyring.local(now), listed = false, error = e as ApiException)) }
        return when (outcome) {
            is ProfilesOutcome.Listed -> {
                Verdict.Show(ProfileDirectory(Keyring.merge(now, outcome.profiles), listed = true))
            }

            ProfilesOutcome.KeyRejected -> {
                Verdict.Show(ProfileDirectory(Keyring.local(now), listed = false, error = ApiException.Unauthorized()))
            }

            ProfilesOutcome.KeyRevoked -> {
                val active = now.deviceKey == asker.deviceKey
                Verdict.Forget(now, if (active) Keyring.withoutActive(now) else Keyring.withoutOther(now, asker.deviceKeyId), active)
            }
        }
    }
}
