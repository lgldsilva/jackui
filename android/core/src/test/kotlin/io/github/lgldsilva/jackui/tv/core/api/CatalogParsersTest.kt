package io.github.lgldsilva.jackui.tv.core.api

import io.github.lgldsilva.jackui.tv.core.api.CatalogClientTest.Companion.HASH
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class CatalogParsersTest {
    private fun j(s: String): JsonElement = Json.parseToJsonElement(s)

    @Test
    fun `search result maps every field of the Go struct`() {
        val r =
            CatalogParsers
                .searchResults(
                    j(
                        """[{"title":"Show S01E02 2160p","tracker":"T","trackerId":"t","categoryId":5000,"category":"TV",
                    "size":1234,"seeders":10,"leechers":3,"age":"1d","magnetUri":"magnet:?a","link":"http://j/dl",
                    "infoHash":"$HASH","publishDate":"2024-01-01","cached":true,
                    "quality":{"resolution":"2160p","codec":"x265","source":"WEB-DL","year":2024,"season":1,"episode":2,"hdr":true},
                    "audioFlags":{"dual":true},"playable":true,"mediaKind":"video","isFavorited":true,"isDownloaded":true}]""",
                    ),
                ).single()
        assertEquals("Show S01E02 2160p", r.title)
        assertEquals("T", r.tracker)
        assertEquals(5000, r.categoryId)
        assertEquals("TV", r.category)
        assertEquals(1234L, r.size)
        assertEquals(10, r.seeders)
        assertEquals(3, r.leechers)
        assertEquals("magnet:?a", r.source)
        assertEquals("http://j/dl", r.link)
        assertEquals("2024-01-01", r.publishDate)
        assertTrue(r.cached && r.playable && r.isFavorited && r.isDownloaded)
        assertEquals("video", r.mediaKind)
        assertEquals(ReleaseQuality("2160p", "x265", "WEB-DL", 2024, 1, 2, hdr = true), r.quality)
    }

    @Test
    fun `search result defaults and source fallback`() {
        val r = CatalogParsers.searchResults(j("""[{"title":"x","link":"http://j/dl","infoHash":"bad","quality":{"year":0}}]""")).single()
        assertEquals("http://j/dl", r.source)
        assertNull(r.infoHash)
        assertEquals(ReleaseQuality(), r.quality)
        assertEquals("other", r.mediaKind)
        assertFalse(r.cached)
        assertEquals("", r.tracker)
    }

    @Test
    fun `malformed items are dropped, not the whole list`() {
        val list =
            CatalogParsers.searchResults(
                j(
                    """[1, null, {"title":"no source"}, {"magnetUri":"m"}, {"title":"   ","magnetUri":"m"}, {"title":"ok","magnetUri":"m"}]""",
                ),
            )
        assertEquals(listOf("ok"), list.map { it.title })
    }

    @Test
    fun `envelope must be an array (null and empty are empty)`() {
        assertTrue(CatalogParsers.favorites(null).isEmpty())
        assertTrue(CatalogParsers.favorites(j("null")).isEmpty())
        assertFailsWith<ApiException.Protocol> { CatalogParsers.favorites(j("{}")) }
        assertFailsWith<ApiException.Protocol> { CatalogParsers.favorites(j("\"x\"")) }
    }

    @Test
    fun `lists are capped`() {
        val many = (1..CatalogParsers.MAX_ITEMS + 10).joinToString(",", "[", "]") { """{"name":"f$it"}""" }
        assertEquals(CatalogParsers.MAX_ITEMS, CatalogParsers.favorites(j(many)).size)
    }

    @Test
    fun `text is cleaned of control characters and bounded`() {
        val long = "a".repeat(5000)
        val f = CatalogParsers.favorites(j("""[{"name":" A\u0000B\u202e\u2067\n ","magnet":"$long"}]""")).single()
        assertEquals("AB", f.displayName)
        assertEquals(4096, f.magnet!!.length)
    }

    @Test
    fun `favorite and torrent names stay raw (they are server keys), display names are cleaned`() {
        val f = CatalogParsers.favorites(j("""[{"name":"Show \u202eS01 "},{"name":"   "}]""")).single()
        assertEquals("Show \u202eS01 ", f.name)
        assertEquals("Show S01", f.displayName)
        val d = CatalogParsers.torrentDetails(j("""{"infoHash":"$HASH","name":" Pack\u0007 "}"""))
        assertEquals(" Pack\u0007 ", d.name)
        assertEquals("Pack", d.displayName)
        val long = "a".repeat(5000)
        assertTrue(CatalogParsers.favorites(j("""[{"name":"$long"}]""")).isEmpty())
        assertEquals("\u0007", Favorite("\u0007", null, null, null, 0, null).displayName)
    }

    @Test
    fun `numbers must be numbers`() {
        val f = CatalogParsers.favorites(j("""[{"name":"n","totalSize":"12","seeders":"3"},{"name":"m","totalSize":-5,"seeders":4}]"""))
        assertEquals(0L, f[0].totalSize)
        assertNull(f[0].seeders)
        assertEquals(0L, f[1].totalSize)
        assertEquals(4, f[1].seeders)
        assertNull(f[0].infoHash)
    }

    @Test
    fun `library entry`() {
        val list =
            CatalogParsers.libraryEntries(
                j(
                    """[{"id":7,"userId":1,"infoHash":"$HASH","magnet":"magnet:?m","name":"Film","primaryFileIndex":2,"lastFileIndex":3,
                    "totalSize":99,"resumeSeconds":12.5,"durationSeconds":100,"kind":"video","watched":true,"lastPlayedAt":"2024-01-01T00:00:00Z"},
                    {"infoHash":"$HASH","lastFileIndex":9999999999,"durationSeconds":1e400},
                    {"name":"no hash"}]""",
                ),
            )
        assertEquals(2, list.size)
        val e = list[0]
        assertEquals(7, e.id)
        assertEquals("Film", e.name)
        assertEquals(2, e.primaryFileIndex)
        assertEquals(3, e.lastFileIndex)
        assertEquals(12.5, e.resumeSeconds)
        assertTrue(e.watched)
        assertEquals("2024-01-01T00:00:00Z", e.lastPlayedAt)
        assertEquals(HASH, list[1].name)
        assertEquals(-1, list[1].lastFileIndex)
        assertEquals(0.0, list[1].durationSeconds)
        assertEquals("", list[1].magnet)
    }

    @Test
    fun `trending keeps only http poster urls`() {
        val list =
            CatalogParsers.trending(
                j(
                    """[{"tmdbId":1,"title":"A","originalTitle":"A0","year":2024,"posterUrl":"https://i/p.jpg","overview":"o",
                    "voteAverage":7.5,"kind":"movie"},
                    {"title":"B","posterUrl":"javascript:alert(1)"},{"title":"C","posterUrl":"http://i/c.jpg"},{"tmdbId":4}]""",
                ),
            )
        assertEquals(listOf("A", "B", "C"), list.map { it.title })
        assertEquals("https://i/p.jpg", list[0].posterUrl)
        assertEquals("A0", list[0].originalTitle)
        assertEquals(7.5, list[0].voteAverage)
        assertNull(list[1].posterUrl)
        assertEquals("http://i/c.jpg", list[2].posterUrl)
    }

    @Test
    fun `torrent details`() {
        val d =
            CatalogParsers.torrentDetails(
                j(
                    """{"infoHash":"$HASH","totalSize":3,"files":[
                    {"index":0,"path":"a.mkv","size":3,"isVideo":true,"progress":1.7},
                    {"index":-1,"path":"neg"},{"index":"1","path":"str"},{"index":5},{"index":99999999999,"path":"big"},7]}""",
                ),
            )
        assertEquals(HASH, d.name)
        assertEquals(1, d.files.size)
        assertEquals(1.0, d.files[0].progress)
        assertFailsWith<ApiException.Protocol> { CatalogParsers.torrentDetails(j("[]")) }
        assertFailsWith<ApiException.Protocol> { CatalogParsers.torrentDetails(null) }
        assertFailsWith<ApiException.Protocol> { CatalogParsers.torrentDetails(j("""{"infoHash":"zz"}""")) }
        assertTrue(CatalogParsers.torrentDetails(j("""{"infoHash":"$HASH"}""")).files.isEmpty())
    }

    @Test
    fun `hash normalization`() {
        assertEquals(HASH, CatalogParsers.normalizeHash(" ${HASH.uppercase()} "))
        assertNull(CatalogParsers.normalizeHash(null))
        assertNull(CatalogParsers.normalizeHash("local-abc"))
    }
}
