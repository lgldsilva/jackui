package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.ApiAuth
import io.github.lgldsilva.jackui.tv.core.api.CatalogParsers
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import okhttp3.HttpUrl

/** Image URLs for cards, and which image requests may carry the session's bearer. */
object ArtUrls {
    /** `/api/stream/art/:hash` (302 → TMDB, 200 → bytes, 204 → none yet); null without a valid hash. */
    fun torrentArt(
        server: ServerUrl,
        infoHash: String?,
    ): String? {
        val hash = CatalogParsers.normalizeHash(infoHash) ?: return null
        return server.resolve("/api/stream/art/$hash")?.toString()
    }

    /**
     * True only for this server's own `/api/` paths: the bearer must never
     * reach a third-party image host (TMDB posters, redirects).
     */
    fun mayAuthorize(
        auth: ApiAuth,
        url: HttpUrl,
    ): Boolean {
        val origin = auth.server.resolve("/") ?: return false
        val sameOrigin = url.scheme == origin.scheme && url.host == origin.host && url.port == origin.port
        return sameOrigin && url.encodedPath.startsWith(origin.encodedPath.trimEnd('/') + "/api/")
    }
}
