package io.github.lgldsilva.jackui.tv.core.player

/**
 * What this TV can play without the server transcoding, in the server's
 * vocabulary (ffprobe names: `h264`, `hevc`, `matroska`, `eac3`…), so it can be
 * sent verbatim as `?caps=` (`internal/clientcaps`).
 */
data class DeviceCapabilities(
    val containers: Set<String>,
    val videoCodecs: Set<String>,
    val audioCodecs: Set<String>,
    /** Largest decodable frame height per video codec token; a missing codec has no known limit. */
    val maxHeight: Map<String, Int> = emptyMap(),
    /** The ffmpeg audio extension is bundled (DTS/TrueHD/AC3 decoded in software). */
    val ffmpegAudio: Boolean = false,
) {
    /** `?caps=` value: sorted, de-duplicated, comma-separated. */
    fun query(): String = (containers + videoCodecs + audioCodecs).sorted().joinToString(",")

    companion object {
        /**
         * Containers Media3's extractors demux, as ffprobe names the first
         * `format_name` (`mov,mp4,…` → `mov`) plus the aliases the server accepts.
         */
        val CONTAINERS: Set<String> =
            setOf("matroska", "mkv", "webm", "mov", "mp4", "m4v", "mpegts", "avi", "flv", "ogg", "wav", "mp3", "flac", "aac")

        /**
         * Builds the capabilities from raw platform facts, gathered on the device by a
         * [DeviceCapabilitiesProvider]: decoder MIME types (`MediaCodecList`) with their
         * max height, the encodings the audio sink can pass through (HDMI/eARC
         * `AudioCapabilities`), and whether the ffmpeg extension is present.
         */
        const val SOFTWARE_MAX_HEIGHT = 1080

        fun from(
            decoders: Collection<DecoderInfo>,
            passthroughEncodings: Collection<Int>,
            /** Tokens of [CodecTokens.FFMPEG_AUDIO] the bundled ffmpeg extension reports it decodes. */
            ffmpegAudio: Collection<String> = emptyList(),
        ): DeviceCapabilities {
            val video = mutableSetOf<String>()
            val audio = mutableSetOf<String>()
            val maxHeight = mutableMapOf<String, Int>()
            for (d in decoders) {
                val mime = d.mimeType.lowercase()
                CodecTokens.VIDEO[mime]?.let { token ->
                    video += token
                    // A software decoder may list 4K but would stutter there: trust it up to 1080p only.
                    val height = if (d.software) minOf(d.maxHeight, SOFTWARE_MAX_HEIGHT) else d.maxHeight
                    if (height > 0) maxHeight[token] = maxOf(maxHeight[token] ?: 0, height)
                }
                audio += CodecTokens.AUDIO[mime].orEmpty()
            }
            audio += passthroughEncodings.mapNotNull { CodecTokens.PASSTHROUGH[it] }
            val ffmpeg = ffmpegAudio.filter { it in CodecTokens.FFMPEG_AUDIO.keys }
            audio += ffmpeg
            return DeviceCapabilities(CONTAINERS, video, audio, maxHeight, ffmpeg.isNotEmpty())
        }
    }
}

/** One hardware/software decoder the platform reports. */
data class DecoderInfo(
    val mimeType: String,
    /** Upper bound of the decoder's supported heights; 0 = unknown / audio. */
    val maxHeight: Int = 0,
    /** A CPU decoder (`c2.android.*`, `OMX.google.*`, or not hardware-accelerated). */
    val software: Boolean = false,
)

/** Collects [DeviceCapabilities] on the device (`MediaCodecList` + `AudioCapabilities` in the app). */
fun interface DeviceCapabilitiesProvider {
    fun capabilities(): DeviceCapabilities
}

/** MIME type / encoding → ffprobe codec names. */
object CodecTokens {
    val VIDEO: Map<String, String> =
        mapOf(
            "video/avc" to "h264",
            "video/hevc" to "hevc",
            "video/av01" to "av1",
            "video/x-vnd.on2.vp9" to "vp9",
            "video/x-vnd.on2.vp8" to "vp8",
            "video/mp4v-es" to "mpeg4",
            "video/mpeg2" to "mpeg2video",
            "video/3gpp" to "h263",
        )

    private val PCM = setOf("pcm_s16le", "pcm_s24le", "pcm_s32le", "pcm_f32le", "pcm_u8", "pcm_s16be")

    val AUDIO: Map<String, Set<String>> =
        mapOf(
            "audio/mp4a-latm" to setOf("aac"),
            "audio/mpeg" to setOf("mp3"),
            "audio/mpeg-l2" to setOf("mp2"),
            "audio/opus" to setOf("opus"),
            "audio/vorbis" to setOf("vorbis"),
            "audio/flac" to setOf("flac"),
            "audio/alac" to setOf("alac"),
            "audio/ac3" to setOf("ac3"),
            "audio/eac3" to setOf("eac3"),
            "audio/eac3-joc" to setOf("eac3"),
            "audio/vnd.dts" to setOf("dts"),
            "audio/vnd.dts.hd" to setOf("dts"),
            "audio/true-hd" to setOf("truehd"),
            "audio/raw" to PCM,
        )

    /** `android.media.AudioFormat.ENCODING_*` the sink can pass through (values are stable API constants). */
    val PASSTHROUGH: Map<Int, String> =
        mapOf(
            ENCODING_AC3 to "ac3",
            ENCODING_E_AC3 to "eac3",
            ENCODING_E_AC3_JOC to "eac3",
            ENCODING_DTS to "dts",
            ENCODING_DTS_HD to "dts",
            ENCODING_DOLBY_TRUEHD to "truehd",
        )

    /** Audio the optional ffmpeg extension may decode (token → MIME to ask it about). */
    val FFMPEG_AUDIO: Map<String, String> =
        mapOf(
            "ac3" to "audio/ac3",
            "eac3" to "audio/eac3",
            "dts" to "audio/vnd.dts",
            "truehd" to "audio/true-hd",
            "mp2" to "audio/mpeg-L2",
            "flac" to "audio/flac",
            "alac" to "audio/alac",
            "vorbis" to "audio/vorbis",
            "opus" to "audio/opus",
        )

    const val ENCODING_AC3 = 5
    const val ENCODING_E_AC3 = 6
    const val ENCODING_DTS = 7
    const val ENCODING_DTS_HD = 8
    const val ENCODING_DOLBY_TRUEHD = 14
    const val ENCODING_E_AC3_JOC = 18
}
