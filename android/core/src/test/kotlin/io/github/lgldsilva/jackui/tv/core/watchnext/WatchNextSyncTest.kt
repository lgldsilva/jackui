package io.github.lgldsilva.jackui.tv.core.watchnext

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.LibraryEntry
import io.github.lgldsilva.jackui.tv.core.api.UserInfo
import io.github.lgldsilva.jackui.tv.core.player.PlaybackResult
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.session.MemoryKv
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.test.runTest
import java.io.IOException
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** In-memory launcher row; [failure] simulates a provider error on every call. */
class FakeWatchNextStore : WatchNextStore {
    val rows = linkedMapOf<Long, WatchNextItem>()
    var failure: Exception? = null
    var calls = 0
    private var nextId = 1L

    override suspend fun published(): List<PublishedProgram> {
        check()
        return rows.map { (id, item) -> PublishedProgram(id, item) }
    }

    override suspend fun insert(item: WatchNextItem) {
        check()
        rows[nextId++] = item
    }

    override suspend fun update(
        id: Long,
        item: WatchNextItem,
    ) {
        check()
        rows[id] = item
    }

    override suspend fun delete(id: Long) {
        check()
        rows.remove(id)
    }

    override suspend fun deleteAll() {
        check()
        rows.clear()
    }

    private fun check() {
        calls++
        failure?.let { throw it }
    }
}

private const val OWNER = "3"

class WatchNextSyncTest {
    private val store = FakeWatchNextStore()
    private val kv = MemoryKv().apply { map[WatchNextSync.K_OWNER] = OWNER }
    private var secrets = 0
    private val sync = WatchNextSync(store, kv, nowMs = { 1_000_000L }, newSecret = { "sec${++secrets}" })
    private val server = ServerUrl.parseOrNull("https://jackui.example.com")!!
    private val h1 = "1".repeat(40)
    private val h2 = "2".repeat(40)

    private fun entry(
        hash: String,
        name: String = "Title $hash",
        lastFile: Int = 2,
        resume: Double = 30.0,
        playedAt: String? = null,
    ) = LibraryEntry(1, hash, "magnet:?xt=urn:btih:$hash", name, 0, lastFile, 0, resume, 100.0, "movie", false, playedAt)

    private fun authed(id: Long) = SessionState.Authenticated(server, UserInfo(id, "u$id", "user"), open = false)

    @Test
    fun `replaceAll mirrors the Continue Watching rail`() =
        runTest {
            val r =
                sync.replaceAll(
                    OWNER,
                    listOf(
                        entry(h1, playedAt = "2026-12-01T10:00:00Z"),
                        entry(h2.uppercase(), lastFile = -1, playedAt = "2026-12-02T10:00:00Z"),
                        entry("not-a-hash"),
                    ),
                )
            assertEquals(WatchNextSync.Result.APPLIED, r)
            val items = store.rows.values.sortedBy { it.key }
            assertEquals(listOf(h1, h2), items.map { it.key })
            assertEquals(listOf(h2, h1), store.rows.values.map { it.key }) // newest first
            val first = items[0]
            assertEquals(30_000L, first.positionMs)
            assertEquals(100_000L, first.durationMs)
            assertEquals(2, first.fileIndex)
            assertEquals(DeepLink.Play(h1, 2, "Title $h1", 30.0), sync.resolve(first.link))
            assertEquals(DeepLink.Details(h2, "Title ${h2.uppercase()}", 30.0), sync.resolve(items[1].link))
            // the same snapshot again changes nothing; a shorter one deletes the rest
            val before = store.calls
            sync.replaceAll(
                OWNER,
                listOf(entry(h1, playedAt = "2026-12-01T10:00:00Z"), entry(h2, lastFile = -1, playedAt = "2026-12-02T10:00:00Z")),
            )
            assertEquals(before + 1, store.calls)
            sync.replaceAll(OWNER, listOf(entry(h1, playedAt = "2026-12-01T10:00:00Z")))
            assertEquals(listOf(h1), store.rows.values.map { it.key })
        }

