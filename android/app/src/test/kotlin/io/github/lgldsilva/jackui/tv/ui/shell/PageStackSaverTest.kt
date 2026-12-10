package io.github.lgldsilva.jackui.tv.ui.shell

import androidx.compose.runtime.saveable.SaverScope
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import org.junit.Assert.assertEquals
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
                Page.Details(DetailsTarget("U", "http://jackett/dl/1", null)),
                Page.Player(PlayRequest(hash, 1, "T", "magnet:?xt=urn:btih:$hash", 42.0)),
            )
        val saved = with(PageStackSaver) { scope.save(pages) }!!
        assertEquals(pages, PageStackSaver.restore(saved))
    }

    @Test
    fun dropsEntriesFromAnotherLayout() {
        val junk = arrayListOf(arrayListOf<Any?>("x"), arrayListOf<Any?>("d", 1), arrayListOf<Any?>())
        assertTrue(PageStackSaver.restore(junk)!!.isEmpty())
    }
}
