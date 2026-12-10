package io.github.lgldsilva.jackui.tv.core.api

import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import okhttp3.HttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.time.Duration

/** Jackett category filter, same values as the web's search bar (`SearchBar.tsx`). */
enum class SearchCategory(
    val code: String?,
) {
    ALL(null),
    MOVIES("2000"),
    SERIES("5000"),
    MUSIC("3000"),
    OTHER("7000"),
}

/** Home / Search / Details endpoints; every call needs [ApiAuth] (bearer null on open servers). */
interface CatalogApi {
    /** `GET /api/search?q=&category=` — live Jackett + cached history merged by the server (no pagination). */
    suspend fun search(
        auth: ApiAuth,
        query: String,
        category: SearchCategory = SearchCategory.ALL,
    ): List<SearchResult>

    /** `GET /api/library?limit=` — most recently played first. */
    suspend fun library(
        auth: ApiAuth,
        limit: Int,
    ): List<LibraryEntry>

    /** `GET /api/tmdb/trending` — weekly trending; 503 when TMDB is not configured. */
    suspend fun trending(auth: ApiAuth): List<TrendingTitle>

    /** `GET /api/stream/favorites`. */
    suspend fun favorites(auth: ApiAuth): List<Favorite>

    /** `POST /api/stream/favorite` `{name, infoHash, magnet, reason:"manual"}`. */
    suspend fun addFavorite(
        auth: ApiAuth,
        name: String,
        infoHash: String,
        magnet: String,
    )

    /** `DELETE /api/stream/favorite/:name`. */
    suspend fun removeFavorite(
        auth: ApiAuth,
        name: String,
    )

    /**
     * `POST /api/stream/add` `{magnet, infoHash}` — what the web's contents
     * modal does: activates the torrent on the server (waits for metadata) and
     * returns its file list. Like on the web, the server also records the
     * title in the user's library.
     */
    suspend fun torrentDetails(
        auth: ApiAuth,
        source: String,
        infoHash: String?,
    ): TorrentDetails
}

/**
 * OkHttp implementation of [CatalogApi]. Same rules as [JackuiApi]: no
 * redirects, bounded bodies (lists up to [MAX_LIST_BODY_BYTES]). Search and
 * stream/add wait on Jackett / the swarm, so they get longer deadlines.
 */
class CatalogClient(
    private val client: OkHttpClient = defaultApiClient(),
) : CatalogApi {
    private val slow: OkHttpClient by lazy {
        client
            .newBuilder()
            .readTimeout(SLOW_READ)
            .callTimeout(SLOW_CALL)
            .build()
    }

    override suspend fun search(
        auth: ApiAuth,
        query: String,
        category: SearchCategory,
    ): List<SearchResult> {
        val q = query.trim()
        require(q.isNotEmpty()) { "empty query" }
        val res =
            get(auth, "/api/search", slow) { url ->
                url.addQueryParameter("q", q)
                category.code?.let { url.addQueryParameter("category", it) }
            }
        return CatalogParsers.searchResults(res.element)
    }

    override suspend fun library(
        auth: ApiAuth,
        limit: Int,
    ): List<LibraryEntry> {
        require(limit > 0) { "limit must be positive" }
        val res = get(auth, "/api/library") { it.addQueryParameter("limit", limit.toString()) }
        return CatalogParsers.libraryEntries(res.element)
    }

    override suspend fun trending(auth: ApiAuth): List<TrendingTitle> = CatalogParsers.trending(get(auth, "/api/tmdb/trending").element)

    override suspend fun favorites(auth: ApiAuth): List<Favorite> = CatalogParsers.favorites(get(auth, "/api/stream/favorites").element)

    override suspend fun addFavorite(
        auth: ApiAuth,
        name: String,
        infoHash: String,
        magnet: String,
    ) {
        require(name.isNotBlank()) { "favorite name required" }
        post(auth, "/api/stream/favorite", mapOf("name" to name, "infoHash" to infoHash, "magnet" to magnet, "reason" to "manual"))
    }

    override suspend fun removeFavorite(
        auth: ApiAuth,
        name: String,
    ) {
        require(name.isNotBlank()) { "favorite name required" }
        val url = base(auth, "/api/stream/favorite").addPathSegment(name).build()
        execute(auth, Request.Builder().url(url).delete(), client)
    }

    override suspend fun torrentDetails(
        auth: ApiAuth,
        source: String,
        infoHash: String?,
    ): TorrentDetails {
        require(source.isNotBlank()) { "torrent source required" }
        val fields = mutableMapOf("magnet" to source)
        CatalogParsers.normalizeHash(infoHash)?.let { fields["infoHash"] = it }
        return CatalogParsers.torrentDetails(post(auth, "/api/stream/add", fields, slow).element)
    }

    private suspend fun get(
        auth: ApiAuth,
        path: String,
        http: OkHttpClient = client,
        query: (HttpUrl.Builder) -> Unit = {},
    ): RawResponse {
        val url = base(auth, path).also(query).build()
        return execute(auth, Request.Builder().url(url).get(), http)
    }

    private suspend fun post(
        auth: ApiAuth,
        path: String,
        fields: Map<String, String>,
        http: OkHttpClient = client,
    ): RawResponse {
        val json = JsonObject(fields.mapValues { JsonPrimitive(it.value) }).toString()
        return execute(auth, Request.Builder().url(base(auth, path).build()).post(json.toRequestBody(JSON_MEDIA)), http)
    }

    private suspend fun execute(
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

    private fun base(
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
