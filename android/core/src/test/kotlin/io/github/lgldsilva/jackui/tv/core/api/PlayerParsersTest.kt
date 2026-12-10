package io.github.lgldsilva.jackui.tv.core.api

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonNull
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNull
import kotlin.test.assertTrue

class PlayerParsersTest {
    private fun parse(s: String) = Json.parseToJsonElement(s)

    @Test
    fun `probe rejects a non-object and sanitizes facts`() {
        assertFailsWith<ApiException.Protocol> { PlayerParsers.probe(parse("[]")) }
        assertFailsWith<ApiException.Protocol> { PlayerParsers.probe(null) }
        val p =
            PlayerParsers.probe(
                parse(
                    """{"durationSec":-5,"videoCodec":"h 264","container":"${"x".repeat(40)}","audioCodec":7,
                       "videoHeight":-1,"playMethod":"maybe","reason":"  vcodec=hevc\u202e ",
                       "audio":[{"index":"1"},{"index":-2},{"index":5,"language":"not a lang!","title":"Commentary","channels":2.5}],
                       "subtitles":[]}""",
                ),
            )
        assertEquals(0.0, p.durationSec)
        assertEquals("", p.videoCodec)
        assertEquals("", p.container)
        assertEquals("", p.audioCodec)
        assertEquals(0, p.videoHeight)
        assertNull(p.playMethod)
        assertEquals("vcodec=hevc", p.reason)
        assertEquals(1, p.audio.size)
        assertNull(p.audio[0].language)
        assertEquals("Commentary", p.audio[0].title)
        assertEquals(0, p.audio[0].channels)
    }

    @Test
    fun `track arrays must be arrays`() {
        assertFailsWith<ApiException.Protocol> { PlayerParsers.probe(parse("""{"audio":{"index":1}}""")) }
    }

    @Test
    fun `sidecars skip rows without index or format`() {
        val list =
            PlayerParsers.sidecars(
                parse(
                    """[{"index":1,"format":"srt","language":"pt-BR","path":"a/b.srt"},{"format":"vtt"},{"index":2},
                        {"index":3,"format":"VTT"},"junk"]""",
                ),
            )
        assertEquals(listOf(1, 3), list.map { it.index })
        assertEquals("pt-BR", list[0].language)
        assertEquals("vtt", list[1].format)
        assertEquals("", list[1].path)
        assertTrue(PlayerParsers.sidecars(JsonNull).isEmpty())
    }

    @Test
    fun `online subtitles accept both envelopes and validate ids`() {
        val wrapped =
            PlayerParsers.onlineSubtitles(
                parse(
                    """{"results":[{"id":"12","forced":true,"hearingImpaired":true,"primaryFormat":".ASS"},
                       {"id":"../x"},{"id":"ok-1","language":"en"}]}""",
                ),
            )
        assertEquals(listOf("12", "ok-1"), wrapped.map { it.id })
        assertTrue(wrapped[0].forced && wrapped[0].hearingImpaired)
        assertEquals(".ass", wrapped[0].primaryFormat)
        assertEquals(1, PlayerParsers.onlineSubtitles(parse("""[{"id":"9"}]""")).size)
        assertTrue(PlayerParsers.onlineSubtitles(parse("""{"results":null}""")).isEmpty())
    }
}
