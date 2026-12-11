package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.TorrentDetails
import io.github.lgldsilva.jackui.tv.core.player.PlaybackResult
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

class DetailsTargetTest {
    @Test
    fun `from search result`() {
        val t = DetailsTarget.from(result("R", favorited = true))!!
        assertEquals("magnet:?xt=urn:btih:$H1", t.source)
        assertTrue(t.favoriteHint)
        assertEquals("http://j/dl", DetailsTarget.from(result("R", magnet = null, link = "http://j/dl"))!!.source)
        assertNull(DetailsTarget.from(result("R", magnet = null, link = null)))
    }

    @Test
    fun `from library entry`() {
        val t = DetailsTarget.from(entry("E", 30.0, 100.0, last = 2))
        assertEquals(2, t.preferredFile)
        assertEquals(30.0, t.resumeSeconds)
        val done = DetailsTarget.from(entry("E", 99.0, 100.0, magnet = ""))
        assertEquals(0.0, done.resumeSeconds)
        assertEquals("magnet:?xt=urn:btih:$H1", done.source)
    }

    @Test
    fun `from favorite`() {
        assertEquals("magnet:?m", DetailsTarget.from(favorite("F", magnet = "magnet:?m"))!!.source)
        assertEquals("magnet:?xt=urn:btih:$H1", DetailsTarget.from(favorite("F", magnet = " "))!!.source)
        assertNull(DetailsTarget.from(favorite("F", hash = null)))
        assertTrue(DetailsTarget.from(favorite("F"))!!.favoriteHint)
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class DetailsControllerTest {
    private val api = FakeCatalogApi()
    private val repo = CatalogRepository(api, FakeAuth())

    private fun TestScope.controller(
        target: DetailsTarget =
            DetailsTarget.from(
                result("Search title"),
            )!!,
    ) = DetailsController(repo, this, target)

    private fun DetailsController.loaded() = state.value as DetailsState.Loaded

    @Test
    fun `loads files, default file and favorite flag from the list`() =
        runTest {
            api.favorites = { listOf(favorite("Search title", hash = H1), favorite("Pack", hash = H1), favorite("other", hash = H2)) }
            val c = controller()
            assertEquals(DetailsState.Loading, c.state.value)
            c.load()
            advanceUntilIdle()
            val st = c.loaded()
            assertEquals("Pack", st.details.name)
            assertEquals(1, st.defaultFile!!.index)
            assertEquals(2, st.rows.size)
            assertTrue(st.favorite.isFavorite)
            assertEquals("details:magnet:?xt=urn:btih:$H1", api.calls.first())

            // Unfavorite removes every name the user saved this torrent under.
            c.toggleFavorite()
            assertTrue(c.loaded().favorite.busy)
            advanceUntilIdle()
            assertEquals(listOf("remove:Search title", "remove:Pack"), api.calls.filter { it.startsWith("remove") })
            assertEquals(FavoriteState(isFavorite = false), c.loaded().favorite)

            // Favorite again: torrent name + portable magnet.
            c.toggleFavorite()
            advanceUntilIdle()
            assertEquals("add:Pack:$H1:magnet:?xt=urn:btih:$H1", api.calls.last())
            assertTrue(c.loaded().favorite.isFavorite)

            // ...and removing it now uses that name.
            c.toggleFavorite()
            advanceUntilIdle()
            assertEquals("remove:Pack", api.calls.last())
        }

    @Test
    fun `favorites list failure keeps the hint, unknown name falls back to the torrent name`() =
        runTest {
            api.favorites = { throw ApiException.Http(500, null, null) }
            val c = controller(DetailsTarget.from(result("S", favorited = true))!!)
            c.load()
            advanceUntilIdle()
            assertTrue(c.loaded().favorite.isFavorite)
            c.toggleFavorite()
            advanceUntilIdle()
            assertEquals("remove:Pack", api.calls.last())
        }

    @Test
    fun `favorite failure is shown and the flag kept`() =
        runTest {
            api.addFavorite = { throw ApiException.Http(500, "db", null) }
            val c = controller(DetailsTarget("T", "https://jackett/dl/1", H1))
            c.load()
            advanceUntilIdle()
            c.toggleFavorite()
            advanceUntilIdle()
            val fav = c.loaded().favorite
            assertFalse(fav.isFavorite)
            assertFalse(fav.busy)
            assertIs<ApiException.Http>(fav.error)
            // An indexer link is not portable: the favorite gets the bare-hash magnet.
            assertEquals("add:Pack:$H1:magnet:?xt=urn:btih:$H1", api.calls.last())
        }

    @Test
    fun `toggle is ignored before load, while busy and while the favorites list loads`() =
        runTest {
            val gate = Gate<List<io.github.lgldsilva.jackui.tv.core.api.Favorite>>()
            api.favorites = { gate.await() }
            val c = controller()
            c.toggleFavorite()
            c.load()
            runCurrent()
            assertIs<DetailsState.Loaded>(c.state.value)
            c.toggleFavorite()
            runCurrent()
            assertFalse(c.loaded().favorite.busy)
            gate.complete(emptyList())
            advanceUntilIdle()

            val slow = Gate<Unit>()
            api.addFavorite = { slow.await() }
            c.toggleFavorite()
            runCurrent()
            c.toggleFavorite()
            runCurrent()
            assertEquals(1, api.calls.count { it.startsWith("add") })
            slow.complete(Unit)
            advanceUntilIdle()
            assertTrue(c.loaded().favorite.isFavorite)
        }

    @Test
    fun `load failure and retry`() =
        runTest {
            api.details = { _, _ -> throw ApiException.Timeout(java.io.IOException("slow swarm")) }
            val c = controller()
            c.load()
            advanceUntilIdle()
            assertIs<ApiException.Timeout>((c.state.value as DetailsState.Failed).error)
            assertNull(c.playRequest())
            c.toggleFavorite()
            api.details = { _, h -> details(h!!) }
            c.load()
            advanceUntilIdle()
            assertIs<DetailsState.Loaded>(c.state.value)
        }

    @Test
    fun `play request resumes only the preferred file`() =
        runTest {
            val target = DetailsTarget.from(entry("E", 30.0, 100.0, last = 0, magnet = "magnet:?xt=urn:btih:$H1&dn=E"))
            val c = controller(target)
            assertNull(c.playRequest())
            c.load()
            advanceUntilIdle()
            val def = c.playRequest()!!
            assertEquals(PlayRequest(H1, 0, "Pack", "magnet:?xt=urn:btih:$H1&dn=E", 30.0), def)
            val other = c.playRequest(file(1, "Pack/b.mkv"))!!
            assertEquals(1, other.fileIndex)
            assertEquals(0.0, other.startSeconds)
        }

    @Test
    fun `back from the player, Resume points at where the viewer stopped`() =
        runTest {
            val c = controller(DetailsTarget.from(entry("E", 30.0, 100.0, last = 1)))
            c.applyPlayback(PlaybackResult(H1, 0, 50.0, 100.0)) // not loaded yet: ignored
            c.load()
            advanceUntilIdle()
            c.applyPlayback(PlaybackResult(H2, 0, 50.0, 100.0)) // another torrent: ignored
            assertNull(c.loaded().lastPlayed)
            c.applyPlayback(PlaybackResult(H1, 0, 42.0, 100.0))
            assertEquals(0, c.loaded().defaultFile!!.index)
            assertEquals(42.0, c.playRequest()!!.startSeconds)
            assertEquals(0.0, c.playRequest(file(1, "Pack/b.mkv"))!!.startSeconds)
            c.applyPlayback(PlaybackResult(H1, 1, 95.0, 100.0)) // watched: start over
            assertEquals(1, c.playRequest()!!.fileIndex)
            assertEquals(0.0, c.playRequest()!!.startSeconds)
            c.applyPlayback(PlaybackResult(H1, 9, 10.0, 100.0)) // unknown file keeps the default
            assertEquals(1, c.loaded().defaultFile!!.index)
        }

    @Test
    fun `old library rows without a tracked file resume on the default file`() =
        runTest {
            val c = controller(DetailsTarget.from(entry("E", 30.0, 100.0, last = -1, primary = 0)))
            c.load()
            advanceUntilIdle()
            assertEquals(1, c.playRequest()!!.fileIndex)
            assertEquals(30.0, c.playRequest()!!.startSeconds)
            assertEquals(0.0, c.playRequest(file(0, "Pack/a.srt"))!!.startSeconds)
        }

    @Test
    fun `raw torrent name is the favorite key, display name the title`() =
        runTest {
            api.details = { _, h -> details(h!!).copy(name = "Pack ") }
            val c = controller()
            c.load()
            advanceUntilIdle()
            c.toggleFavorite()
            advanceUntilIdle()
            assertEquals("add:Pack :$H1:magnet:?xt=urn:btih:$H1", api.calls.last())
            assertEquals("Pack", c.playRequest()!!.title)
        }

    @Test
    fun `empty torrent has no default file`() =
        runTest {
            api.details = { _, h -> TorrentDetails(h!!, "Empty", 0, emptyList(), 0, 0, 0) }
            val c = controller()
            c.load()
            advanceUntilIdle()
            assertNull(c.loaded().defaultFile)
            assertNull(c.playRequest())
        }

    @Test
    fun `a restored page reads the active torrent instead of re-adding it`() =
        runTest {
            api.active = { details(it) }
            val target = DetailsTarget("T", "magnet:?xt=urn:btih:$H1", H1, restored = true)
            val c = controller(target)
            c.load()
            advanceUntilIdle()
            assertEquals("Pack", c.loaded().details.name)
            assertTrue(api.calls.none { it.startsWith("details:") })
        }

    @Test
    fun `a restored page re-adds a torrent the server dropped, other errors fail`() =
        runTest {
            val target = DetailsTarget("T", "magnet:?xt=urn:btih:$H1", H1, restored = true)
            val c = controller(target)
            c.load() // default fake: 404
            advanceUntilIdle()
            assertEquals("Pack", c.loaded().details.name)
            assertTrue(api.calls.any { it.startsWith("details:") })
            api.active = { throw ApiException.Http(500, null, null) }
            c.load()
            advanceUntilIdle()
            assertIs<DetailsState.Failed>(c.state.value)
        }
}

class FileTreeTest {
    @Test
    fun `drops the shared torrent root and nests folders`() {
        val rows =
            FileTree.rows(
                listOf(
                    file(2, "Show/S01/e02.mkv"),
                    file(0, "Show/readme.txt"),
                    file(1, "Show/S01/e01.mkv"),
                    file(3, "Show/S02/Extras/x.mkv"),
                ),
            )
        val shape =
            rows.map {
                when (it) {
                    is FileRow.Folder -> "${"  ".repeat(it.depth)}[${it.name}] ${it.path}"
                    is FileRow.File -> "${"  ".repeat(it.depth)}${it.name}#${it.file.index}"
                }
            }
        assertEquals(
            listOf(
                "readme.txt#0",
                "[S01] S01",
                "  e01.mkv#1",
                "  e02.mkv#2",
                "[S02] S02",
                "  [Extras] S02/Extras",
                "    x.mkv#3",
            ),
            shape,
        )
    }

    @Test
    fun `single file and mixed roots keep their paths`() {
        assertEquals(listOf("movie.mkv"), FileTree.rows(listOf(file(0, "movie.mkv"))).map { (it as FileRow.File).name })
        val mixed = FileTree.rows(listOf(file(0, "a/x.mkv"), file(1, "b/y.mkv")))
        assertEquals(4, mixed.size)
        assertEquals("a", (mixed[0] as FileRow.Folder).name)
        assertTrue(FileTree.rows(emptyList()).isEmpty())
        assertEquals("/", (FileTree.rows(listOf(file(0, "/"))).single() as FileRow.File).name)
    }

    @Test
    fun `folders differing only in case stay contiguous (no duplicate folder rows)`() {
        val rows = FileTree.rows(listOf(file(0, "R/Subs/a.srt"), file(1, "R/subs/b.srt"), file(2, "R/Subs/c.srt"), file(3, "R/x/y.mkv")))
        val folders = rows.filterIsInstance<FileRow.Folder>().map { it.path }
        assertEquals(listOf("Subs", "subs", "x"), folders)
        assertEquals(folders.toSet().size, folders.size)
    }

    @Test
    fun `rows are capped`() {
        val files = List(50) { file(it, "Root/d$it/f.mkv") }
        assertEquals(10, FileTree.rows(files, maxRows = 10).size)
    }

    @Test
    fun `default file order`() {
        val files = listOf(file(0, "a.srt"), file(1, "b.mkv"), file(2, "c.mkv"))
        assertEquals(2, FileTree.defaultFile(files, preferred = 2, primary = 1)!!.index)
        assertEquals(1, FileTree.defaultFile(files, preferred = 9, primary = 1)!!.index)
        assertEquals(1, FileTree.defaultFile(files, preferred = null, primary = 7)!!.index)
        assertEquals(0, FileTree.defaultFile(listOf(file(0, "a.srt")), null, 5)!!.index)
        assertNull(FileTree.defaultFile(emptyList(), null, 0))
    }

    @Test
    fun `a restored request names the same file`() {
        val live = PlayRequest(H1, 2, "T", "magnet:?xt=urn:btih:$H1&tr=x", 10.0)
        assertTrue(live.sameFile(live.copy(magnet = "magnet:?xt=urn:btih:$H1", restored = true, startSeconds = 0.0)))
        assertTrue(live.sameFile(live.copy(infoHash = H1.uppercase())))
        assertFalse(live.sameFile(live.copy(fileIndex = 3)))
    }
}
