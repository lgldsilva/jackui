package io.github.lgldsilva.jackui.tv.core.watchnext

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

class DeepLinkTargetsTest {
    private val hash = "c".repeat(40)

    @Test
    fun `play links build a restored player request, details links a restored target`() {
        val play = DeepLink.Play(hash, 4, "Movie", 12.0)
        val req = play.playRequest()!!
        assertEquals("magnet:?xt=urn:btih:$hash", req.magnet)
        assertEquals(4, req.fileIndex)
        assertEquals(12.0, req.startSeconds)
        assertTrue(req.restored)
        assertNull(play.detailsTarget())

        val details = DeepLink.Details(hash, "Show", 5.0)
        val target = details.detailsTarget()!!
        assertEquals(hash, target.infoHash)
        assertEquals(5.0, target.resumeSeconds)
        assertTrue(target.restored)
        assertNull(target.preferredFile)
        assertNull(details.playRequest())
    }
}
