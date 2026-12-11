package io.github.lgldsilva.jackui.tv.platform

import android.content.ContentResolver
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.database.Cursor
import android.media.tv.TvContract
import android.media.tv.TvContract.WatchNextPrograms
import android.net.Uri
import android.provider.BaseColumns
import androidx.core.net.toUri
import io.github.lgldsilva.jackui.tv.MainActivity
import io.github.lgldsilva.jackui.tv.core.watchnext.PublishedProgram
import io.github.lgldsilva.jackui.tv.core.watchnext.WatchNextItem
import io.github.lgldsilva.jackui.tv.core.watchnext.WatchNextStore
import io.github.lgldsilva.jackui.tv.core.watchnext.WatchNextUnavailableException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.net.URISyntaxException

/**
 * [WatchNextStore] over the TvProvider's native contract
 * (`android.media.tv.TvContract.WatchNextPrograms`, API 26 = our minSdk).
 * Apps may write their own Watch Next rows without a permission; the provider
 * only ever returns this app's rows. A device without the provider (phones,
 * some emulator images) answers a null cursor / "unknown URL": that, and a
 * refused write ([SecurityException]), become [WatchNextUnavailableException].
 *
 * Each row opens MainActivity EXPLICITLY (an `intent:` URI with the component),
 * with the `jackui://` link as data; there is no `jackui` intent filter, so
 * browsers cannot start it, and the link's secret (see `WatchNextLinks`) keeps
 * other apps from forging one.
 */
class TvProviderWatchNextStore(
    private val context: Context,
    private val io: CoroutineDispatcher = Dispatchers.IO,
) : WatchNextStore {
    private val resolver: ContentResolver get() = context.contentResolver

    override suspend fun published(): List<PublishedProgram> =
        provider(probe = true) {
            val cursor =
                resolver.query(WatchNextPrograms.CONTENT_URI, PROJECTION, null, null, null)
                    ?: throw WatchNextUnavailableException("no TvProvider")
            cursor.use { c -> buildList { while (c.moveToNext()) rowOrNull(c)?.let(::add) } }
        }

    override suspend fun insert(item: WatchNextItem) {
        provider {
            checkNotNull(resolver.insert(WatchNextPrograms.CONTENT_URI, values(item))) { "insert refused" }
        }
    }

    override suspend fun update(
        id: Long,
        item: WatchNextItem,
    ) {
        provider { resolver.update(TvContract.buildWatchNextProgramUri(id), values(item), null, null) }
    }

    override suspend fun delete(id: Long) {
        provider { resolver.delete(TvContract.buildWatchNextProgramUri(id), null, null) }
    }

    /** The provider limits a non-system app's delete to its own rows, unreadable ones included. */
    override suspend fun deleteAll() {
        provider(probe = true) { resolver.delete(WatchNextPrograms.CONTENT_URI, null, null) }
    }

    private fun values(item: WatchNextItem): ContentValues =
        ContentValues().apply {
            put(WatchNextPrograms.COLUMN_WATCH_NEXT_TYPE, WatchNextPrograms.WATCH_NEXT_TYPE_CONTINUE)
            put(WatchNextPrograms.COLUMN_TYPE, WatchNextPrograms.TYPE_MOVIE)
            put(WatchNextPrograms.COLUMN_TITLE, item.title)
            put(WatchNextPrograms.COLUMN_INTERNAL_PROVIDER_ID, item.key)
            put(WatchNextPrograms.COLUMN_LAST_ENGAGEMENT_TIME_UTC_MILLIS, item.lastEngagementMs)
            put(WatchNextPrograms.COLUMN_LAST_PLAYBACK_POSITION_MILLIS, item.positionMs.toIntMillis())
            put(WatchNextPrograms.COLUMN_DURATION_MILLIS, item.durationMs.toIntMillis())
            put(WatchNextPrograms.COLUMN_INTENT_URI, intentUri(context, item.link).toString())
        }

    /** A row this app wrote, mapped back; anything unreadable (not ours, older layout) is skipped and later replaced. */
    private fun rowOrNull(c: Cursor): PublishedProgram? {
        val key = c.stringOrNull(WatchNextPrograms.COLUMN_INTERNAL_PROVIDER_ID) ?: return null
        val link = c.stringOrNull(WatchNextPrograms.COLUMN_INTENT_URI)?.let { linkOf(it.toUri()) } ?: return null
        val item =
            WatchNextItem(
                key = key,
                title = c.stringOrNull(WatchNextPrograms.COLUMN_TITLE).orEmpty(),
                fileIndex = null,
                positionMs = c.longOrZero(WatchNextPrograms.COLUMN_LAST_PLAYBACK_POSITION_MILLIS),
                durationMs = c.longOrZero(WatchNextPrograms.COLUMN_DURATION_MILLIS),
                lastEngagementMs = c.longOrZero(WatchNextPrograms.COLUMN_LAST_ENGAGEMENT_TIME_UTC_MILLIS),
                link = link,
            )
        return PublishedProgram(c.longOrZero(BaseColumns._ID), item)
    }

    /**
     * A refusal ([SecurityException]) always means "no Watch Next here". An [IllegalArgumentException]
     * means a missing provider ("Unknown URL content://android.media.tv/…") only on the [probe]
     * calls that address the table itself; on a row write it is an ordinary, retryable failure.
     */
    private suspend fun <T> provider(
        probe: Boolean = false,
        block: () -> T,
    ): T =
        withContext(io) {
            try {
                block()
            } catch (e: SecurityException) {
                throw WatchNextUnavailableException("TvProvider refused", e)
            } catch (e: IllegalArgumentException) {
                if (probe) throw WatchNextUnavailableException("TvProvider missing", e) else throw e
            }
        }

    companion object {
        private val PROJECTION =
            arrayOf(
                BaseColumns._ID,
                WatchNextPrograms.COLUMN_INTERNAL_PROVIDER_ID,
                WatchNextPrograms.COLUMN_INTENT_URI,
                WatchNextPrograms.COLUMN_TITLE,
                WatchNextPrograms.COLUMN_LAST_PLAYBACK_POSITION_MILLIS,
                WatchNextPrograms.COLUMN_DURATION_MILLIS,
                WatchNextPrograms.COLUMN_LAST_ENGAGEMENT_TIME_UTC_MILLIS,
            )

        private fun Cursor.stringOrNull(column: String): String? =
            getColumnIndex(column).takeIf { it >= 0 && !isNull(it) }?.let(::getString)

        private fun Cursor.longOrZero(column: String): Long = getColumnIndex(column).takeIf { it >= 0 && !isNull(it) }?.let(::getLong) ?: 0L

        /** The launcher row's intent: MainActivity, explicitly, with [link] as data. */
        fun intentUri(
            context: Context,
            link: String,
        ): Uri =
            Intent(context, MainActivity::class.java)
                .setAction(Intent.ACTION_VIEW)
                .setData(link.toUri())
                .toUri(Intent.URI_INTENT_SCHEME)
                .toUri()

        /** The `jackui://` link inside a row's intent URI; null when it is not one. */
        fun linkOf(intentUri: Uri): String? =
            try {
                Intent.parseUri(intentUri.toString(), Intent.URI_INTENT_SCHEME).data?.toString()
            } catch (e: URISyntaxException) {
                null
            }

        private fun Long.toIntMillis(): Int = coerceIn(0L, Int.MAX_VALUE.toLong()).toInt()
    }
}
