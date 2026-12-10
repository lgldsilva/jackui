package io.github.lgldsilva.jackui.tv.core.catalog

import java.util.Locale

/** Locale-independent formatting for card / details metadata. */
object Formats {
    private val UNITS = listOf("B", "KB", "MB", "GB", "TB")
    private const val STEP = 1024.0
    private const val SECONDS_PER_MINUTE = 60
    private const val SECONDS_PER_HOUR = 3600

    /** 1536 → "1.5 KB"; 0 / negative (unknown) → null. */
    fun bytes(size: Long): String? {
        if (size <= 0) return null
        var value = size.toDouble()
        var unit = 0
        while (value >= STEP && unit < UNITS.lastIndex) {
            value /= STEP
            unit++
        }
        return if (unit == 0) "$size B" else String.format(Locale.ROOT, "%.1f %s", value, UNITS[unit])
    }

    /** 3723.9 → "1:02:03", 65 → "1:05". */
    fun clock(seconds: Double): String {
        val total = seconds.coerceAtLeast(0.0).toLong()
        val h = total / SECONDS_PER_HOUR
        val m = (total % SECONDS_PER_HOUR) / SECONDS_PER_MINUTE
        val s = total % SECONDS_PER_MINUTE
        return if (h > 0) String.format(Locale.ROOT, "%d:%02d:%02d", h, m, s) else String.format(Locale.ROOT, "%d:%02d", m, s)
    }
}
