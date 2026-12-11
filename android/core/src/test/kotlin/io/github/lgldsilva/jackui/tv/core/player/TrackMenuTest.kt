package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.api.MediaTrack
import io.github.lgldsilva.jackui.tv.core.api.OnlineSubtitle
import io.github.lgldsilva.jackui.tv.core.api.SidecarSubtitle
import io.github.lgldsilva.jackui.tv.core.catalog.H1
import io.github.lgldsilva.jackui.tv.core.catalog.SERVER
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNull
import kotlin.test.assertTrue

fun track(
    index: Int,
    codec: String = "aac",
    language: String? = null,
    title: String? = null,
    default: Boolean = false,
    channels: Int = 2,
    image: Boolean = false,
    forced: Boolean = false,
) = MediaTrack(index, codec, language, title, default, forced, channels, image)

class PlaybackUrlsTest {
    private val urls = PlaybackUrls(SERVER, H1.uppercase(), 2)

    @Test
    fun `media urls are same-origin and carry no token`() {
        assertEquals("https://jackui.example.com/api/stream/$H1/2", urls.direct())
        assertEquals("https://jackui.example.com/api/stream/hls/$H1/2/index.m3u8?audio=3&playback=pb", urls.hls(3, "pb"))
        assertEquals("https://jackui.example.com/api/stream/hls/$H1/2/index.m3u8?playback=pb", urls.hls(-1, "pb"))
        assertEquals("https://jackui.example.com/api/stream/hls/$H1/2/index.m3u8?playback=pb", urls.hls(null, "pb"))
        assertEquals("https://jackui.example.com/api/stream/subtrack/$H1/2/5", urls.embeddedSubtitle(5))
        assertEquals("https://jackui.example.com/api/stream/sidecar/$H1/7", urls.sidecar(7))
        assertEquals("https://jackui.example.com/api/subtitles/download/123", urls.online("123"))
    }

    @Test
    fun `rejects bad input`() {
        assertFailsWith<IllegalArgumentException> { PlaybackUrls(SERVER, "zz", 0) }
        assertFailsWith<IllegalArgumentException> { PlaybackUrls(SERVER, H1, -1) }
        assertFailsWith<IllegalArgumentException> { urls.online("../x") }
        assertFailsWith<IllegalArgumentException> { urls.hls(null, "bad id") }
    }
}

class TrackMenuTest {
    private val urls = PlaybackUrls(SERVER, H1, 0)

    @Test
    fun `audio labels and initial choice`() {
        val p =
            probe().copy(
                audio =
                    listOf(
                        track(1, "ac3", "eng", channels = 6),
                        track(2, "aac", "por", default = true, channels = 2),
                        track(3, "dts", title = "Commentary"),
                        track(4, "", channels = 0),
                        track(5, "opus", channels = 1),
                        track(6, "eac3", channels = 8),
                        track(7, "flac", channels = 3),
                    ),
            )
        val opts = TrackMenu.audio(p)
        assertEquals(
            listOf("ENG · AC3 5.1", "POR · AAC 2.0", "Commentary", "#4", "OPUS mono", "EAC3 7.1", "FLAC 3ch"),
            opts.map { it.label },
        )
        assertEquals("a:2", TrackMenu.initialAudio(opts, null)!!.id)
        assertEquals("a:3", TrackMenu.initialAudio(opts, "a:3")!!.id)
        assertEquals("a:2", TrackMenu.initialAudio(opts, "a:99")!!.id)
        assertEquals("a:1", TrackMenu.initialAudio(opts.filterNot { it.track.isDefault }, null)!!.id)
        assertNull(TrackMenu.initialAudio(emptyList(), null))
    }

    @Test
    fun `embedded text subtitles only`() {
        val p = probe().copy(subtitles = listOf(track(2, "subrip", "por", forced = true), track(3, "pgs", image = true), track(4, "ass")))
        val subs = TrackMenu.embedded(p, urls)
        assertEquals(listOf("e:2", "e:4"), subs.map { it.id })
        assertEquals("POR", subs[0].label)
        assertTrue(subs[0].forced)
        assertEquals("#2", subs[1].label)
        assertEquals(urls.embeddedSubtitle(2), subs[0].url)
        assertEquals(TrackMenu.MIME_VTT, subs[0].mimeType)
    }

