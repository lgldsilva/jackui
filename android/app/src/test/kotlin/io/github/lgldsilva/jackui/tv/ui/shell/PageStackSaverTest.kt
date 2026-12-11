package io.github.lgldsilva.jackui.tv.ui.shell

import androidx.compose.runtime.saveable.SaverScope
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class PageStackSaverTest {
    private val scope = SaverScope { true }
    private val hash = "0123456789abcdef0123456789abcdef01234567"

    @Test
    fun roundTripsDetailsAndPlayer() {
        val pages =
            listOf(
                Page.Details(DetailsTarget("T", "magnet:?xt=urn:btih:$hash", hash, 10L, 3, 1, 42.0, true)),
                Page.Player(PlayRequest(hash, 1, "T", "magnet:?xt=urn:btih:$hash", 42.0)),
            )
        val saved = with(PageStackSaver) { scope.save(pages) }!!
        val restored = PageStackSaver.restore(saved)!!
        assertEquals((pages[0] as Page.Details).target.copy(restored = true), (restored[0] as Page.Details).target)
        // A restored player knows Details did not activate the torrent this time.
        assertEquals((pages[1] as Page.Player).request.copy(restored = true), (restored[1] as Page.Player).request)
    }

    @Test
    fun neverPersistsIndexerUrlsOrTrackerPasskeys() {
        val passkey = "magnet:?xt=urn:btih:$hash&tr=https%3A%2F%2Ftracker.example%2Fsecretpasskey%2Fannounce"
        val pages =
            listOf(
                Page.Details(DetailsTarget("U", "http://jackett/dl/1?apikey=secret", null)),
                Page.Details(DetailsTarget("T", "http://jackett/dl/2?apikey=secret", hash)),
                Page.Player(PlayRequest(hash, 1, "T", passkey, 0.0)),
            )
        val saved = with(PageStackSaver) { scope.save(pages) }!!
        assertFalse(saved.toString().contains("secret"))
        val restored = PageStackSaver.restore(saved)!!
        assertEquals(2, restored.size)
        assertEquals("magnet:?xt=urn:btih:$hash", (restored[0] as Page.Details).target.source)
        assertEquals("magnet:?xt=urn:btih:$hash", (restored[1] as Page.Player).request.magnet)
    }

    @Test
    fun dropsEntriesFromAnotherLayout() {
        val junk = arrayListOf(arrayListOf<Any?>("x"), arrayListOf<Any?>("d", 1), arrayListOf<Any?>())
        assertTrue(PageStackSaver.restore(junk)!!.isEmpty())
    }
}
