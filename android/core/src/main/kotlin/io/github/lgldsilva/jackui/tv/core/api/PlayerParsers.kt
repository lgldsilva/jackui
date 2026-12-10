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

/** Lenient-per-item parsers for the player endpoints (same rules as [CatalogParsers]). */
object PlayerParsers {
    private const val MAX_TRACKS = 64
    private const val MAX_ONLINE = 100
    private const val MAX_TOKEN = 32
    private val TOKEN = Regex("[a-z0-9_.-]{1,$MAX_TOKEN}")
    private val FILE_ID = Regex("[A-Za-z0-9_-]{1,64}")

    fun probe(body: JsonElement?): StreamProbe {
        val o = body as? JsonObject ?: throw ApiException.Protocol("probe is not a JSON object")
        return StreamProbe(
            audio = tracks(o["audio"]),
            subtitles = tracks(o["subtitles"]),
            durationSec = double(o, "durationSec").coerceAtLeast(0.0),
            videoCodec = token(o, "videoCodec").orEmpty(),
            container = token(o, "container").orEmpty(),
            audioCodec = token(o, "audioCodec").orEmpty(),
            videoWidth = int(o, "videoWidth"),
            videoHeight = int(o, "videoHeight"),
            playMethod = token(o, "playMethod")?.takeIf { it == PLAY_DIRECT || it == PLAY_TRANSCODE },
            reason = CatalogParsers.clean(string(o, "reason")),
        )
    }

    fun sidecars(body: JsonElement?): List<SidecarSubtitle> =
        array(body, MAX_TRACKS) { o ->
            val index = number(o, "index")?.longOrNull?.takeIf { it in 0..Int.MAX_VALUE }?.toInt() ?: return@array null
            val format = token(o, "format") ?: return@array null
            SidecarSubtitle(index, CatalogParsers.clean(string(o, "path")) ?: "", language(o), format)
        }

    /** `/api/subtitles/auto/:hash/:file` → `{results:[…]}`; `/api/subtitles/search` → `[…]`. */
    fun onlineSubtitles(body: JsonElement?): List<OnlineSubtitle> {
        val list = (body as? JsonObject)?.get("results") ?: body
        return array(list, MAX_ONLINE) { o ->
            val id = string(o, "id")?.takeIf { FILE_ID.matches(it) } ?: return@array null
            OnlineSubtitle(
                id = id,
                language = language(o),
                release = CatalogParsers.clean(string(o, "release")),
                downloads = int(o, "downloads"),
                hearingImpaired = bool(o, "hearingImpaired"),
                forced = bool(o, "forced"),
                primaryFormat = token(o, "primaryFormat"),
            )
        }
    }

    private fun tracks(body: JsonElement?): List<MediaTrack> =
        array(body, MAX_TRACKS) { o ->
            val index = number(o, "index")?.longOrNull?.takeIf { it in 0..Int.MAX_VALUE }?.toInt() ?: return@array null
            MediaTrack(
                index = index,
                codec = token(o, "codec").orEmpty(),
                language = language(o),
                title = CatalogParsers.clean(string(o, "title")),
                isDefault = bool(o, "default"),
                forced = bool(o, "forced"),
                channels = int(o, "channels"),
                image = bool(o, "image"),
            )
        }

    private fun <T> array(
        body: JsonElement?,
        max: Int,
        item: (JsonObject) -> T?,
    ): List<T> {
        if (body == null || body is JsonNull) return emptyList()
        val arr = body as? JsonArray ?: throw ApiException.Protocol("expected a JSON array")
        return arr
            .asSequence()
            .mapNotNull { (it as? JsonObject)?.let(item) }
            .take(max)
            .toList()
    }

    private fun string(
        o: JsonObject,
        key: String,
    ): String? = (o[key] as? JsonPrimitive)?.takeIf { it.isString }?.contentOrNull

    /** A short lower-case identifier (codec, container, format); anything else → null. */
    private fun token(
        o: JsonObject,
        key: String,
    ): String? = string(o, key)?.trim()?.lowercase()?.takeIf { TOKEN.matches(it) }

    private fun language(o: JsonObject): String? = string(o, "language")?.trim()?.takeIf { LANG.matches(it) }

    private fun number(
        o: JsonObject,
        key: String,
    ): JsonPrimitive? = (o[key] as? JsonPrimitive)?.takeIf { !it.isString }

    private fun int(
        o: JsonObject,
        key: String,
    ): Int = number(o, key)?.longOrNull?.takeIf { it in 0..Int.MAX_VALUE }?.toInt() ?: 0

    private fun double(
        o: JsonObject,
        key: String,
    ): Double = number(o, key)?.doubleOrNull?.takeIf { it.isFinite() } ?: 0.0

    private fun bool(
        o: JsonObject,
        key: String,
    ): Boolean = number(o, key)?.booleanOrNull ?: false

    private val LANG = Regex("[A-Za-z]{2,3}([-_][A-Za-z0-9]{2,8})?")
    const val PLAY_DIRECT = "direct"
    const val PLAY_TRANSCODE = "transcode"
}
