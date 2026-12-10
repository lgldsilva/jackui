package io.github.lgldsilva.jackui.tv.core.api

import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonObject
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
internal suspend fun OkHttpClient.awaitJson(request: Request): JsonResponse =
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
                    val result = runCatching { response.use(::readJson) }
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

private fun readJson(response: Response): JsonResponse {
    if (response.code in 300..399) throw ApiException.Redirect(response.code)
    val text =
        try {
            readCapped(response)
        } catch (e: IOException) {
            throw mapIoException(e)
        }
    val date = response.headers.getDate("Date")?.time
    if (text.isBlank()) return JsonResponse(response.code, JsonObject(emptyMap()), date)
    val obj =
        try {
            ApiJson.parseToJsonElement(text).jsonObject
        } catch (e: IllegalArgumentException) {
            if (!response.isSuccessful) return JsonResponse(response.code, JsonObject(emptyMap()), date)
            throw ApiException.Protocol("body is not a JSON object", e)
        }
    return JsonResponse(response.code, obj, date)
}

private fun readCapped(response: Response): String {
    val source = response.body.source()
    if (source.request(MAX_BODY_BYTES + 1)) throw ApiException.Protocol("response body exceeds $MAX_BODY_BYTES bytes")
    return source.buffer.readUtf8()
}
