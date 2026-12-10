package io.github.lgldsilva.jackui.tv.core.api

import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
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

    fun pairedDevice(res: JsonResponse): PairedDevice =
        PairedDevice(
            deviceKey = token(res.body, "deviceKey"),
            deviceKeyId = long(res.body, "deviceKeyId"),
            deviceId = res.string("deviceId") ?: protocol("missing deviceId"),
            session = session(res.body),
        )

    fun session(body: JsonObject): DeviceSession =
        DeviceSession(
            accessToken = token(body, "access"),
            expiresAtEpochMs = instant(body, "expiresAt"),
            mediaToken = token(body, "mediaToken"),
            mediaExpiresAtEpochMs = instant(body, "mediaExpiresAt"),
            user = (body["user"] as? JsonObject)?.let(::user),
        )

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
