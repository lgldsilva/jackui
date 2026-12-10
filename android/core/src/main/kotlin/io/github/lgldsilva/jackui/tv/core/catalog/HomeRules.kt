package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.LibraryEntry
import io.github.lgldsilva.jackui.tv.core.api.TrendingTitle

/** Pure Home rules, ported from the web (`web/src/lib/homeHub.ts`, `DiscoverPage.tsx`). */
object HomeRules {
    /** The web Home asks for 40 library rows and keeps the unfinished ones. */
    const val LIBRARY_FETCH_LIMIT = 40
    const val CONTINUE_LIMIT = 16
    const val TRENDING_LIMIT = 20
    const val FAVORITES_LIMIT = 30
    private const val FINISHED_RATIO = 0.95

    /** Started but not finished (< 95 %); without a known duration, any resume position counts. */
    fun isUnfinished(e: LibraryEntry): Boolean {
        if (e.durationSeconds <= 0) return e.resumeSeconds > 0
        val ratio = e.resumeSeconds / e.durationSeconds
        return ratio > 0 && ratio < FINISHED_RATIO
    }

    /** Unfinished titles, most recent first (the server already sorts by last play). */
    fun pickContinueWatching(
        entries: List<LibraryEntry>,
        limit: Int = CONTINUE_LIMIT,
    ): List<LibraryEntry> = entries.filter(::isUnfinished).take(limit)

    /** 0..1 for a progress bar; null without a known duration. */
    fun progress(e: LibraryEntry): Float? {
        if (e.durationSeconds <= 0) return null
        return (e.resumeSeconds / e.durationSeconds).coerceIn(0.0, 1.0).toFloat()
    }

    /**
     * Which file Continue Watching plays (web `homePlayFileIndex`): the last
     * watched file wins, including 0; else a strictly-positive primary (0 is
     * the column default); else null = let the server pick.
     */
    fun playFileIndex(e: LibraryEntry): Int? =
        when {
            e.lastFileIndex >= 0 -> e.lastFileIndex
            e.primaryFileIndex > 0 -> e.primaryFileIndex
            else -> null
        }

    /** The search a trending poster seeds (web `searchQuery`): original title (releases use it) + year. */
    fun searchQuery(t: TrendingTitle): String {
        val name = t.originalTitle?.trim()?.ifEmpty { null } ?: t.title
        return if (t.year > 0) "$name ${t.year}" else name
    }
}
