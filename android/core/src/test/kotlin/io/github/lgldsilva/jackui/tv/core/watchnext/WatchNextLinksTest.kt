package io.github.lgldsilva.jackui.tv.core.watchnext

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class WatchNextLinksTest {
    private val hash = "0123456789abcdef0123456789abcdef01234567"
    private val secret = "s3cr3t"

    @Test
    fun `play and details links round trip`() {
        val play = WatchNextLinks.build(hash, 3, "Movie & Friends ? =", 125_900, secret)
        assertEquals("jackui://play?h=$hash&f=3&t=125&n=Movie+%26+Friends+%3F+%3D&k=s3cr3t", play)
        assertEquals(DeepLink.Play(hash, 3, "Movie & Friends ? =", 125.0), WatchNextLinks.parse(play, secret))
        val details = WatchNextLinks.build(hash, null, "Show", -5, secret)
        assertEquals(DeepLink.Details(hash, "Show", 0.0), WatchNextLinks.parse(details, secret))
    }

    @Test
    fun `links without this install's secret are refused`() {
        val link = WatchNextLinks.build(hash, 0, "x", 0, secret)
        assertNull(WatchNextLinks.parse(link, "other"))
        assertNull(WatchNextLinks.parse(link, null))
        assertNull(WatchNextLinks.parse(link, ""))
        assertNull(WatchNextLinks.parse("jackui://play?h=$hash&f=0", secret))
        assertNull(WatchNextLinks.parse(null, secret))
    }

    @Test
    fun `malformed or hostile links are refused`() {
        val bad =
            listOf(
                "https://play?h=$hash&f=0&k=$secret",
                "jackui://other?h=$hash&f=0&k=$secret",
                "jackui://play?h=nothex&f=0&k=$secret",
                "jackui://play?h=$hash&k=$secret", // play without a file
                "jackui://play?h=$hash&f=-1&k=$secret",
                "jackui://play?h=$hash&f=2000000&k=$secret",
                "jackui://play?h=$hash&f=x&k=$secret",
                "jackui://play?h=$hash&f=0&k=$secret&n=%zz",
                "jackui://play",
                "jackui://play?",
                "not a uri at all ::",
                "jackui://play?h=$hash&f=0&k=$secret&n=" + "a".repeat(3000),
            )
        bad.forEach { assertNull(WatchNextLinks.parse(it, secret), it) }
    }

    @Test
    fun `values are normalised`() {
        val upper = hash.uppercase()
        val link = "JACKUI://PLAY?h=$upper&f=1&t=NaN&n=%0Aline%01&k=$secret&k=evil&=x&junk"
        assertEquals(DeepLink.Play(hash, 1, "line", 0.0), WatchNextLinks.parse(link, secret))
        assertEquals(
            DeepLink.Details(hash, WatchNextLinks.FALLBACK_TITLE, 0.0),
            WatchNextLinks.parse("jackui://details?h=$hash&t=99999999999&n=%20&k=$secret", secret),
        )
        val v2 = "a".repeat(64)
        assertEquals(v2, WatchNextLinks.normalizeHash(v2.uppercase()))
        assertNull(WatchNextLinks.normalizeHash("a".repeat(50)))
        assertNull(WatchNextLinks.normalizeHash(null))
        assertEquals(200, WatchNextLinks.cleanTitle("x".repeat(500)).length)
    }
}
