package io.github.lgldsilva.jackui.tv.core.api

import okhttp3.OkHttpClient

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

    /** `GET /api/stream/info/:hash` — an ACTIVE torrent's details (404 when not active); persists nothing. */
    suspend fun activeTorrent(
        auth: ApiAuth,
        infoHash: String,
    ): TorrentDetails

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
    client: OkHttpClient = defaultApiClient(),
) : CatalogApi {
    private val calls = AuthedCalls(client)

    override suspend fun search(
        auth: ApiAuth,
        query: String,
        category: SearchCategory,
    ): List<SearchResult> {
        val q = query.trim()
        require(q.isNotEmpty()) { "empty query" }
        val res =
            calls.get(auth, "/api/search", calls.slow) { url ->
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
        val res = calls.get(auth, "/api/library") { it.addQueryParameter("limit", limit.toString()) }
        return CatalogParsers.libraryEntries(res.element)
    }

    override suspend fun trending(auth: ApiAuth): List<TrendingTitle> =
        CatalogParsers.trending(
            calls.get(auth, "/api/tmdb/trending").element,
        )

    override suspend fun favorites(auth: ApiAuth): List<Favorite> =
        CatalogParsers.favorites(
            calls.get(auth, "/api/stream/favorites").element,
        )

    override suspend fun addFavorite(
        auth: ApiAuth,
        name: String,
        infoHash: String,
        magnet: String,
    ) {
        require(name.isNotBlank()) { "favorite name required" }
        calls.post(auth, "/api/stream/favorite", mapOf("name" to name, "infoHash" to infoHash, "magnet" to magnet, "reason" to "manual"))
    }

    override suspend fun removeFavorite(
        auth: ApiAuth,
        name: String,
    ) {
        require(name.isNotBlank()) { "favorite name required" }
        calls.delete(auth, calls.base(auth, "/api/stream/favorite").addPathSegment(name).build())
    }

    override suspend fun activeTorrent(
        auth: ApiAuth,
        infoHash: String,
    ): TorrentDetails {
        val hash = requireNotNull(CatalogParsers.normalizeHash(infoHash)) { "info hash required" }
        return CatalogParsers.torrentDetails(calls.get(auth, "/api/stream/info/$hash").element)
    }

    override suspend fun torrentDetails(
        auth: ApiAuth,
        source: String,
        infoHash: String?,
    ): TorrentDetails {
        require(source.isNotBlank()) { "torrent source required" }
        val fields = mutableMapOf("magnet" to source)
        CatalogParsers.normalizeHash(infoHash)?.let { fields["infoHash"] = it }
        return CatalogParsers.torrentDetails(calls.post(auth, "/api/stream/add", fields, calls.slow).element)
    }
}
