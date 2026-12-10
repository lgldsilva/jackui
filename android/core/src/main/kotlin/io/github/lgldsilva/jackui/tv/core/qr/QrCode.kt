package io.github.lgldsilva.jackui.tv.core.qr

import com.google.zxing.WriterException
import com.google.zxing.qrcode.decoder.ErrorCorrectionLevel
import com.google.zxing.qrcode.encoder.Encoder

/** A square QR module grid; the UI draws [isDark] cells (plus a quiet zone). */
class QrMatrix(
    val size: Int,
    private val modules: BooleanArray,
) {
    fun isDark(
        x: Int,
        y: Int,
    ): Boolean = modules[y * size + x]
}

object QrCode {
    /** Encodes [text] (the pairing link) at error-correction M; null when it does not fit a QR. */
    fun encode(text: String): QrMatrix? {
        if (text.isEmpty()) return null
        val qr =
            try {
                Encoder.encode(text, ErrorCorrectionLevel.M)
            } catch (e: WriterException) {
                return null
            }
        val m = qr.matrix
        val size = m.width
        val cells = BooleanArray(size * size) { i -> m.get(i % size, i / size).toInt() == 1 }
        return QrMatrix(size, cells)
    }
}
