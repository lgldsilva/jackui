package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.api.CatalogParsers
import io.github.lgldsilva.jackui.tv.core.api.PlaybackIds
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl

/**
 * Media URLs on the JackUI server. None of them carries a token: the player's
 * HTTP stack adds `Authorization: Bearer` per request, and only to this
 * server's `/api/` paths ([io.github.lgldsilva.jackui.tv.core.catalog.OwnApiBearerInterceptor]),
 * so no credential lands in URLs, HLS child playlists or server access logs.
 */
class PlaybackUrls(
    private val server: ServerUrl,
    infoHash: String,
    private val fileIndex: Int,
) {
    private val hash: String = requireNotNull(CatalogParsers.normalizeHash(infoHash)) { "invalid info hash" }

    init {
        require(fileIndex >= 0) { "file index must be >= 0" }
    }

    /** Original bytes with Range (`StreamFile`). */
    fun direct(): String = resolve("/api/stream/$hash/$fileIndex")

    /**
     * HLS master. [audioTrack] (absolute stream index, ≥ 0) picks the audio muxed into the
     * variants on servers without audio renditions; [playbackId] isolates this
     * player's encoder from other viewers seeking the same file.
     */
    fun hls(
        audioTrack: Int?,
        playbackId: String,
    ): String {
        val q = mutableListOf<String>()
        if (audioTrack != null && audioTrack >= 0) q += "audio=$audioTrack"
        q += "playback=${PlaybackIds.require(playbackId)}"
        return resolve("/api/stream/hls/$hash/$fileIndex/index.m3u8?${q.joinToString("&")}")
    }

    /** Embedded text subtitle extracted to WebVTT. */
    fun embeddedSubtitle(track: Int): String = resolve("/api/stream/subtrack/$hash/$fileIndex/$track")

    /** Sidecar file read as WebVTT (srt/vtt) or raw text (ass/ssa). */
    fun sidecar(torrentFileIndex: Int): String = resolve("/api/stream/sidecar/$hash/$torrentFileIndex")

    /** OpenSubtitles file served as WebVTT. */
    fun online(fileId: String): String {
        require(ONLINE_ID.matches(fileId)) { "invalid subtitle id" }
        return resolve("/api/subtitles/download/$fileId")
    }

    private companion object {
        val ONLINE_ID = Regex("[A-Za-z0-9_-]{1,64}")
    }

    private fun resolve(path: String): String = requireNotNull(server.resolve(path)) { "bad media path" }.toString()
}
