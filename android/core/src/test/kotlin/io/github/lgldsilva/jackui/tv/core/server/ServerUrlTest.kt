package io.github.lgldsilva.jackui.tv.core.server

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

class ServerUrlTest {
    private fun valid(input: String): ServerUrl = assertNotNull(ServerUrl.parseOrNull(input), "expected valid: $input")

    private fun error(input: String): ServerUrlError = (ServerUrl.parse(input) as ServerUrlResult.Invalid).error

    @Test
    fun `explicit schemes are kept and normalized`() {
        assertEquals("https://jackui.example.com", valid("https://jackui.example.com/").value)
        assertEquals("http://10.0.0.2:8989", valid("  HTTP://10.0.0.2:8989  ").value)
        assertEquals("https://h.example.com/jackui", valid("https://h.example.com/jackui///").value)
    }

    @Test
    fun `scheme-less LAN hosts default to http and public hosts to https`() {
        assertEquals("http://192.168.0.100:8989", valid("192.168.0.100:8989").value)
        assertEquals("http://jackui:8989", valid("jackui:8989").value)
        assertEquals("http://tv.local", valid("tv.local").value)
        assertEquals("http://box.lan:1", valid("box.lan:1").value)
        assertEquals("http://n.home.arpa", valid("n.home.arpa").value)
        assertEquals("http://[fd00::1]:8989", valid("[fd00::1]:8989").value)
        assertEquals("https://jackui.example.com", valid("jackui.example.com").value)
        assertEquals("https://8.8.8.8", valid("8.8.8.8").value)
    }

    @Test
    fun `private ipv4 detection`() {
        listOf("10.1.2.3", "127.0.0.1", "192.168.1.1", "172.16.0.1", "172.31.9.9", "169.254.0.1").forEach {
            assertTrue(ServerUrl.isPrivateIpv4(it), it)
        }
        listOf("172.32.0.1", "11.0.0.1", "192.169.0.1", "1.2.3", "a.b.c.d", "300.1.1.1", "169.253.0.1").forEach {
            assertFalse(ServerUrl.isPrivateIpv4(it), it)
        }
    }

    @Test
    fun `rejections`() {
        assertEquals(ServerUrlError.EMPTY, error("   "))
        assertEquals(ServerUrlError.TOO_LONG, error("https://a.com/" + "x".repeat(ServerUrl.MAX_LENGTH)))
        assertEquals(ServerUrlError.CONTROL_CHARACTERS, error("http://a.com\n/x"))
        assertEquals(ServerUrlError.CONTROL_CHARACTERS, error("http://a.com\r\nHost: evil"))
        assertEquals(ServerUrlError.CONTROL_CHARACTERS, error("http://a\u200B.com"))
        assertEquals(ServerUrlError.CONTROL_CHARACTERS, error("http://a\u202E.com"))
        assertEquals(ServerUrlError.WHITESPACE, error("http://a .com"))
        assertEquals(ServerUrlError.UNSUPPORTED_SCHEME, error("ftp://a.com"))
        assertEquals(ServerUrlError.UNSUPPORTED_SCHEME, error("file:///etc/passwd"))
        assertEquals(ServerUrlError.UNSUPPORTED_SCHEME, error("javascript:alert(1)"))
        assertEquals(ServerUrlError.CREDENTIALS, error("http://user:pw@a.com"))
        assertEquals(ServerUrlError.CREDENTIALS, error("https://good.com@evil.com"))
        assertEquals(ServerUrlError.CREDENTIALS, error("evil@10.0.0.1"))
        assertEquals(ServerUrlError.QUERY_OR_FRAGMENT, error("http://a.com/?x=1"))
        assertEquals(ServerUrlError.QUERY_OR_FRAGMENT, error("http://a.com/#frag"))
        assertEquals(ServerUrlError.MALFORMED, error("http://evil\\@good.com"))
        assertEquals(ServerUrlError.MALFORMED, error("http://"))
        assertEquals(ServerUrlError.MALFORMED, error("http://a.com:99999"))
    }

    @Test
    fun `resolve stays on the same origin`() {
        val base = valid("https://h.example.com/jackui")
        assertEquals("https://h.example.com/jackui/api/x", base.resolve("/api/x").toString())
        assertEquals("https://h.example.com/jackui/link?code=ABCD-EFGH", base.resolve("/link?code=ABCD-EFGH").toString())
        assertNull(base.resolve("api/x"))
        assertNull(base.resolve("//evil.com/x"))
        assertNull(base.resolve("/a\\b"))
        assertNull(base.resolve("/a b"))
        assertNull(base.resolve("/a\nb"))
        assertNull(valid("https://h.example.com").resolve("@evil.com/x"))
    }

    @Test
    fun `equality, cleartext flag and toString`() {
        val a = valid("https://a.com/")
        assertEquals(a, valid("https://a.com"))
        assertEquals(a.hashCode(), valid("https://a.com").hashCode())
        assertFalse(a.equals("https://a.com"))
        assertFalse(a.isCleartext)
        assertTrue(valid("http://a.com").isCleartext)
        assertEquals("https://a.com", a.toString())
    }
}
