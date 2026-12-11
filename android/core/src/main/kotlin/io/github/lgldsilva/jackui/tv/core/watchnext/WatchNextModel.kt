package io.github.lgldsilva.jackui.tv.core.watchnext

/**
 * One "Continue Watching" entry for the Android TV launcher's Watch Next row.
 * [key] (the lower-case info-hash) identifies it: one row per title, like the
 * app's own Continue Watching rail.
 */
data class WatchNextItem(
    val key: String,
    val title: String,
    /** File the deep link plays; null = open Details (the server picks the file). */
    val fileIndex: Int?,
    val positionMs: Long,
    val durationMs: Long,
    /** Wall-clock epoch ms of the last play (launcher orders by it). */
    val lastEngagementMs: Long,
    /** `jackui://…` deep link back into the app (see [WatchNextLinks]); it also carries [fileIndex]. */
    val link: String,
) {
    /**
     * Equal as far as the launcher row goes. The provider keeps no file
     * index of its own (the [link] carries it), so a row read back from it is
     * compared without [fileIndex].
     */
    fun samePublished(other: WatchNextItem): Boolean = copy(fileIndex = other.fileIndex) == other
}

/** A row this app already published, as the provider returns it. */
data class PublishedProgram(
    val id: Long,
    val item: WatchNextItem,
)

/** Launcher-side storage (TvProvider's `watch_next_program` table on device). */
interface WatchNextStore {
    /** This app's rows (the provider never returns other apps' rows). */
    suspend fun published(): List<PublishedProgram>

    suspend fun insert(item: WatchNextItem)

    suspend fun update(
        id: Long,
        item: WatchNextItem,
    )

    suspend fun delete(id: Long)

    /** Every row of this app, readable or not (profile change / sign-out). */
    suspend fun deleteAll()
}

/**
 * The device has no usable Watch Next (no TvProvider, e.g. a phone or an
 * emulator image without it, or the provider refused us): stop trying.
 */
class WatchNextUnavailableException(
    message: String,
    cause: Throwable? = null,
) : Exception(message, cause)

/** One change to apply to the launcher. */
sealed interface WatchNextOp {
    data class Insert(
        val item: WatchNextItem,
    ) : WatchNextOp

    data class Update(
        val id: Long,
        val item: WatchNextItem,
    ) : WatchNextOp

    data class Delete(
        val id: Long,
    ) : WatchNextOp
}
