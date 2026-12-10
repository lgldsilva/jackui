package io.github.lgldsilva.jackui.tv.core.discovery

import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.flowOf
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class ServerDiscoveryTest {
    @Test
    fun `txt url wins when valid`() {
        val s = DiscoveredService("JackUI", "10.0.0.2", 8989, mapOf("url" to "https://jackui.example.com", "path" to "/"))
        assertEquals("https://jackui.example.com", s.toServer()!!.url.value)
    }

    @Test
    fun `invalid txt url falls back to host and port`() {
        listOf("javascript:x", "http://u:p@evil", "http://a\n.com").forEach { bad ->
            val s = DiscoveredService("JackUI", "10.0.0.2", 8989, mapOf("url" to bad))
            assertEquals("http://10.0.0.2:8989", s.toServer()!!.url.value, bad)
        }
    }

    @Test
    fun `ipv6, trailing dot and name sanitizing`() {
        assertEquals("http://[fd00::1]:8989", DiscoveredService("x", "fd00::1", 8989).toServer()!!.url.value)
        assertEquals("http://[fd00::2]:1", DiscoveredService("x", "[fd00::2]", 1).toServer()!!.url.value)
        assertEquals("http://box.local", DiscoveredService("x", "box.local.", 80).toServer()!!.url.value)
        assertEquals("Sala", DiscoveredService("\u202ESa\u0000la ", "h", 1).toServer()!!.name)
        assertEquals("h", DiscoveredService("\u200B", "h", 1).toServer()!!.name)
        assertEquals(64, DiscoveredService("n".repeat(200), "h", 1).toServer()!!.name.length)
    }

    @Test
    fun `garbage records are dropped`() {
        assertNull(DiscoveredService("x", "h", 0).toServer())
        assertNull(DiscoveredService("x", "h", 70000).toServer())
        assertNull(DiscoveredService("x", " ", 80).toServer())
        assertNull(DiscoveredService("x", "a b", 80).toServer())
    }

    @Test
    fun `servers are validated, deduped and sorted`() =
        runTest {
            val d =
                ServerDiscovery {
                    flowOf(
                        listOf(
                            DiscoveredService("b", "10.0.0.3", 1),
                            DiscoveredService("A", "10.0.0.2", 1),
                            DiscoveredService("dup", "10.0.0.2", 1),
                            DiscoveredService("bad", "", 1),
                        ),
                        listOf(DiscoveredService("b", "10.0.0.3", 1), DiscoveredService("A", "10.0.0.2", 1)),
                    )
                }
            val out = d.servers().toList()
            assertEquals(1, out.size, "identical consecutive lists collapse")
            assertEquals(listOf("A", "b"), out.single().map { it.name })
            assertEquals(emptyList(), noDiscovery.servers().first())
        }
}
