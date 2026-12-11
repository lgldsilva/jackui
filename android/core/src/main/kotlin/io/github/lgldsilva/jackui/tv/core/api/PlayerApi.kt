package io.github.lgldsilva.jackui.tv.core.api

import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import okhttp3.Call
import okhttp3.Callback
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import java.io.IOException
import java.time.Duration
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/** Endpoints the player needs; the media itself is fetched by the player's data source. */
interface PlayerApi {
    /**
     * `POST /api/stream/add` `{magnet, infoHash}` — makes sure the torrent is active on
     * the server (a Player page restored after process death never went through
     * Details); cheap when it already is.
     */
    suspend fun activate(
        auth: ApiAuth,
        magnet: String,
        infoHash: String,
    )

    /** `GET /api/stream/probe/:hash/:file?caps=` — ffprobe + the caps-aware play decision. */
    suspend fun probe(
        auth: ApiAuth,
        infoHash: String,
        fileIndex: Int,
        caps: String,
    ): StreamProbe

    /** `GET /api/stream/sidecars/:hash/:file` — subtitle files next to the video. */
    suspend fun sidecars(
        auth: ApiAuth,
        infoHash: String,
        fileIndex: Int,
    ): List<SidecarSubtitle>

    /**
     * The text of a subtitle URL built by [io.github.lgldsilva.jackui.tv.core.player.PlaybackUrls]
     * (this server's `/api/` only). Embedded-track extraction answers only once
     * ffmpeg has read the whole file, so this waits up to 6 minutes.
     */
    suspend fun subtitleText(
        auth: ApiAuth,
        url: String,
    ): String

    /** `GET /api/subtitles/auto/:hash/:file?langs=` — OpenSubtitles by file hash, then title. */
    suspend fun onlineSubtitles(
        auth: ApiAuth,
        infoHash: String,
        fileIndex: Int,
        languages: String,
    ): List<OnlineSubtitle>

    /** `POST /api/stream/:hash/viewer?playback=` — keeps the torrent alive while this player is open. */
    suspend fun openViewer(
        auth: ApiAuth,
        infoHash: String,
        playbackId: String,
    )

    /** `DELETE /api/stream/:hash/viewer?playback=` — releases THIS player's lease (owner-keyed, #197). */
    suspend fun closeViewer(
        auth: ApiAuth,
        infoHash: String,
        playbackId: String,
    )

    /** `PUT /api/library/progress` `{infoHash, fileIndex, position, duration}` — watched at ≥ 90 %. */
    suspend fun saveProgress(
        auth: ApiAuth,
        infoHash: String,
        fileIndex: Int,
        positionSec: Double,
        durationSec: Double,
    )
}

