package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.SidecarSubtitle
import io.github.lgldsilva.jackui.tv.core.api.StreamProbe
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext

/** Everything the controller needs before the first frame. */
internal data class Prepared(
    val urls: PlaybackUrls,
    val device: DeviceCapabilities,
    val probe: StreamProbe,
    val sidecars: List<SidecarSubtitle>,
)

/**
 * Before playing: read the TV's caps (off Main), make sure the torrent is
 * active on the server, then probe with the caps (transient errors retried
 * with backoff) while listing the sidecar subtitles (best effort).
 */
internal class PlaybackPreparer(
    private val repo: PlayerRepository,
    private val caps: DeviceCapabilitiesProvider,
    private val config: PlayerConfig,
    private val capsDispatcher: CoroutineDispatcher,
) {
    suspend fun load(request: PlayRequest): Prepared {
        val urls = PlaybackUrls(repo.server(), request.infoHash, request.fileIndex)
        val device = withContext(capsDispatcher) { caps.capabilities() }
        // Re-activates a torrent the server dropped (e.g. a page restored after process death).
        bestEffort { repo.activate(request.magnet, request.infoHash) }
        return coroutineScope {
            val sidecars = async { sidecars(request) }
            Prepared(urls, device, probe(request, device.query()), sidecars.await())
        }
    }

    private suspend fun sidecars(request: PlayRequest): List<SidecarSubtitle> =
        bestEffort { repo.sidecars(request.infoHash, request.fileIndex) } ?: emptyList()

    /** Optional steps: their failure must not stop playback (the probe reports the real problem). */
    @Suppress("TooGenericExceptionCaught")
    private suspend fun <T> bestEffort(block: suspend () -> T): T? =
        try {
            block()
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            null
        }

    private suspend fun probe(
        request: PlayRequest,
        capsQuery: String,
    ): StreamProbe {
        var attemptNo = 1
        while (true) {
            try {
                return repo.probe(request.infoHash, request.fileIndex, capsQuery)
            } catch (e: ApiException) {
                if (!e.transient || attemptNo >= config.probeAttempts) throw e
                delay(config.retryDelayMs * attemptNo)
                attemptNo++
            }
        }
    }
}
