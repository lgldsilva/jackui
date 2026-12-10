package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.ApiAuth
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import okhttp3.HttpUrl.Companion.toHttpUrl
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class ArtUrlsTest {
    @Test
    fun `torrent art url needs a valid hash`() {
        assertEquals("https://jackui.example.com/api/stream/art/$H1", ArtUrls.torrentArt(SERVER, H1.uppercase()))
        assertNull(ArtUrls.torrentArt(SERVER, null))
        assertNull(ArtUrls.torrentArt(SERVER, "local-abc"))
    }

    @Test
    fun `bearer only for this server's api paths`() {
        val auth = ApiAuth(SERVER, "t")
        assertTrue(ArtUrls.mayAuthorize(auth, "https://jackui.example.com/api/stream/art/$H1".toHttpUrl()))
        assertFalse(ArtUrls.mayAuthorize(auth, "https://jackui.example.com/apix".toHttpUrl()))
        assertFalse(ArtUrls.mayAuthorize(auth, "http://jackui.example.com/api/x".toHttpUrl()))
        assertFalse(ArtUrls.mayAuthorize(auth, "https://jackui.example.com:8443/api/x".toHttpUrl()))
        assertFalse(ArtUrls.mayAuthorize(auth, "https://image.tmdb.org/api/x".toHttpUrl()))
    }

    @Test
    fun `server under a sub path`() {
        val sub = ApiAuth(ServerUrl.parseOrNull("http://nas.lan:8989/jackui")!!, "t")
        assertTrue(ArtUrls.mayAuthorize(sub, "http://nas.lan:8989/jackui/api/stream/art/x".toHttpUrl()))
        assertFalse(ArtUrls.mayAuthorize(sub, "http://nas.lan:8989/api/stream/art/x".toHttpUrl()))
    }
}
