package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import io.github.lgldsilva.jackui.tv.core.session.KeyValueStore
import kotlinx.coroutines.CancellationException
import java.security.SecureRandom

/** The audio / subtitle the viewer picked for a file (the web keeps the same per-file choice in localStorage). */
interface TrackPreferences {
    suspend fun audio(request: PlayRequest): String?

    suspend fun subtitle(request: PlayRequest): String?

    suspend fun saveAudio(
        request: PlayRequest,
        id: String,
    )

    suspend fun saveSubtitle(
        request: PlayRequest,
        id: String,
    )
}

/** [TrackPreferences] over the app's key/value store; a storage failure reads as "no preference". */
class StoredTrackPreferences(
    private val store: KeyValueStore,
) : TrackPreferences {
    override suspend fun audio(request: PlayRequest): String? = read(key("audio", request))

    override suspend fun subtitle(request: PlayRequest): String? = read(key("sub", request))

    override suspend fun saveAudio(
        request: PlayRequest,
        id: String,
    ) = store.putAll(mapOf(key("audio", request) to id))

    override suspend fun saveSubtitle(
        request: PlayRequest,
        id: String,
    ) = store.putAll(mapOf(key("sub", request) to id))

    @Suppress("TooGenericExceptionCaught") // DataStore/IO failures must not block playback
    private suspend fun read(key: String): String? =
        try {
            store.get(key)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            null
        }

    private fun key(
        kind: String,
        r: PlayRequest,
    ) = "player.$kind.${r.infoHash.lowercase()}.${r.fileIndex}"
}

/** Random `?playback=` ids (32 hex chars, inside the server's `[A-Za-z0-9_-]{1,64}`). */
object PlaybackIdGenerator {
    private const val BYTES = 16
    private val random = SecureRandom()

    fun next(): String {
        val b = ByteArray(BYTES).also(random::nextBytes)
        return b.joinToString("") { "%02x".format(it) }
    }
}
