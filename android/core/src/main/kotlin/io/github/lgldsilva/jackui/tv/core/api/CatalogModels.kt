package io.github.lgldsilva.jackui.tv.core.api

import io.github.lgldsilva.jackui.tv.core.server.ServerUrl

/** Where and how to call an authenticated endpoint: [bearer] is null on servers running without auth. */
data class ApiAuth(
    val server: ServerUrl,
    val bearer: String?,
) {
    override fun toString(): String = "ApiAuth(server=${server.value}, bearer=${if (bearer == null) "none" else "***"})"
}

/** Release parse the server attaches to every search result (`parser.Quality`, subset). */
data class ReleaseQuality(
    val resolution: String? = null,
    val codec: String? = null,
    val source: String? = null,
    val year: Int? = null,
    val season: Int? = null,
    val episode: Int? = null,
    val hdr: Boolean = false,
)

/** One `/api/search` item (`handlers.searchResult` = `jackett.Result` + enrichments). */
data class SearchResult(
    val title: String,
    val tracker: String,
    val category: String,
    val categoryId: Int,
    val size: Long,
    val seeders: Int,
    val leechers: Int,
    val magnetUri: String?,
    val link: String?,
    /** Lower-case 40-hex, or null when the indexer did not give a valid one. */
    val infoHash: String?,
    val publishDate: String?,
    val cached: Boolean,
    val quality: ReleaseQuality,
    val playable: Boolean,
    /** `video` | `audio` | `other`. */
    val mediaKind: String,
    val isFavorited: Boolean,
    val isDownloaded: Boolean,
) {
    /** What `/api/stream/add` takes, like the web's `pickTorrentSource`: magnet first, then the indexer link. */
    val source: String? get() = magnetUri ?: link
}

/** One `/api/library` row (`library.Entry`): a title the user played, with resume position. */
data class LibraryEntry(
    val id: Int,
    val infoHash: String,
    val magnet: String,
    val name: String,
    val primaryFileIndex: Int,
    /** -1 = never tracked. */
    val lastFileIndex: Int,
    val totalSize: Long,
    val resumeSeconds: Double,
    val durationSeconds: Double,
    val kind: String,
    val watched: Boolean,
    val lastPlayedAt: String?,
)

/** One `/api/tmdb/trending` item (`tmdb.Match`). */
data class TrendingTitle(
    val tmdbId: Int,
    val title: String,
    val originalTitle: String?,
    val year: Int,
    /** Absolute http(s) poster URL (TMDB CDN), or null. */
    val posterUrl: String?,
    val overview: String,
    val voteAverage: Double,
    /** `movie` | `tv`. */
    val kind: String,
)

/** One `/api/stream/favorites` item (`streamer.Favorite`). */
data class Favorite(
    /**
     * The key `DELETE /api/stream/favorite/:name` removes by — kept byte-for-byte
     * as the server sent it (it is also the on-disk cache path the favorite shields).
     */
    val name: String,
    val infoHash: String?,
    val magnet: String?,
    val favoritedAt: String?,
    val totalSize: Long,
    val seeders: Int?,
) {
    /** [name] cleaned for display (control / bidi characters removed). */
    val displayName: String get() = CatalogParsers.clean(name) ?: name
}

/** One file of a torrent (`streamer.FileInfo`). */
data class TorrentFile(
    val index: Int,
    val path: String,
    val size: Long,
    val isVideo: Boolean,
    /** 0..1 of the file already on the server's disk. */
    val progress: Double,
)

/** `/api/stream/add` / `/api/stream/info/:hash` answer (`streamer.TorrentInfo`, subset). */
data class TorrentDetails(
    val infoHash: String,
    /** Raw torrent name (the favorite key / cache path); show [displayName]. */
    val name: String,
    val totalSize: Long,
    val files: List<TorrentFile>,
    val peers: Int,
    val seeders: Int,
    /** The server's suggested video file. */
    val primaryFile: Int,
) {
    val displayName: String get() = CatalogParsers.clean(name) ?: name
}
