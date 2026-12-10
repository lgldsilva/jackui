package io.github.lgldsilva.jackui.tv.core.qr

import com.google.zxing.BinaryBitmap
import com.google.zxing.LuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull

class QrCodeTest {
    @Test
    fun `encodes a pairing link that decodes back`() {
        val text = "https://jackui.example.com/link?code=ABCD-EFGH"
        val qr = assertNotNull(QrCode.encode(text))
        assertEquals(text, decode(qr))
    }

    @Test
    fun `empty or oversized input`() {
        assertNull(QrCode.encode(""))
        assertNull(QrCode.encode("x".repeat(5000)))
    }

    private fun decode(qr: QrMatrix): String {
        val scale = 4
        val quiet = 4
        val side = (qr.size + quiet * 2) * scale
        val pixels = ByteArray(side * side) { -1 }
        for (y in 0 until qr.size) {
            for (x in 0 until qr.size) {
                if (!qr.isDark(x, y)) continue
                for (dy in 0 until scale) {
                    for (dx in 0 until scale) pixels[((y + quiet) * scale + dy) * side + (x + quiet) * scale + dx] = 0
                }
            }
        }
        val source =
            object : LuminanceSource(side, side) {
                override fun getRow(
                    y: Int,
                    row: ByteArray?,
                ): ByteArray = pixels.copyOfRange(y * side, (y + 1) * side)

                override fun getMatrix(): ByteArray = pixels
            }
        return QRCodeReader().decode(BinaryBitmap(HybridBinarizer(source))).text
    }
}
