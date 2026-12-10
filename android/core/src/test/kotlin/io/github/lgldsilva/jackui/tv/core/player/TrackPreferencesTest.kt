package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.catalog.H1
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import io.github.lgldsilva.jackui.tv.core.session.KeyValueStore
import io.github.lgldsilva.jackui.tv.core.session.MemoryKv
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.test.runTest
import java.io.IOException
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNull

class TrackPreferencesTest {
    private val req = PlayRequest(H1.uppercase(), 3, "T", "m", 0.0)

    @Test
    fun `stores per file`() =
        runTest {
            val kv = MemoryKv()
            val p = StoredTrackPreferences(kv)
            assertNull(p.audio(req))
            p.saveAudio(req, "a:2")
            p.saveSubtitle(req, "off")
            assertEquals("a:2", p.audio(req))
            assertEquals("off", p.subtitle(req))
            assertEquals("a:2", kv.map["player.audio.$H1.3"])
            assertNull(p.audio(req.copy(fileIndex = 4)))
        }

    @Test
    fun `read failures mean no preference, cancellation propagates`() =
        runTest {
            var failure: Exception = IOException("disk")
            val broken =
                object : KeyValueStore {
                    override suspend fun get(key: String): String? = throw failure

                    override suspend fun putAll(entries: Map<String, String?>) = Unit
                }
            assertNull(StoredTrackPreferences(broken).subtitle(req))
            failure = CancellationException("gone")
            assertFailsWith<CancellationException> { StoredTrackPreferences(broken).audio(req) }
        }
}