/** OkHttp implementation of [PlayerApi] (no redirects, bounded bodies). */
class PlayerClient(
    client: OkHttpClient = defaultApiClient(),
) : PlayerApi {
    private val calls = AuthedCalls(client)

    override suspend fun activate(
        auth: ApiAuth,
        magnet: String,
        infoHash: String,
    ) {
        require(magnet.isNotBlank()) { "torrent source required" }
        calls.post(auth, "/api/stream/add", mapOf("magnet" to magnet, "infoHash" to hash(infoHash)), calls.slow)
    }

    override suspend fun probe(
        auth: ApiAuth,
        infoHash: String,
        fileIndex: Int,
        caps: String,
    ): StreamProbe {
        val res =
            calls.get(auth, filePath("/api/stream/probe", infoHash, fileIndex), calls.slow) { url ->
                if (caps.isNotBlank()) url.addQueryParameter("caps", caps)
            }
        return PlayerParsers.probe(res.element)
    }

    override suspend fun sidecars(
        auth: ApiAuth,
        infoHash: String,
        fileIndex: Int,
    ): List<SidecarSubtitle> = PlayerParsers.sidecars(calls.get(auth, filePath("/api/stream/sidecars", infoHash, fileIndex)).element)

    private val subtitleClient: OkHttpClient by lazy {
        client
            .newBuilder()
            .readTimeout(SUBTITLE_READ)
            .callTimeout(SUBTITLE_CALL)
            .build()
    }

    override suspend fun subtitleText(
        auth: ApiAuth,
        url: String,
    ): String {
        val target = requireNotNull(url.toHttpUrlOrNull()) { "bad subtitle URL" }
        val origin = calls.base(auth, "/").build()
        require(
            target.scheme == origin.scheme && target.host == origin.host && target.port == origin.port &&
                target.encodedPath.startsWith("/api/"),
        ) { "subtitle URL outside this server" }
        val builder = Request.Builder().url(target).get()
        auth.bearer?.let {
            require(it.all { c -> c in '!'..'~' }) { "access token must be header-safe" }
            builder.header("Authorization", "Bearer $it")
        }
        return subtitleClient.awaitText(builder.build(), MAX_SUBTITLE_BYTES)
    }

    override suspend fun onlineSubtitles(
        auth: ApiAuth,
        infoHash: String,
        fileIndex: Int,
        languages: String,
    ): List<OnlineSubtitle> {
        val res =
            calls.get(auth, filePath("/api/subtitles/auto", infoHash, fileIndex), calls.slow) { url ->
                if (languages.isNotBlank()) url.addQueryParameter("langs", languages)
            }
        return PlayerParsers.onlineSubtitles(res.element)
    }

    override suspend fun openViewer(
        auth: ApiAuth,
        infoHash: String,
        playbackId: String,
    ) {
        calls.send(auth, viewerPath(infoHash), "POST", null) { it.addQueryParameter("playback", PlaybackIds.require(playbackId)) }
    }

    override suspend fun closeViewer(
        auth: ApiAuth,
        infoHash: String,
        playbackId: String,
    ) {
        val url =
            calls
                .base(auth, viewerPath(infoHash))
                .addQueryParameter("playback", PlaybackIds.require(playbackId))
                .build()
        calls.delete(auth, url)
    }

    override suspend fun saveProgress(
        auth: ApiAuth,
        infoHash: String,
        fileIndex: Int,
        positionSec: Double,
        durationSec: Double,
    ) {
        require(positionSec.isFinite() && durationSec.isFinite()) { "position and duration must be finite" }
        val body =
            JsonObject(
                mapOf(
                    "infoHash" to JsonPrimitive(hash(infoHash)),
                    "fileIndex" to JsonPrimitive(fileIndex),
                    "position" to JsonPrimitive(positionSec.coerceAtLeast(0.0)),
                    "duration" to JsonPrimitive(durationSec.coerceAtLeast(0.0)),
                ),
            )
        calls.send(auth, "/api/library/progress", "PUT", body)
    }

    private fun viewerPath(infoHash: String) = "/api/stream/${hash(infoHash)}/viewer"

    private fun filePath(
        prefix: String,
        infoHash: String,
        fileIndex: Int,
    ): String {
        require(fileIndex >= 0) { "file index must be >= 0" }
        return "$prefix/${hash(infoHash)}/$fileIndex"
    }

    private fun hash(infoHash: String): String = requireNotNull(CatalogParsers.normalizeHash(infoHash)) { "invalid info hash" }
}

/** Client playback ids (`?playback=`): the server drops anything outside `[A-Za-z0-9_-]{1,64}` silently. */
object PlaybackIds {
    private val VALID = Regex("[A-Za-z0-9_-]{1,64}")

    fun isValid(id: String): Boolean = VALID.matches(id)

    fun require(id: String): String {
        require(isValid(id)) { "invalid playback id" }
        return id
    }
}

private val SUBTITLE_READ: Duration = Duration.ofMinutes(6)
private val SUBTITLE_CALL: Duration = Duration.ofMinutes(6).plusSeconds(30)
private const val MAX_SUBTITLE_BYTES = 8L shl 20

/** A text body (UTF-8, at most [maxBytes]); non-2xx → [ApiException.Http]. */
internal suspend fun OkHttpClient.awaitText(
    request: Request,
    maxBytes: Long,
): String =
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
                    val result = runCatching { response.use { readText(it, maxBytes) } }
                    result.fold({ cont.resume(it) }, { cont.resumeWithException(if (it is IOException) mapIoException(it) else it) })
                }
            },
        )
    }

private fun readText(
    response: Response,
    maxBytes: Long,
): String {
    if (!response.isSuccessful) throw ApiException.Http(response.code, null, null)
    val source = response.body.source()
    if (source.request(maxBytes + 1)) throw ApiException.Protocol("subtitle larger than $maxBytes bytes")
    return source.buffer.readUtf8()
}
