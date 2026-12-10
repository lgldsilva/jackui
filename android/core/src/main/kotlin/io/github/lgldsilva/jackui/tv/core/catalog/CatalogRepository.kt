package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.ApiAuth
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.AuthProvider
import io.github.lgldsilva.jackui.tv.core.api.CatalogApi
import io.github.lgldsilva.jackui.tv.core.api.Favorite
import io.github.lgldsilva.jackui.tv.core.api.LibraryEntry
import io.github.lgldsilva.jackui.tv.core.api.SearchCategory
import io.github.lgldsilva.jackui.tv.core.api.SearchResult
import io.github.lgldsilva.jackui.tv.core.api.TorrentDetails
import io.github.lgldsilva.jackui.tv.core.api.TrendingTitle

/**
 * Catalog calls with the session's credentials. A 401 on a bearer call drops
 * the cached access token and retries ONCE with a renewed one (the session
 * manager moves to Unpaired if the device key itself was revoked).
 */
class CatalogRepository(
    private val api: CatalogApi,
    private val auth: AuthProvider,
) {
    suspend fun search(
        query: String,
        category: SearchCategory,
    ): List<SearchResult> = authorized { api.search(it, query, category) }

    suspend fun library(limit: Int = HomeRules.LIBRARY_FETCH_LIMIT): List<LibraryEntry> = authorized { api.library(it, limit) }

    suspend fun trending(): List<TrendingTitle> = authorized { api.trending(it) }

    suspend fun favorites(): List<Favorite> = authorized { api.favorites(it) }

    suspend fun addFavorite(
        name: String,
        infoHash: String,
        magnet: String,
    ) = authorized { api.addFavorite(it, name, infoHash, magnet) }

    suspend fun removeFavorite(name: String) = authorized { api.removeFavorite(it, name) }

    suspend fun torrentDetails(
        source: String,
        infoHash: String?,
    ): TorrentDetails = authorized { api.torrentDetails(it, source, infoHash) }

    private suspend fun <T> authorized(block: suspend (ApiAuth) -> T): T {
        val first = auth.apiAuth() ?: throw ApiException.Unauthorized()
        return try {
            block(first)
        } catch (e: ApiException.Http) {
            val rejected = first.bearer
            if (e.status != HTTP_UNAUTHORIZED || rejected == null) throw e
            auth.invalidate(rejected)
            val renewed = auth.apiAuth() ?: throw ApiException.Unauthorized()
            block(renewed)
        }
    }

    private companion object {
        const val HTTP_UNAUTHORIZED = 401
    }
}
