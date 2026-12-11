package io.github.lgldsilva.jackui.tv.core.api

import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.longOrNull
import java.time.OffsetDateTime
import java.time.format.DateTimeParseException

/** Strict response decoding: anything off-contract becomes [ApiException.Protocol]. */
internal object Parsers {
    private val USER_CODE = Regex("^[A-Z0-9]{4}(-?[A-Z0-9]{4}){0,3}$")
    private const val MAX_TOKEN = 8192
    private const val MAX_INTERVAL_S = 300
    private const val MAX_EXPIRES_S = 3600
    private const val MAX_PROFILES = 50
    private const val MAX_USERNAME = 128

    fun pairingOffer(
        server: ServerUrl,
        res: JsonResponse,
    ): PairingOffer {
        val userCode = res.string("userCode")?.takeIf { USER_CODE.matches(it) } ?: protocol("bad userCode")
        val path = res.string("verificationPath") ?: protocol("missing verificationPath")
        val verification = server.resolve(path) ?: protocol("verificationPath must be a same-origin path")
        return PairingOffer(
            deviceCode = token(res.body, "deviceCode"),
            userCode = userCode,
            verificationUrl = verification.toString(),
            expiresInSeconds = res.int("expiresIn")?.takeIf { it in 1..MAX_EXPIRES_S } ?: protocol("bad expiresIn"),
            intervalSeconds = res.int("interval")?.takeIf { it in 1..MAX_INTERVAL_S } ?: protocol("bad interval"),
        )
    }

    /**
     * `{deviceId, profiles: [{deviceKeyId, userId, username, hasPin}]}`. A
     * malformed entry is skipped (the rest of the list stays usable); a missing
     * list or device id is off-contract. At most [MAX_PROFILES] are kept.
     */
    fun profiles(res: JsonResponse): ProfilesOutcome.Listed {
        val deviceId = res.string("deviceId")?.takeIf { it.isNotEmpty() } ?: protocol("missing deviceId")
        val list = res.body["profiles"] as? JsonArray ?: protocol("missing profiles")
        val profiles =
            list
                .mapNotNull { (it as? JsonObject)?.let(::profileOrNull) }
                .distinctBy { it.deviceKeyId }
                .take(MAX_PROFILES)
        return ProfilesOutcome.Listed(deviceId, profiles)
    }

    private fun profileOrNull(o: JsonObject): DeviceProfile? {
        val id = (o["deviceKeyId"] as? JsonPrimitive)?.takeIf { !it.isString }?.longOrNull ?: return null
        val userId = (o["userId"] as? JsonPrimitive)?.takeIf { !it.isString }?.longOrNull ?: return null
        val name = str(o, "username")?.trim()?.takeIf { it.isNotEmpty() && it.length <= MAX_USERNAME } ?: return null
        val hasPin = (o["hasPin"] as? JsonPrimitive)?.takeIf { !it.isString }?.booleanOrNull ?: return null
        return DeviceProfile(id, userId, name, hasPin)
    }

    fun pairedDevice(res: JsonResponse): PairedDevice =
        PairedDevice(
            deviceKey = token(res.body, "deviceKey"),
            deviceKeyId = long(res.body, "deviceKeyId"),
            deviceId = res.string("deviceId") ?: protocol("missing deviceId"),
            session = session(res.body, res.serverDateMs),
        )

    /**
     * Lifetimes are measured against the server's own clock (`Date` header,
     * falling back to ours), so a TV whose wall clock is off by minutes
     * still renews on time.
     */
    fun session(
        body: JsonObject,
        serverDateMs: Long?,
        localNowMs: Long = System.currentTimeMillis(),
    ): DeviceSession {
        val reference = serverDateMs ?: localNowMs
        val expires = instant(body, "expiresAt")
        val mediaExpires = instant(body, "mediaExpiresAt")
        return DeviceSession(
            accessToken = token(body, "access"),
            expiresAtEpochMs = expires,
            mediaToken = token(body, "mediaToken"),
            mediaExpiresAtEpochMs = mediaExpires,
            user = (body["user"] as? JsonObject)?.let(::user),
            accessTtlMs = (expires - reference).coerceAtLeast(0),
            mediaTtlMs = (mediaExpires - reference).coerceAtLeast(0),
        )
    }

    private fun user(o: JsonObject): UserInfo =
        UserInfo(
            id = long(o, "id"),
            username = str(o, "username") ?: protocol("user without username"),
            role = str(o, "role").orEmpty(),
        )

    private fun str(
        o: JsonObject,
        key: String,
    ): String? = (o[key] as? JsonPrimitive)?.takeIf { it.isString }?.contentOrNull

    private fun long(
        o: JsonObject,
        key: String,
    ): Long = (o[key] as? JsonPrimitive)?.takeIf { !it.isString }?.longOrNull ?: protocol("bad $key")

    /** Opaque secrets: non-empty, bounded, header-safe (no whitespace/controls). */
    private fun token(
        o: JsonObject,
        key: String,
    ): String {
        val v = str(o, key) ?: protocol("missing $key")
        val ok = v.isNotEmpty() && v.length <= MAX_TOKEN && v.all { it in '!'..'~' }
        return if (ok) v else protocol("bad $key")
    }

    private fun instant(
        o: JsonObject,
        key: String,
    ): Long {
        val raw = str(o, key) ?: protocol("missing $key")
        return try {
            OffsetDateTime.parse(raw).toInstant().toEpochMilli()
        } catch (e: DateTimeParseException) {
            throw ApiException.Protocol("bad $key", e)
        }
    }

    private fun protocol(detail: String): Nothing = throw ApiException.Protocol(detail)
}
