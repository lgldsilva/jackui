package io.github.lgldsilva.jackui.tv.ui.shell

import androidx.compose.runtime.saveable.Saver
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest

/** Full-screen pages stacked above the tabs (Back pops them). */
sealed interface Page {
    data class Details(
        val target: DetailsTarget,
    ) : Page

    data class Player(
        val request: PlayRequest,
    ) : Page
}

/**
 * Saves the page stack as plain Bundle values, so Details → Player survives
 * the activity being recreated (process death while the TV sleeps, a config
 * change): the viewer returns to the same page instead of Home. A restored
 * player starts again from the request's resume point.
 */
val PageStackSaver: Saver<List<Page>, ArrayList<ArrayList<Any?>>> =
    Saver(
        save = { pages -> ArrayList(pages.map(::encode)) },
        restore = { saved -> saved.mapNotNull(::decode) },
    )

private const val DETAILS = "d"
private const val PLAYER = "p"

private fun encode(page: Page): ArrayList<Any?> =
    when (page) {
        is Page.Details -> {
            val t = page.target
            arrayListOf(DETAILS, t.title, t.source, t.infoHash, t.size, t.seeders, t.preferredFile, t.resumeSeconds, t.favoriteHint)
        }

        is Page.Player -> {
            val r = page.request
            arrayListOf(PLAYER, r.infoHash, r.fileIndex, r.title, r.magnet, r.startSeconds)
        }
    }

/** Anything that does not match the current layout (older app version) is dropped instead of crashing. */
private fun decode(v: List<Any?>): Page? =
    runCatching {
        when (v.firstOrNull()) {
            DETAILS -> {
                Page.Details(
                    DetailsTarget(
                        title = v[1] as String,
                        source = v[2] as String,
                        infoHash = v[3] as String?,
                        size = v[4] as Long,
                        seeders = v[5] as Int?,
                        preferredFile = v[6] as Int?,
                        resumeSeconds = v[7] as Double,
                        favoriteHint = v[8] as Boolean,
                    ),
                )
            }

            PLAYER -> {
                Page.Player(PlayRequest(v[1] as String, v[2] as Int, v[3] as String, v[4] as String, v[5] as Double))
            }

            else -> {
                null
            }
        }
    }.getOrNull()
