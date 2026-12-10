package io.github.lgldsilva.jackui.tv.ui.common

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import io.github.lgldsilva.jackui.tv.core.qr.QrCode

/** Black-on-white QR with a quiet zone; draws nothing if [text] cannot be encoded. */
@Composable
fun QrImage(
    text: String,
    modifier: Modifier = Modifier,
) {
    val matrix = remember(text) { QrCode.encode(text) } ?: return
    Canvas(
        modifier
            .aspectRatio(1f)
            .background(Color.White)
            .padding(16.dp),
    ) {
        val cell = size.minDimension / matrix.size
        for (y in 0 until matrix.size) {
            for (x in 0 until matrix.size) {
                if (matrix.isDark(x, y)) {
                    drawRect(Color.Black, topLeft = Offset(x * cell, y * cell), size = Size(cell, cell))
                }
            }
        }
    }
}
