package io.github.lgldsilva.jackui.tv.ui.shell

import android.content.Intent
import android.net.Uri
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import io.github.lgldsilva.jackui.tv.core.watchnext.DeepLink
import io.github.lgldsilva.jackui.tv.ui.DeepLinkInbox
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config

@RunWith(AndroidJUnit4::class)
@Config(sdk = [35])
class DeepLinksTest {
    private val hash = "b".repeat(40)

    @Test
    fun aLauncherRowOpensOnlyItsPage() {
        assertEquals(
            listOf(Page.Player(PlayRequest(hash, 3, "Movie", "magnet:?xt=urn:btih:$hash", 42.0, restored = true))),
            pagesFor(DeepLink.Play(hash, 3, "Movie", 42.0)),
        )
        assertEquals(
            listOf(Page.Details(DetailsTarget("Show", "magnet:?xt=urn:btih:$hash", hash, resumeSeconds = 7.0, restored = true))),
            pagesFor(DeepLink.Details(hash, "Show", 7.0)),
        )
    }

    @Test
    fun theInboxKeepsTheLatestViewLinkUntilTaken() {
        val inbox = DeepLinkInbox()
        inbox.offer(null)
        inbox.offer(Intent(Intent.ACTION_MAIN, Uri.parse("jackui://play?x")))
        inbox.offer(Intent(Intent.ACTION_VIEW))
        assertNull(inbox.pending.value)
        inbox.offer(Intent(Intent.ACTION_VIEW, Uri.parse("jackui://play?a")))
        inbox.offer(Intent(Intent.ACTION_VIEW, Uri.parse("jackui://play?b")))
        assertEquals("jackui://play?b", inbox.pending.value)
        inbox.take("jackui://play?a") // stale: the newer link stays
        assertEquals("jackui://play?b", inbox.pending.value)
        inbox.take("jackui://play?b")
        assertNull(inbox.pending.value)
    }
}
