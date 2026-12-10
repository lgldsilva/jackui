package io.github.lgldsilva.jackui.tv.core.api

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.longOrNull

/**
 * Decoding of the catalog endpoints. Field names follow the Go structs' json
 * tags (camelCase). Lists are lenient per item — one malformed row is dropped,
 * not the whole rail — but the envelope is strict: a non-array where the
 * contract says array is [ApiException.Protocol].
 */
internal object CatalogParsers {
    private val HEX40 = Regex("^[0-9a-f]{40}$")

    /** Upper bound on items kept from any list (a TV never needs more; caps memory). */
    const val MAX_ITEMS = 500
    private const val MAX_TEXT = 4096
    private val BIDI_A = '\u202A'..'\u202E'
    private val BIDI_B = '\u2066'..'\u2069'

    fun searchResults(body: JsonElement?): List<SearchResult> = list(body, ::searchResult)

    fun libraryEntries(body: JsonElement?): List<LibraryEntry> = list(body, ::libraryEntry)

    fun trending(body: JsonElement?): List<TrendingTitle> = list(body, ::trendingTitle)

    fun favorites(body: JsonElement?): List<Favorite> = list(body, ::favorite)

    fun torrentDetails(body: JsonElement?): TorrentDetails {
        val o = body as? JsonObject ?: throw ApiException.Protocol("torrent info is not an object")
        val hash = hash(o, "infoHash") ?: throw ApiException.Protocol("torrent info without a valid infoHash")
        val files = (o["files"] as? JsonArray).orEmpty().mapNotNull { (it as? JsonObject)?.let(::torrentFile) }
        return TorrentDetails(
            infoHash = hash,
            name = raw(o, "name") ?: hash,
            totalSize = long(o, "totalSize"),
            files = files,
            peers = int(o, "peers"),
            seeders = int(o, "seeders"),
            primaryFile = int(o, "primaryFile"),
        )
    }

    /** A valid info hash, normalized to lower-case 40-hex; anything else is null. */
    fun normalizeHash(raw: String?): String? = raw?.trim()?.lowercase()?.takeIf { HEX40.matches(it) }

    private fun <T> list(
        body: JsonElement?,
        item: (JsonObject) -> T?,
    ): List<T> {
        // Go encodes a nil slice as `null`; treat it (and an empty body) as an empty list.
        if (body == null || body is JsonNull) return emptyList()
        val arr = body as? JsonArray ?: throw ApiException.Protocol("expected a JSON array")
        return arr
            .asSequence()
            .mapNotNull { (it as? JsonObject)?.let(item) }
            .take(MAX_ITEMS)
            .toList()
    }

    private fun searchResult(o: JsonObject): SearchResult? {
        val title = text(o, "title") ?: return null
        val magnet = text(o, "magnetUri")
        val link = text(o, "link")
        if (magnet == null && link == null) return null
        return SearchResult(
            title = title,
            tracker = text(o, "tracker").orEmpty(),
            category = text(o, "category").orEmpty(),
            categoryId = int(o, "categoryId"),
            size = long(o, "size"),
            seeders = int(o, "seeders"),
            leechers = int(o, "leechers"),
            magnetUri = magnet,
            link = link,
            infoHash = hash(o, "infoHash"),
            publishDate = text(o, "publishDate"),
            cached = bool(o, "cached"),
            quality = (o["quality"] as? JsonObject)?.let(::quality) ?: ReleaseQuality(),
            playable = bool(o, "playable"),
            mediaKind = text(o, "mediaKind") ?: "other",
            isFavorited = bool(o, "isFavorited"),
            isDownloaded = bool(o, "isDownloaded"),
        )
    }

    private fun quality(o: JsonObject): ReleaseQuality =
        ReleaseQuality(
            resolution = text(o, "resolution"),
            codec = text(o, "codec"),
            source = text(o, "source"),
            year = positive(o, "year"),
            season = positive(o, "season"),
            episode = positive(o, "episode"),
            hdr = bool(o, "hdr"),
        )

