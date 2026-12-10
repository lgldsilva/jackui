package io.github.lgldsilva.jackui.tv.platform

import android.content.Context
import android.media.MediaCodecInfo
import android.media.MediaCodecList
import androidx.annotation.OptIn
import androidx.media3.common.AudioAttributes
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.audio.AudioCapabilities
import io.github.lgldsilva.jackui.tv.core.player.CodecTokens
import io.github.lgldsilva.jackui.tv.core.player.DecoderInfo
import io.github.lgldsilva.jackui.tv.core.player.DeviceCapabilities
import io.github.lgldsilva.jackui.tv.core.player.DeviceCapabilitiesProvider

/**
 * Reads what this TV decodes (`MediaCodecList`, with each video decoder's max
 * height) and what its audio output can pass through to an AV receiver / soundbar
 * (`AudioCapabilities`: AC3, E-AC3, DTS, TrueHD over HDMI/eARC). Evaluated on every
 * call: plugging a receiver in changes the answer, and the probe runs once per play.
 */
class AndroidCapabilitiesProvider(
    private val context: Context,
) : DeviceCapabilitiesProvider {
    override fun capabilities(): DeviceCapabilities =
        DeviceCapabilities.from(decoders(), passthrough(context), FfmpegDecoders.available)

    private fun decoders(): List<DecoderInfo> =
        MediaCodecList(MediaCodecList.REGULAR_CODECS)
            .codecInfos
            .filterNot { it.isEncoder }
            .flatMap { info -> info.supportedTypes.map { mime -> DecoderInfo(mime, maxHeight(info, mime)) } }

    private fun maxHeight(
        info: MediaCodecInfo,
        mime: String,
    ): Int =
        try {
            info
                .getCapabilitiesForType(mime)
                .videoCapabilities
                ?.supportedHeights
                ?.upper ?: 0
        } catch (e: IllegalArgumentException) {
            0
        }

    @OptIn(UnstableApi::class)
    private fun passthrough(context: Context): List<Int> {
        val caps = AudioCapabilities.getCapabilities(context, AudioAttributes.DEFAULT, null)
        return CodecTokens.PASSTHROUGH.keys.filter { caps.supportsEncoding(it) }
    }
}

/**
 * The optional `media3-decoder-ffmpeg` extension (bundled only with
 * `-Pjackui.ffmpegAar`), probed by reflection so the default build does not
 * reference it at all.
 */
object FfmpegDecoders {
    val available: Boolean by lazy {
        try {
            Class
                .forName("androidx.media3.decoder.ffmpeg.FfmpegLibrary")
                .getMethod("isAvailable")
                .invoke(null) as? Boolean ?: false
        } catch (
            @Suppress("TooGenericExceptionCaught") e: Exception,
        ) {
            false
        } catch (e: LinkageError) {
            false
        }
    }
}
