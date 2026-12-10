package io.github.lgldsilva.jackui.tv.core.api

import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import okhttp3.HttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.time.Duration

/**
 * Shared plumbing of the bearer-authenticated JSON clients (catalog, player):
 * same-origin URL building, `Authorization: Bearer` (header-safe only), bounded
 * bodies, non-2xx → [ApiException.Http]. [slow] is for endpoints that wait on
 * Jackett, the swarm or ffprobe.
 */
internal class AuthedCalls(
    val client: OkHttpClient,
) {
    val slow: OkHttpClient by lazy {
        client
            .newBuilder()
            .readTimeout(SLOW_READ)
            .callTimeout(SLOW_CALL)
            .build()
    }

    suspend fun get(
        auth: ApiAuth,
        path: String,
        http: OkHttpClient = client,
        query: (HttpUrl.Builder) -> Unit = {},
    ): RawResponse {
        val url = base(auth, path).also(query).build()
        return execute(auth, Request.Builder().url(url).get(), http)
    }

    suspend fun post(
        auth: ApiAuth,
        path: String,
        fields: Map<String, String>,
        http: OkHttpClient = client,
    ): RawResponse = send(auth, path, "POST", JsonObject(fields.mapValues { JsonPrimitive(it.value) }), http)

    /** [method] with a JSON body ([body] null → empty body, e.g. `POST /viewer`). */
    suspend fun send(
        auth: ApiAuth,
        path: String,
        method: String,
        body: JsonElement?,
        http: OkHttpClient = client,
        query: (HttpUrl.Builder) -> Unit = {},
    ): RawResponse {
        val url = base(auth, path).also(query).build()
        val payload = (body?.toString() ?: "").toRequestBody(JSON_MEDIA)
        return execute(auth, Request.Builder().url(url).method(method, payload), http)
    }

    suspend fun delete(
        auth: ApiAuth,
        url: HttpUrl,
    ): RawResponse = execute(auth, Request.Builder().url(url).delete(), client)

    suspend fun execute(
        auth: ApiAuth,
        builder: Request.Builder,
        http: OkHttpClient,
    ): RawResponse {
        builder.header("Accept", JSON)
        auth.bearer?.let {
            require(it.all { c -> c in '!'..'~' }) { "access token must be header-safe" }
            builder.header("Authorization", "Bearer $it")
        }
        val res = http.awaitBody(builder.build(), MAX_LIST_BODY_BYTES)
        if (!res.isSuccessful) throw res.toHttpException()
        return res
    }

    fun base(
        auth: ApiAuth,
        path: String,
    ): HttpUrl.Builder = requireNotNull(auth.server.resolve(path)) { "bad API path $path" }.newBuilder()

    private companion object {
        const val JSON = "application/json"
        val JSON_MEDIA = "application/json; charset=utf-8".toMediaType()
        val SLOW_READ: Duration = Duration.ofSeconds(90)
        val SLOW_CALL: Duration = Duration.ofSeconds(100)
    }
}

/**
 * Runs [block] with the session's credentials; a 401 on a bearer call drops
 * the cached access token and retries ONCE with a renewed one.
 */
internal suspend fun <T> AuthProvider.authorized(block: suspend (ApiAuth) -> T): T {
    val first = apiAuth() ?: throw ApiException.Unauthorized()
    return try {
        block(first)
    } catch (e: ApiException.Http) {
        val rejected = first.bearer
        if (e.status != HTTP_UNAUTHORIZED || rejected == null) throw e
        invalidate(rejected)
        val renewed = apiAuth() ?: throw ApiException.Unauthorized()
        block(renewed)
    }
}

internal const val HTTP_UNAUTHORIZED = 401