    private fun libraryEntry(o: JsonObject): LibraryEntry? {
        val hash = hash(o, "infoHash") ?: return null
        return LibraryEntry(
            id = int(o, "id"),
            infoHash = hash,
            magnet = text(o, "magnet").orEmpty(),
            name = text(o, "name") ?: hash,
            primaryFileIndex = int(o, "primaryFileIndex"),
            lastFileIndex = intOr(o, "lastFileIndex", -1),
            totalSize = long(o, "totalSize"),
            resumeSeconds = double(o, "resumeSeconds"),
            durationSeconds = double(o, "durationSeconds"),
            kind = text(o, "kind").orEmpty(),
            watched = bool(o, "watched"),
            lastPlayedAt = text(o, "lastPlayedAt"),
        )
    }

    private fun trendingTitle(o: JsonObject): TrendingTitle? {
        val title = text(o, "title") ?: return null
        return TrendingTitle(
            tmdbId = int(o, "tmdbId"),
            title = title,
            originalTitle = text(o, "originalTitle"),
            year = int(o, "year"),
            posterUrl = text(o, "posterUrl")?.takeIf(::isHttpUrl),
            overview = text(o, "overview").orEmpty(),
            voteAverage = double(o, "voteAverage"),
            kind = text(o, "kind").orEmpty(),
        )
    }

    private fun favorite(o: JsonObject): Favorite? {
        val name = raw(o, "name") ?: return null
        return Favorite(
            name = name,
            infoHash = hash(o, "infoHash"),
            magnet = text(o, "magnet"),
            favoritedAt = text(o, "favoritedAt"),
            totalSize = long(o, "totalSize"),
            seeders = (o["seeders"] as? JsonPrimitive)?.takeIf { !it.isString }?.longOrNull?.toInt(),
        )
    }

    private fun torrentFile(o: JsonObject): TorrentFile? {
        val index = (o["index"] as? JsonPrimitive)?.takeIf { !it.isString }?.longOrNull ?: return null
        if (index !in 0..Int.MAX_VALUE) return null
        return TorrentFile(
            index = index.toInt(),
            path = text(o, "path") ?: return null,
            size = long(o, "size"),
            isVideo = bool(o, "isVideo"),
            progress = double(o, "progress").coerceIn(0.0, 1.0),
        )
    }

    private fun isHttpUrl(s: String): Boolean = s.startsWith("https://") || s.startsWith("http://")

    private fun hash(
        o: JsonObject,
        key: String,
    ): String? = normalizeHash(text(o, key))

    /** Non-blank string, bounded, stripped of control and bidi-override characters (titles come from third-party indexers). */
    private fun text(
        o: JsonObject,
        key: String,
    ): String? = clean((o[key] as? JsonPrimitive)?.takeIf { it.isString }?.contentOrNull)

    /** Identifiers echoed back to the server (favorite names): unmodified, only bounded and non-blank. */
    private fun raw(
        o: JsonObject,
        key: String,
    ): String? =
        (o[key] as? JsonPrimitive)
            ?.takeIf { it.isString }
            ?.contentOrNull
            ?.takeIf { it.isNotBlank() && it.length <= MAX_TEXT }

    fun clean(value: String?): String? =
        value
            ?.filterNot { it.isISOControl() || it in BIDI_A || it in BIDI_B }
            ?.trim()
            ?.take(MAX_TEXT)
            ?.ifEmpty { null }

    private fun number(
        o: JsonObject,
        key: String,
    ): JsonPrimitive? = (o[key] as? JsonPrimitive)?.takeIf { !it.isString }

    private fun long(
        o: JsonObject,
        key: String,
    ): Long = number(o, key)?.longOrNull?.coerceAtLeast(0) ?: 0

    private fun int(
        o: JsonObject,
        key: String,
    ): Int = intOr(o, key, 0)

    private fun intOr(
        o: JsonObject,
        key: String,
        default: Int,
    ): Int = number(o, key)?.longOrNull?.takeIf { it in Int.MIN_VALUE..Int.MAX_VALUE }?.toInt() ?: default

    private fun positive(
        o: JsonObject,
        key: String,
    ): Int? = int(o, key).takeIf { it > 0 }

    private fun double(
        o: JsonObject,
        key: String,
    ): Double = number(o, key)?.doubleOrNull?.takeIf { it.isFinite() } ?: 0.0

    private fun bool(
        o: JsonObject,
        key: String,
    ): Boolean = number(o, key)?.booleanOrNull ?: false
}
