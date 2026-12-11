package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.api.StreamProbe
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

fun probe(
    container: String = "matroska",
    video: String = "h264",
    audio: String = "aac",
    height: Int = 1080,
    playMethod: String? = null,
    reason: String? = null,
    duration: Double = 3600.0,
) = StreamProbe(emptyList(), emptyList(), duration, video, container, audio, height * 16 / 9, height, playMethod, reason)

class DeviceCapabilitiesTest {
    @Test
    fun `maps decoders, passthrough and ffmpeg to ffprobe tokens`() {
        val caps =
            DeviceCapabilities.from(
                decoders =
                    listOf(
                        DecoderInfo("video/avc", 1080),
                        DecoderInfo("VIDEO/HEVC", 2160),
                        DecoderInfo("video/hevc", 1080),
                        DecoderInfo("video/av01"),
                        DecoderInfo("video/x-vnd.on2.vp9", 2160, software = true),
                        DecoderInfo("audio/mp4a-latm"),
                        DecoderInfo("audio/raw"),
                        DecoderInfo("image/unknown"),
                    ),
                passthroughEncodings = listOf(CodecTokens.ENCODING_E_AC3_JOC, CodecTokens.ENCODING_DOLBY_TRUEHD, 999),
            )
        assertEquals(setOf("h264", "hevc", "av1", "vp9"), caps.videoCodecs)
        assertEquals(mapOf("h264" to 1080, "hevc" to 2160, "vp9" to 1080), caps.maxHeight) // software VP9: 1080p at most
        assertTrue("aac" in caps.audioCodecs && "pcm_s16le" in caps.audioCodecs)
        assertTrue("eac3" in caps.audioCodecs && "truehd" in caps.audioCodecs)
        assertFalse("dts" in caps.audioCodecs)
        assertFalse(caps.ffmpegAudio)
        assertTrue("matroska" in caps.containers && "mkv" in caps.containers)

        val ff = DeviceCapabilities.from(emptyList(), emptyList(), ffmpegAudio = listOf("dts", "truehd", "bogus"))
        assertTrue(ff.ffmpegAudio)
        assertEquals(setOf("dts", "truehd"), ff.audioCodecs)
        assertFalse(DeviceCapabilities.from(emptyList(), emptyList(), ffmpegAudio = listOf("bogus")).ffmpegAudio)
        assertTrue("dts" in ff.audioCodecs && "truehd" in ff.audioCodecs)
    }

    @Test
    fun `query is sorted and de-duplicated`() {
        val caps = DeviceCapabilities(setOf("mkv", "aac"), setOf("hevc"), setOf("aac", "ac3"))
        assertEquals("aac,ac3,hevc,mkv", caps.query())
    }
}

class PlaybackPlannerTest {
    private val tv = DeviceCapabilities(DeviceCapabilities.CONTAINERS, setOf("h264", "hevc"), setOf("aac", "ac3"), mapOf("hevc" to 1080))

    @Test
    fun `server decision wins when present`() {
        assertEquals(PlaybackDecision(PlayMode.DIRECT, null), PlaybackPlanner.decide(probe(playMethod = "direct"), tv))
        assertEquals(
            PlaybackDecision(PlayMode.HLS, "acodec=dts"),
            PlaybackPlanner.decide(probe(playMethod = "transcode", reason = "acodec=dts"), tv),
        )
        assertEquals("server", PlaybackPlanner.decide(probe(playMethod = "transcode"), tv).reason)
    }

    @Test
    fun `older servers get the same rules locally`() {
        assertEquals(PlayMode.DIRECT, PlaybackPlanner.decide(probe(audio = "ac3"), tv).mode)
        assertEquals("vcodec=av1", PlaybackPlanner.decide(probe(video = "av1"), tv).reason)
        assertEquals("acodec=dts", PlaybackPlanner.decide(probe(audio = "dts"), tv).reason)
        val bare = DeviceCapabilities(emptySet(), emptySet(), emptySet())
        assertEquals("container=matroska", PlaybackPlanner.localReason(probe(), bare))
        assertNull(PlaybackPlanner.localReason(probe(container = "mov", video = "vp9", audio = "opus"), bare))
        assertNull(PlaybackPlanner.localReason(probe(container = "", video = "", audio = ""), bare))
        val aliasOnly = DeviceCapabilities(setOf("mkv"), emptySet(), emptySet())
        assertNull(PlaybackPlanner.localReason(probe(), aliasOnly))
        assertEquals("container=avi", PlaybackPlanner.localReason(probe(container = "avi"), aliasOnly))
    }

    @Test
    fun `a frame taller than the decoder goes to HLS`() {
        val uhd = probe(video = "hevc", height = 2160, playMethod = "direct")
        assertEquals(PlaybackDecision(PlayMode.HLS, "height=2160"), PlaybackPlanner.decide(uhd, tv))
        assertEquals(PlayMode.DIRECT, PlaybackPlanner.decide(probe(height = 2160, playMethod = "direct"), tv).mode)
    }
}