    @Test
    fun `without a parsable play time the server order is kept`() =
        runTest {
            sync.replaceAll(OWNER, listOf(entry(h1, playedAt = "yesterday"), entry(h2)))
            val byKey = store.rows.values.associateBy { it.key }
            assertTrue(byKey.getValue(h1).lastEngagementMs > byKey.getValue(h2).lastEngagementMs)
        }

    @Test
    fun `playback upserts the title, then drops it once watched`() =
        runTest {
            sync.replaceAll(OWNER, listOf(entry(h1, playedAt = "2026-12-01T10:00:00Z")))
            sync.onPlayback(OWNER, "\u0007 New\nTitle ", PlaybackResult(h2.uppercase(), 4, 12.5, 100.0))
            val added = store.rows.values.first { it.key == h2 }
            assertEquals("NewTitle", added.title)
            assertEquals(12_500L, added.positionMs)
            assertEquals(1_000_000L, added.lastEngagementMs)
            assertEquals(DeepLink.Play(h2, 4, "NewTitle", 12.0), sync.resolve(added.link))
            sync.onPlayback(OWNER, "x", PlaybackResult(h2, 4, 95.0, 100.0))
            assertEquals(listOf(h1), store.rows.values.map { it.key })
        }

    @Test
    fun `playback that never started or of a bad hash changes nothing`() =
        runTest {
            sync.onPlayback(OWNER, "x", PlaybackResult(h1, 0, 0.0, 0.0))
            sync.onPlayback(OWNER, "x", PlaybackResult("zz", 0, 50.0, 100.0))
            assertTrue(store.rows.isEmpty())
            sync.onPlayback(OWNER, "", PlaybackResult(h1, 0, 5.0, 0.0))
            assertEquals(
                WatchNextLinks.FALLBACK_TITLE,
                store.rows.values
                    .single()
                    .title,
            )
        }

    @Test
    fun `a missing provider turns the feature off without throwing`() =
        runTest {
            store.failure = WatchNextUnavailableException("no TvProvider")
            assertEquals(WatchNextSync.Result.UNAVAILABLE, sync.replaceAll(OWNER, listOf(entry(h1))))
            assertFalse(sync.available)
            val calls = store.calls
            store.failure = null
            assertEquals(WatchNextSync.Result.UNAVAILABLE, sync.onPlayback(OWNER, "x", PlaybackResult(h1, 0, 5.0, 10.0)))
            assertEquals(WatchNextSync.Result.UNAVAILABLE, sync.clear())
            assertEquals(calls, store.calls)
        }

    @Test
    fun `other failures are reported and retried next time`() =
        runTest {
            store.failure = IllegalStateException("db locked")
            assertEquals(WatchNextSync.Result.FAILED, sync.replaceAll(OWNER, listOf(entry(h1))))
            assertTrue(sync.available)
            store.failure = null
            assertEquals(WatchNextSync.Result.APPLIED, sync.replaceAll(OWNER, listOf(entry(h1))))
            store.failure = CancellationException("left")
            assertFailsWith<CancellationException> { sync.replaceAll(OWNER, emptyList()) }
        }

    @Test
    fun `a new profile clears the row and invalidates old links`() =
        runTest {
            assertEquals(WatchNextSync.Result.APPLIED, sync.onSession(authed(3)))
            sync.replaceAll(OWNER, listOf(entry(h1)))
            val oldLink =
                store.rows.values
                    .single()
                    .link
            assertIs<DeepLink.Play>(sync.resolve(oldLink))
            val calls = store.calls
            sync.onSession(authed(3)) // same owner: nothing
            sync.onSession(SessionState.PinRequired(server, "bob"))
            sync.onSession(SessionState.Unavailable(server, ApiException.Network(IOException("x"))))
            sync.onSession(SessionState.Unpaired(server, adding = true))
            sync.onSession(SessionState.Authenticated(server, null, open = false))
            assertEquals(calls, store.calls)
            sync.onSession(authed(4))
            assertTrue(store.rows.isEmpty())
            // the previous profile's late writes are dropped
            assertEquals(WatchNextSync.Result.STALE, sync.replaceAll(OWNER, listOf(entry(h1))))
            assertEquals(WatchNextSync.Result.STALE, sync.onPlayback(OWNER, "x", PlaybackResult(h1, 0, 5.0, 10.0)))
            assertEquals(WatchNextSync.Result.STALE, sync.replaceAll(null, listOf(entry(h1))))
            assertTrue(store.rows.isEmpty())
            assertNull(sync.resolve(oldLink))
            assertEquals("4", kv.map[WatchNextSync.K_OWNER])
        }

