package io.github.lgldsilva.jackui.tv.platform

import android.content.ContentProvider
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.database.Cursor
import android.database.MatrixCursor
import android.media.tv.TvContract
import android.media.tv.TvContract.WatchNextPrograms
import android.net.Uri
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.MainActivity
import io.github.lgldsilva.jackui.tv.core.api.UserInfo
import io.github.lgldsilva.jackui.tv.core.player.PlaybackResult
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.session.KeyValueStore
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.core.watchnext.DeepLink
import io.github.lgldsilva.jackui.tv.core.watchnext.WatchNextItem
import io.github.lgldsilva.jackui.tv.core.watchnext.WatchNextSync
import io.github.lgldsilva.jackui.tv.core.watchnext.WatchNextUnavailableException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.annotation.Config

/** An in-memory `watch_next_program` table behind the TvProvider authority. */
class FakeTvProvider : ContentProvider() {
    val rows = linkedMapOf<Long, ContentValues>()
    var refuse = false
    var badArgument = false
    private var nextId = 100L

    override fun onCreate() = true

    override fun getType(uri: Uri): String? = null

    override fun query(
        uri: Uri,
        projection: Array<out String>?,
        selection: String?,
        selectionArgs: Array<out String>?,
        sortOrder: String?,
    ): Cursor {
        guard()
        val columns = requireNotNull(projection)
        return MatrixCursor(columns).apply {
            rows.forEach { (id, v) -> addRow(columns.map { c -> if (c == "_id") id else v.get(c) }) }
        }
    }

    override fun insert(
        uri: Uri,
        values: ContentValues?,
    ): Uri {
        guard()
        val id = nextId++
        rows[id] = ContentValues(values)
        return TvContract.buildWatchNextProgramUri(id)
    }

    override fun update(
        uri: Uri,
        values: ContentValues?,
        selection: String?,
        selectionArgs: Array<out String>?,
    ): Int {
        guard()
        val id = uri.lastPathSegment!!.toLong()
        rows[id]?.putAll(values) ?: return 0
        return 1
    }

    override fun delete(
        uri: Uri,
        selection: String?,
        selectionArgs: Array<out String>?,
    ): Int {
        guard()
        val id = uri.lastPathSegment?.toLongOrNull()
        if (id == null) return rows.size.also { rows.clear() }
        return if (rows.remove(id) != null) 1 else 0
    }

    private fun guard() {
        if (refuse) throw SecurityException("not allowed")
        if (badArgument) throw IllegalArgumentException("bad column")
    }
}

private val SIGNED_IN =
    SessionState.Authenticated(
        ServerUrl.parseOrNull("https://jackui.example.com")!!,
        UserInfo(3, "alice", "user"),
        open = false,
    )

private class MapKv : KeyValueStore {
    private val map = mutableMapOf<String, String>()

    override suspend fun get(key: String): String? = map[key]

    override suspend fun putAll(entries: Map<String, String?>) {
        entries.forEach { (k, v) -> if (v == null) map.remove(k) else map[k] = v }
    }
}

@RunWith(AndroidJUnit4::class)
@Config(sdk = [35])
class TvProviderWatchNextStoreTest {
    private val context: Context = ApplicationProvider.getApplicationContext()
    private val store = TvProviderWatchNextStore(context, Dispatchers.Unconfined)
    private val hash = "a".repeat(40)

    private fun item(pos: Long = 30_000) = WatchNextItem(hash, "Movie", 2, pos, 100_000, 1_700_000_000_000, "jackui://play?h=$hash&f=2&k=s")

    private fun provider(): FakeTvProvider = Robolectric.setupContentProvider(FakeTvProvider::class.java, TvContract.AUTHORITY)

    @Test
    fun rowsRoundTripAsContinueWatchingThatOpenMainActivity() =
        runBlocking {
            val fake = provider()
            store.insert(item())
            val row = fake.rows.values.single()
            assertEquals(
                WatchNextPrograms.WATCH_NEXT_TYPE_CONTINUE,
                row.getAsInteger(WatchNextPrograms.COLUMN_WATCH_NEXT_TYPE),
            )
            val intent = Intent.parseUri(row.getAsString(WatchNextPrograms.COLUMN_INTENT_URI), Intent.URI_INTENT_SCHEME)
            assertEquals(MainActivity::class.java.name, intent.component?.className)
            assertEquals(Intent.ACTION_VIEW, intent.action)
            assertEquals(item().link, intent.data.toString())

            val published = store.published().single()
            assertTrue(published.item.samePublished(item()))
            assertNull(published.item.fileIndex)

            store.update(published.id, item(pos = 60_000))
            assertEquals(
                60_000L,
                store
                    .published()
                    .single()
                    .item.positionMs,
            )
            store.delete(published.id)
            assertTrue(store.published().isEmpty())
        }

    @Test
    fun foreignOrUnreadableRowsAreSkipped() =
        runBlocking {
            val fake = provider()
            fake.rows[1] = ContentValues().apply { put(WatchNextPrograms.COLUMN_TITLE, "no provider id") }
            fake.rows[2] =
                ContentValues().apply {
                    put(WatchNextPrograms.COLUMN_INTERNAL_PROVIDER_ID, hash)
                    put(WatchNextPrograms.COLUMN_INTENT_URI, "intent:#Intent;action=android.intent.action.VIEW;end")
                }
            assertTrue(store.published().isEmpty())
            assertNull(TvProviderWatchNextStore.linkOf(Uri.parse("intent:#Intent;S.broken;end")))
        }

    @Test
    fun aDeviceWithoutTvProviderIsUnavailable() {
        assertThrows(WatchNextUnavailableException::class.java) { runBlocking { store.published() } }
    }

    @Test
    fun aBadRowWriteIsRetryableNotFatal() {
        provider().badArgument = true
        assertThrows(IllegalArgumentException::class.java) { runBlocking { store.insert(item()) } }
        assertThrows(IllegalArgumentException::class.java) { runBlocking { store.update(1, item()) } }
        assertThrows(WatchNextUnavailableException::class.java) { runBlocking { store.deleteAll() } }
    }

    @Test
    fun aRefusingProviderIsUnavailable() {
        provider().refuse = true
        assertThrows(WatchNextUnavailableException::class.java) { runBlocking { store.insert(item()) } }
        assertThrows(WatchNextUnavailableException::class.java) { runBlocking { store.delete(1) } }
    }

    @Test
    fun syncEndToEndThroughTheProvider() =
        runBlocking {
            val fake = provider()
            val sync = WatchNextSync(store, MapKv())
            sync.onSession(SIGNED_IN)
            sync.onPlayback("3", "Movie", PlaybackResult(hash, 2, 30.0, 100.0))
            val link =
                TvProviderWatchNextStore.linkOf(
                    Uri.parse(
                        fake.rows.values
                            .single()
                            .getAsString("intent_uri"),
                    ),
                )
            assertEquals(DeepLink.Play(hash, 2, "Movie", 30.0), sync.resolve(link))
            // a forged link (no secret) is refused
            assertNull(sync.resolve("jackui://play?h=$hash&f=2"))
            sync.onPlayback("3", "Movie", PlaybackResult(hash, 2, 99.0, 100.0))
            assertTrue(fake.rows.isEmpty())
            // a profile change deletes every row of the app, unreadable ones too
            fake.rows[7] = ContentValues().apply { put(WatchNextPrograms.COLUMN_TITLE, "unreadable") }
            sync.onSession(SessionState.NoServer)
            assertTrue(fake.rows.isEmpty())
            assertTrue(sync.available)
        }
}
