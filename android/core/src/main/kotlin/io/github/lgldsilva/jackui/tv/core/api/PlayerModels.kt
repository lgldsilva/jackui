package io.github.lgldsilva.jackui.tv.core.api

/** One audio or subtitle stream inside the container (`streamer.Track`). */
data class MediaTrack(
    /** Absolute stream index in the container (`-map 0:N`, `/subtrack/.../:track`, HLS `?audio=`). */
    val index: Int,
    val codec: String,
    /** ISO 639-2 from the container tags (e.g. `por`, `eng`), or null. */
    val language: String?,
    val title: String?,
    val isDefault: Boolean,
    val forced: Boolean,
    val channels: Int,
    /** Bitmap subtitle (PGS/VobSub): no WebVTT without OCR. */
    val image: Boolean,
)

/**
 * `GET /api/stream/probe/:hash/:file?caps=` (`handlers.streamProbeResponse`):
 * ffprobe facts plus, when caps were sent, the server's play decision.
 */
data class StreamProbe(
    val audio: List<MediaTrack>,
    val subtitles: List<MediaTrack>,
    /** 0 = unknown (e.g. moov-at-end not downloaded yet). */
    val durationSec: Double,
    /** ffprobe names, lower-case: `h264`, `hevc`, `matroska` (first of `format_name`), `ac3`… */
    val videoCodec: String,
    val container: String,
    val audioCodec: String,
    val videoWidth: Int,
    val videoHeight: Int,
    /** `direct` | `transcode`; null when the server predates caps (issue #201). */
    val playMethod: String?,
    /** First blocking dimension (`container=matroska`, `vcodec=hevc`…) when transcoding. */
    val reason: String?,
)

/** A `.srt`/`.vtt`/`.ass` file shipped next to the video in the torrent (`streamer.SidecarSubtitle`). */
data class SidecarSubtitle(
    /** Torrent file index (for `/api/stream/sidecar/:hash/:index`). */
    val index: Int,
    val path: String,
    val language: String?,
    /** `srt` | `vtt` | `ass` | `ssa` | `sub`. */
    val format: String,
)

/** One OpenSubtitles result (`subtitles.Subtitle`, subset). */
data class OnlineSubtitle(
    /** File id for `/api/subtitles/download/:id` (served as WebVTT). */
    val id: String,
    val language: String?,
    val release: String?,
    val downloads: Int,
    val hearingImpaired: Boolean,
    val forced: Boolean,
    /** Extension of the file the id downloads (`.srt`, `.ass`); null = unknown. */
    val primaryFormat: String?,
)