    @Test
    fun `sign-out and server change clear the row, open servers have their own owner`() =
        runTest {
            sync.onSession(authed(3))
            sync.replaceAll(OWNER, listOf(entry(h1)))
            sync.onSession(SessionState.Unpaired(server))
            assertTrue(store.rows.isEmpty())
            assertNull(kv.map[WatchNextSync.K_OWNER])
            sync.onSession(SessionState.Authenticated(server, null, open = true))
            assertEquals("open", kv.map[WatchNextSync.K_OWNER])
            sync.replaceAll("open", listOf(entry(h1)))
            sync.onSession(SessionState.NoServer)
            assertTrue(store.rows.isEmpty())
        }

    @Test
    fun `the owner is recorded even when the launcher refuses`() =
        runTest {
            store.failure = WatchNextUnavailableException("no provider")
            assertEquals(WatchNextSync.Result.UNAVAILABLE, sync.onSession(authed(5)))
            assertEquals("5", kv.map[WatchNextSync.K_OWNER])
            assertEquals(WatchNextSync.Result.UNAVAILABLE, sync.onSession(authed(4)))
        }

    @Test
    fun `secrets are random by default`() =
        runTest {
            val a = WatchNextSync(store, MemoryKv().apply { map[WatchNextSync.K_OWNER] = OWNER })
            val b = WatchNextSync(store, MemoryKv())
            a.replaceAll(OWNER, listOf(entry(h1)))
            val link =
                store.rows.values
                    .single()
                    .link
            assertIs<DeepLink.Play>(a.resolve(link))
            assertNull(b.resolve(link))
        }

    @Test
    fun `titles the server counts as watched are not published`() =
        runTest {
            sync.replaceAll(OWNER, listOf(entry(h1).copy(watched = true), entry(h2)))
            assertEquals(listOf(h2), store.rows.values.map { it.key })
        }

    @Test
    fun `local storage failures are reported, never thrown`() =
        runTest {
            val broken =
                object : io.github.lgldsilva.jackui.tv.core.session.KeyValueStore {
                    override suspend fun get(key: String): String? = throw IOException("datastore")

                    override suspend fun putAll(entries: Map<String, String?>) = throw IOException("datastore")
                }
            val s = WatchNextSync(store, broken)
            assertEquals(WatchNextSync.Result.FAILED, s.onSession(authed(3)))
            assertEquals(WatchNextSync.Result.FAILED, s.clear())
            assertEquals(WatchNextSync.Result.FAILED, s.replaceAll(OWNER, listOf(entry(h1))))
            assertNull(s.resolve("jackui://play?h=$h1&f=0&k=x"))
            assertTrue(s.available)
        }

    @Test
    fun `a playback that ends after a sign-out does not come back`() =
        runTest {
            sync.onPlayback(OWNER, "x", PlaybackResult(h1, 0, 5.0, 10.0))
            sync.onSession(SessionState.Unpaired(server))
            assertEquals(WatchNextSync.Result.STALE, sync.onPlayback(OWNER, "x", PlaybackResult(h1, 0, 6.0, 10.0)))
            assertTrue(store.rows.isEmpty())
        }

    @Test
    fun `owners per session state`() {
        assertEquals("3", WatchNextSync.ownerOf(authed(3)))
        assertEquals("open", WatchNextSync.ownerOf(SessionState.Authenticated(server, null, open = true)))
        assertNull(WatchNextSync.ownerOf(SessionState.Authenticated(server, null, open = false)))
        assertEquals("", WatchNextSync.ownerOf(SessionState.NoServer))
        assertEquals("", WatchNextSync.ownerOf(SessionState.Unpaired(server)))
        assertNull(WatchNextSync.ownerOf(SessionState.Unpaired(server, adding = true)))
        assertNull(WatchNextSync.ownerOf(SessionState.Loading))
    }
}
