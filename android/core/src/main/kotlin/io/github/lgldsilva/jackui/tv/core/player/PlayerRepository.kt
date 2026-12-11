package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.AuthProvider
import io.github.lgldsilva.jackui.tv.core.api.OnlineSubtitle
import io.github.lgldsilva.jackui.tv.core.api.PlayerApi
import io.github.lgldsilva.jackui.tv.core.api.SidecarSubtitle
import io.github.lgldsilva.jackui.tv.core.api.StreamProbe
import io.github.lgldsilva.jackui.tv.core.api.authorized
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl

/** Player calls with the session's credentials (401 → renew once, like the catalog). */
class PlayerRepository(
    private val api: PlayerApi,
    private val auth: AuthProvider,
) {
    /** The signed-in server (media URLs are built against it). */
    suspend fun server(): ServerUrl = auth.apiAuth()?.server ?: throw ApiException.Unauthorized()

    /**
     * The media player got a 401: drop the cached access token so the next
     * request (and the player's data source) renews it from the device key.
     */
    suspend fun dropAccessToken() {
        auth.apiAuth()?.bearer?.let { auth.invalidate(it) }
    }

    suspend fun activate(
        magnet: String,
        infoHash: String,
    ) = auth.authorized { api.activate(it, magnet, infoHash) }

    suspend fun probe(
        infoHash: String,
        fileIndex: Int,
        caps: String,
    ): StreamProbe = auth.authorized { api.probe(it, infoHash, fileIndex, caps) }

    suspend fun sidecars(
        infoHash: String,
        fileIndex: Int,
    ): List<SidecarSubtitle> = auth.authorized { api.sidecars(it, infoHash, fileIndex) }

    suspend fun subtitleText(url: String): String = auth.authorized { api.subtitleText(it, url) }

    suspend fun onlineSubtitles(
        infoHash: String,
        fileIndex: Int,
        languages: String,
    ): List<OnlineSubtitle> = auth.authorized { api.onlineSubtitles(it, infoHash, fileIndex, languages) }

    suspend fun openViewer(
        infoHash: String,
        playbackId: String,
    ) = auth.authorized { api.openViewer(it, infoHash, playbackId) }

    suspend fun closeViewer(
        infoHash: String,
        playbackId: String,
    ) = auth.authorized { api.closeViewer(it, infoHash, playbackId) }

    suspend fun saveProgress(
        infoHash: String,
        fileIndex: Int,
        positionSec: Double,
        durationSec: Double,
    ) = auth.authorized { api.saveProgress(it, infoHash, fileIndex, positionSec, durationSec) }
}
