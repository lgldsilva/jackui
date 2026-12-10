package io.github.lgldsilva.jackui.tv.core.setup

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.discovery.DiscoveredService
import io.github.lgldsilva.jackui.tv.core.discovery.ServerDiscovery
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.server.ServerUrlError
import io.github.lgldsilva.jackui.tv.core.session.FakeProbe
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import java.io.IOException
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class ServerSetupControllerTest {
    private val probe = FakeProbe()
    private val found = MutableStateFlow<List<DiscoveredService>>(emptyList())
    private var collectors = 0
    private val discovery =
        ServerDiscovery {
            collectors++
            found
        }

    @Test
    fun `invalid input is reported without network`() =
        runTest {
            val c = ServerSetupController(probe, discovery, backgroundScope)
            c.onInputChange("ftp://x")
            c.connectInput { error("must not connect") }
            assertEquals(SetupError.InvalidUrl(ServerUrlError.UNSUPPORTED_SCHEME), c.state.value.error)
            c.onInputChange("x".repeat(5000))
            assertNull(c.state.value.error)
            assertEquals(ServerUrl.MAX_LENGTH, c.state.value.input.length)
        }

    @Test
    fun `manual connect probes status and auth`() =
        runTest {
            val c = ServerSetupController(probe, discovery, backgroundScope)
            c.onInputChange("192.168.0.100:8989")
            val got = CompletableDeferred<ConnectedServer>()
            c.connectInput { got.complete(it) }
            assertTrue(c.state.value.connecting)
            runCurrent()
            val s = got.await()
            assertEquals("http://192.168.0.100:8989", s.url.value)
            assertTrue(s.authEnabled)
            assertFalse(c.state.value.connecting)
        }

    @Test
    fun `unreachable server keeps the form`() =
        runTest {
            probe.failure = ApiException.Network(IOException("refused"))
            val c = ServerSetupController(probe, discovery, backgroundScope)
            c.onInputChange("10.0.0.9:1")
            c.connectInput { error("no") }
            runCurrent()
            assertIs<SetupError.Unreachable>(c.state.value.error)
            assertFalse(c.state.value.connecting)
        }

    @Test
    fun `a failed save is reported, not thrown`() =
        runTest {
            val c = ServerSetupController(probe, discovery, backgroundScope)
            c.onInputChange("10.0.0.9:1")
            c.connectInput { error("disk full") }
            runCurrent()
            assertIs<IllegalStateException>(assertIs<SetupError.Local>(c.state.value.error).error)
            assertFalse(c.state.value.connecting)
        }

    @Test
    fun `discovery lists servers and stops after connecting`() =
        runTest {
            val c = ServerSetupController(probe, discovery, backgroundScope)
            c.startDiscovery()
            c.startDiscovery() // idempotent
            runCurrent()
            assertEquals(1, collectors)
            assertTrue(c.state.value.discovering)
            found.value = listOf(DiscoveredService("JackUI", "10.0.0.2", 8989))
            runCurrent()
            val server =
                c.state.value.discovered
                    .single()
            var connected: ConnectedServer? = null
            c.connect(server.url) { connected = it }
            c.connect(server.url) { error("second attempt while connecting is ignored") }
            runCurrent()
            assertEquals(server.url, connected?.url)
            assertFalse(c.state.value.discovering)
            c.stopDiscovery()
        }
}
