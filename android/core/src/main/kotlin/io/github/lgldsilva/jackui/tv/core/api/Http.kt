package io.github.lgldsilva.jackui.tv.core.api

import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import okhttp3.Call
import okhttp3.Callback
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import java.io.IOException
import java.io.InterruptedIOException
import java.net.SocketTimeoutException
import java.time.Duration
import javax.net.ssl.SSLException
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/** A raw response: status + parsed JSON object (empty when the body was empty). */
internal data class JsonResponse(
    val status: Int,
    val body: JsonObject,
    /** The server's `Date` header (epoch ms), used to turn absolute expiries into lifetimes. */
    val serverDateMs: Long? = null,
) {
    val isSuccessful: Boolean get() = status in 200..299

    fun string(key: String): String? = (body[key] as? JsonPrimitive)?.contentOrNull

    fun int(key: String): Int? = (body[key] as? JsonPrimitive)?.intOrNull

    fun bool(key: String): Boolean? = (body[key] as? JsonPrimitive)?.booleanOrNull

    fun toHttpException(): ApiException.Http = ApiException.Http(status, string("error"), string("code"))
}

internal val ApiJson = Json { ignoreUnknownKeys = true }

/** Hard cap on any API body: a hostile or broken server cannot OOM the TV. */
internal const val MAX_BODY_BYTES = 1L shl 20

/** List endpoints (search results, library) may legitimately be larger. */
internal const val MAX_LIST_BODY_BYTES = 8L shl 20

/** OkHttp defaults for the JackUI API: bounded timeouts and NO redirects. */
fun defaultApiClient(userAgent: String = "JackUI-TV"): OkHttpClient =
    OkHttpClient
        .Builder()
        .connectTimeout(Duration.ofSeconds(10))
        .readTimeout(Duration.ofSeconds(15))
        .callTimeout(Duration.ofSeconds(30))
        .followRedirects(false)
        .followSslRedirects(false)
        .addInterceptor { chain ->
            chain.proceed(
                chain
                    .request()
                    .newBuilder()
                    .header("User-Agent", userAgent)
                    .build(),
            )
        }.build()

/**
 * Executes [request] without blocking the caller: the body is read and parsed
 * on OkHttp's dispatcher thread (never on Android's Main thread), and the call
 * is cancelled with the coroutine.
 */
internal suspend fun OkHttpClient.awaitJson(request: Request): JsonResponse = awaitBody(request, MAX_BODY_BYTES).toObjectResponse()

/**
 * Like [awaitJson] but keeps any JSON value (list endpoints answer with a top-level
 * array) and allows a larger body ([maxBytes]); `element` is null for an empty or
 * non-JSON error body.
 */
internal suspend fun OkHttpClient.awaitBody(
    request: Request,
    maxBytes: Long,
): RawResponse =
    suspendCancellableCoroutine { cont ->
        val call = newCall(request)
        cont.invokeOnCancellation { call.cancel() }
        call.enqueue(
            object : Callback {
                override fun onFailure(
                    call: Call,
                    e: IOException,
                ) {
                    cont.resumeWithException(mapIoException(e))
                }

                override fun onResponse(
                    call: Call,
                    response: Response,
                ) {
                    val result = runCatching { response.use { readBody(it, maxBytes) } }
                    result.fold({ cont.resume(it) }, { cont.resumeWithException(it) })
                }
            },
        )
    }

internal fun mapIoException(e: IOException): ApiException =
    when (e) {
        is SSLException -> ApiException.Tls(e)
        is SocketTimeoutException -> ApiException.Timeout(e)
        is InterruptedIOException -> ApiException.Timeout(e)
        else -> ApiException.Network(e)
    }

/** A raw response whose body may be any JSON value (null when empty / not JSON on an error). */
internal data class RawResponse(
    val status: Int,
    val element: JsonElement?,
    val serverDateMs: Long? = null,
) {
    val isSuccessful: Boolean get() = status in 200..299

    fun toObjectResponse(): JsonResponse {
        val obj = element as? JsonObject
        if (obj == null && element != null && isSuccessful) throw ApiException.Protocol("body is not a JSON object")
        return JsonResponse(status, obj ?: JsonObject(emptyMap()), serverDateMs)
    }

    /** The error envelope (`{"error","code"}`) when there is one. */
    fun toHttpException(): ApiException.Http = toObjectResponse().toHttpException()
}

private fun readBody(
    response: Response,
    maxBytes: Long,
): RawResponse {
    if (response.code in 300..399) throw ApiException.Redirect(response.code)
    val text =
        try {
            readCapped(response, maxBytes)
        } catch (e: IOException) {
            throw mapIoException(e)
        }
    val date = response.headers.getDate("Date")?.time
    if (text.isBlank()) return RawResponse(response.code, null, date)
    val element =
        try {
            ApiJson.parseToJsonElement(text)
        } catch (e: IllegalArgumentException) {
            if (!response.isSuccessful) return RawResponse(response.code, null, date)
            throw ApiException.Protocol("body is not JSON", e)
        }
    return RawResponse(response.code, element, date)
}

private fun readCapped(
    response: Response,
    maxBytes: Long,
): String {
    val source = response.body.source()
    if (source.request(maxBytes + 1)) throw ApiException.Protocol("response body exceeds $maxBytes bytes")
    return source.buffer.readUtf8()
}
