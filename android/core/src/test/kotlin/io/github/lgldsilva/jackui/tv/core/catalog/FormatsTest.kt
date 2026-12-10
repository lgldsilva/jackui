package io.github.lgldsilva.jackui.tv.core.catalog

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class FormatsTest {
    @Test
    fun bytes() {
        assertNull(Formats.bytes(0))
        assertNull(Formats.bytes(-1))
        assertEquals("512 B", Formats.bytes(512))
        assertEquals("1.5 KB", Formats.bytes(1536))
        assertEquals("1.4 GB", Formats.bytes(1_503_238_554))
        assertEquals("2048.0 TB", Formats.bytes(2048L * 1024 * 1024 * 1024 * 1024))
    }

    @Test
    fun clock() {
        assertEquals("0:00", Formats.clock(-5.0))
        assertEquals("1:05", Formats.clock(65.4))
        assertEquals("1:02:03", Formats.clock(3723.9))
    }
}
