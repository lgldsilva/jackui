package io.github.lgldsilva.jackui.tv.core.api

import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import okhttp3.HttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody

/** Server reachability + auth mode (used by the setup screen). */
interface ServerProbeApi {
    suspend fun status(server: ServerUrl): ServerStatus

    /** `GET /api/auth/config` → whether the server requires login. */
    suspend fun authEnabled(server: ServerUrl): Boolean
}

/** RFC 8628-shaped pairing (`/api/auth/device/start|token`). */
interface DevicePairingApi {
    suspend fun startPairing(
        server: ServerUrl,
        device: DeviceDescriptor,
    ): PairingOffer

    suspend fun pollPairing(
        server: ServerUrl,
        deviceCode: String,
    ): PairingPoll
}

/** Device key → short-lived session (`/api/auth/device/session`). */
fun interface DeviceSessionApi {
    suspend fun openSession(
        server: ServerUrl,
        deviceKey: String,
        pin: String?,
    ): SessionOutcome
}

/**
 * Typed JackUI client. Paths and field names follow the Go handlers
 * (`internal/handlers/auth_device.go`, `health.go`), which are the source of
 * truth — they use camelCase (`deviceCode`, `verificationPath`, …).
 */
class JackuiApi(
    private val client: OkHttpClient = defaultApiClient(),
) : ServerProbeApi,
    DevicePairingApi,
    DeviceSessionApi {
    override suspend fun status(server: ServerUrl): ServerStatus {
        val res = get(server, "/status")
        if (!res.isSuccessful) throw res.toHttpException()
        if (res.string("status") == null) throw ApiException.Protocol("not a JackUI /status response")
        return ServerStatus(
            version = res.string("version").orEmpty(),
            commit = res.string("commit"),
            role = res.string("role"),
            degraded = res.bool("degraded") ?: false,
        )
    }

    override suspend fun authEnabled(server: ServerUrl): Boolean {
        val res = get(server, "/api/auth/config")
        if (!res.isSuccessful) throw res.toHttpException()
        return res.bool("enabled") ?: throw ApiException.Protocol("auth config without 'enabled'")
    }

    override suspend fun startPairing(
        server: ServerUrl,
        device: DeviceDescriptor,
    ): PairingOffer {
        val body =
            mapOf("deviceId" to device.deviceId, "name" to device.name, "model" to device.model)
        val res = post(server, "/api/auth/device/start", body)
        if (!res.isSuccessful) throw res.toHttpException()
        return Parsers.pairingOffer(server, res)
    }

    override suspend fun pollPairing(
        server: ServerUrl,
        deviceCode: String,
    ): PairingPoll {
        val res = post(server, "/api/auth/device/token", mapOf("deviceCode" to deviceCode))
        if (res.isSuccessful) return PairingPoll.Approved(Parsers.pairedDevice(res))
        if (res.status != 400) throw res.toHttpException()
        return when (res.string("error")) {
            "authorization_pending" -> PairingPoll.Pending
            "slow_down" -> PairingPoll.SlowDown(res.int("interval"))
            "expired_token" -> PairingPoll.Expired
            "access_denied" -> PairingPoll.Denied
            else -> throw res.toHttpException()
        }
    }

    override suspend fun openSession(
        server: ServerUrl,
        deviceKey: String,
        pin: String?,
    ): SessionOutcome {
        require(deviceKey.none { it.isWhitespace() || it.isISOControl() }) { "device key must be a single token" }
        val body = if (pin.isNullOrEmpty()) emptyMap() else mapOf("pin" to pin)
        val res = post(server, "/api/auth/device/session", body, authorization = "Device $deviceKey")
        return when {
            res.isSuccessful -> SessionOutcome.Opened(Parsers.session(res.body, res.serverDateMs))
            res.status == 401 && res.bool("pinRequired") == true -> SessionOutcome.PinRequired(wrongPin = !pin.isNullOrEmpty())
            res.status == 401 && res.string("code") == CODE_INVALID_DEVICE_KEY -> SessionOutcome.KeyRevoked
            res.status == 401 -> SessionOutcome.KeyRejected
            res.status == 429 && res.bool("pinRequired") == true -> SessionOutcome.PinLocked
            res.status == 403 && res.string("status") in INACTIVE -> SessionOutcome.AccountInactive(res.string("status"))
            else -> throw res.toHttpException()
        }
    }

    private suspend fun get(
        server: ServerUrl,
        path: String,
    ): JsonResponse =
        client.awaitJson(
            Request
                .Builder()
                .url(url(server, path))
                .get()
                .header("Accept", JSON)
                .build(),
        )

    private suspend fun post(
        server: ServerUrl,
        path: String,
        fields: Map<String, String>,
        authorization: String? = null,
    ): JsonResponse {
        val json = JsonObject(fields.mapValues { JsonPrimitive(it.value) }).toString()
        val builder =
            Request
                .Builder()
                .url(url(server, path))
                .post(json.toRequestBody(JSON_MEDIA))
                .header("Accept", JSON)
        authorization?.let { builder.header("Authorization", it) }
        return client.awaitJson(builder.build())
    }

    private fun url(
        server: ServerUrl,
        path: String,
    ): HttpUrl = requireNotNull(server.resolve(path)) { "bad API path $path" }

    private companion object {
        const val JSON = "application/json"
        val INACTIVE = setOf("pending", "disabled")

        /** The server's definitive "drop this key" answer (`internal/handlers/auth_device_keyauth.go`). */
        const val CODE_INVALID_DEVICE_KEY = "invalid_device_key"
        val JSON_MEDIA = "application/json; charset=utf-8".toMediaType()
    }
}