    @Test
    fun `sidecars map formats and skip sub`() {
        val subs =
            TrackMenu.sidecars(
                listOf(
                    SidecarSubtitle(5, "Movie/Subs/pt.srt", "pt", "srt"),
                    SidecarSubtitle(6, "", "en", "vtt"),
                    SidecarSubtitle(7, "", null, "ass"),
                    SidecarSubtitle(8, "x.sub", null, "sub"),
                ),
                urls,
            )
        assertEquals(listOf("pt.srt", "EN", "#7"), subs.map { it.label })
        assertEquals(listOf(TrackMenu.MIME_VTT, TrackMenu.MIME_VTT, TrackMenu.MIME_SSA), subs.map { it.mimeType })
        assertEquals(SubtitleKind.SIDECAR, subs[0].kind)
    }

    @Test
    fun `online results skip ASS and label flags`() {
        val subs =
            TrackMenu.online(
                listOf(
                    OnlineSubtitle("1", "pt-BR", "Movie.2024", 5, hearingImpaired = true, forced = true, primaryFormat = ".srt"),
                    OnlineSubtitle("2", null, null, 0, hearingImpaired = false, forced = false, primaryFormat = ".ass"),
                    OnlineSubtitle("3", null, null, 0, hearingImpaired = false, forced = false, primaryFormat = null),
                ),
                urls,
            )
        assertEquals(listOf("o:1", "o:3"), subs.map { it.id })
        assertEquals("PT-BR · Movie.2024 · forced · SDH", subs[0].label)
        assertEquals("3", subs[1].label)
        assertEquals(urls.online("1"), subs[0].url)
    }

    @Test
    fun `initial subtitle is the saved one`() {
        val subs = TrackMenu.embedded(probe().copy(subtitles = listOf(track(2, "subrip"))), urls)
        assertEquals("e:2", TrackMenu.initialSubtitle(subs, "e:2")!!.id)
        assertNull(TrackMenu.initialSubtitle(subs, TrackMenu.OFF))
        assertNull(TrackMenu.initialSubtitle(subs, null))
    }
}

class ProgressTrackerTest {
    @Test
    fun `heartbeat every interval while playing and moving`() {
        var now = 0L
        val t = ProgressTracker(15_000, 1.0, { now })
        assertTrue(t.sample(1_000, 100_000, playing = true))
        t.take()
        now = 5_000
        assertTrue(!t.sample(6_000, 100_000, playing = true))
        now = 16_000
        assertTrue(t.sample(17_000, 100_000, playing = true))
        t.take()
        now = 40_000
        assertTrue(!t.sample(17_500, 100_000, playing = true)) // barely moved
        assertTrue(!t.sample(30_000, 100_000, playing = false)) // paused
        assertTrue(t.pending())
        assertEquals(30.0 to 100.0, t.take())
        assertTrue(!t.pending())
    }

    @Test
    fun `durations, end and failures`() {
        val t = ProgressTracker(15_000, 1.0, { 0L })
        assertTrue(!t.pending())
        t.fallbackDuration(50.0)
        t.fallbackDuration(-1.0)
        assertEquals(50.0, t.durationSec)
        t.sample(-1, 0, playing = false)
        assertEquals(0.0, t.positionSec)
        t.sample(10_000, 80_000, playing = false)
        t.fallbackDuration(60.0)
        assertEquals(80.0, t.durationSec)
        t.ended()
        assertEquals(80.0, t.positionSec)
        t.take()
        assertTrue(!t.pending())
        t.failed()
        assertTrue(t.pending())
        val unknown = ProgressTracker(1, 1.0, { 0L })
        unknown.sample(5_000, 0, playing = false)
        unknown.ended()
        assertEquals(5.0, unknown.positionSec)
    }

    @Test
    fun `playback result resume rule`() {
        assertEquals(0.0, PlaybackResult(H1, 0, 95.0, 100.0).resumeSeconds)
        assertEquals(40.0, PlaybackResult(H1, 0, 40.0, 100.0).resumeSeconds)
        assertEquals(40.0, PlaybackResult(H1, 0, 40.0, 0.0).resumeSeconds)
    }
}
