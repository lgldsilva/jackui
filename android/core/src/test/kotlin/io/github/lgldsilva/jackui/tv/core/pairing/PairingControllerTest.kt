package io.github.lgldsilva.jackui.tv.core.pairing

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.DeviceDescriptor
import io.github.lgldsilva.jackui.tv.core.api.DevicePairingApi
import io.github.lgldsilva.jackui.tv.core.api.DeviceSession
import io.github.lgldsilva.jackui.tv.core.api.PairedDevice
import io.github.lgldsilva.jackui.tv.core.api.PairingOffer
import io.github.lgldsilva.jackui.tv.core.api.PairingPoll
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import java.io.IOException
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class PairingControllerTest {
    private val server = ServerUrl.parseOrNull("http://10.0.0.2:8989")!!
    private val device = DeviceDescriptor("tv", "Sala", "Shield")
    private val paired = PairedDevice("jkd", 1, "tv", DeviceSession("a", 1, "m", 1, null))

    private class FakeApi(
        val offer: PairingOffer = PairingOffer("dc", "ABCD-EFGH", "http://10.0.0.2:8989/link?code=ABCD-EFGH", 60, 5),
    ) : DevicePairingApi {
        val startFailures = ArrayDeque<ApiException?>() // null = this start succeeds
        var starts = 0
        val script = ArrayDeque<Any>() // PairingPoll or ApiException
        val pollTimes = mutableListOf<Long>()
        var clock: () -> Long = { 0 }

        override suspend fun startPairing(
            server: ServerUrl,
            device: DeviceDescriptor,
        ): PairingOffer {
            starts++
            startFailures.removeFirstOrNull()?.let { throw it }
            return offer
        }

        override suspend fun pollPairing(
            server: ServerUrl,
            deviceCode: String,
        ): PairingPoll {
            pollTimes += clock()
            return when (val next = script.removeFirstOrNull() ?: PairingPoll.Pending) {
                is ApiException -> throw next
                else -> next as PairingPoll
            }
        }
    }

    private fun TestScope.controller(api: FakeApi): PairingController {
        api.clock = { testScheduler.currentTime }
        return PairingController(api, backgroundScope) { testScheduler.currentTime }
    }

    @Test
    fun `polls at the server interval and completes on approval`() =
        runTest {
            val api = FakeApi()
            api.script.addAll(listOf(PairingPoll.Pending, PairingPoll.Pending, PairingPoll.Approved(paired)))
            val c = controller(api)
            val saved = mutableListOf<PairedDevice>()
            c.start(server, device) { saved += it }
            runCurrent()
            val awaiting = assertIs<PairingState.AwaitingApproval>(c.state.value)
            assertEquals("ABCD-EFGH", awaiting.userCode)
            assertEquals(60, awaiting.secondsRemaining)
            advanceTimeBy(3_000)
            runCurrent()
            assertEquals(57, (c.state.value as PairingState.AwaitingApproval).secondsRemaining)
            advanceTimeBy(20_000)
            assertEquals(PairingState.Approved, c.state.value)
            assertEquals(listOf(5_000L, 10_000L, 15_000L), api.pollTimes)
            assertEquals(listOf(paired), saved)
        }

    @Test
    fun `slow_down widens the interval`() =
        runTest {
            val api = FakeApi()
            api.script.addAll(listOf(PairingPoll.SlowDown(null), PairingPoll.SlowDown(30), PairingPoll.Denied))
            val c = controller(api)
            c.start(server, device) {}
            advanceTimeBy(59_000)
            assertEquals(PairingState.Denied, c.state.value)
            // 5 s → +5 s = 10 s → max(15, 30) = 30 s
            assertEquals(listOf(5_000L, 15_000L, 45_000L), api.pollTimes)
        }

    @Test
    fun `transient errors back off and recover`() =
        runTest {
            val api = FakeApi(PairingOffer("dc", "ABCD-EFGH", "u", 600, 5))
            val net = ApiException.Network(IOException("x"))
            api.script.addAll(listOf(net, net, PairingPoll.Pending, PairingPoll.Approved(paired)))
            val c = controller(api)
            c.start(server, device) {}
            advanceTimeBy(5_001)
            assertTrue((c.state.value as PairingState.AwaitingApproval).retrying)
            advanceTimeBy(100_000)
            assertEquals(PairingState.Approved, c.state.value)
            // 5 s, then backoff 10 s, then 20 s, then interval 5 s
            assertEquals(listOf(5_000L, 15_000L, 35_000L, 40_000L), api.pollTimes)
        }

    @Test
    fun `backoff is capped`() {
        assertEquals(10_000L, PairingController.nextBackoff(0, 5_000))
        assertEquals(60_000L, PairingController.nextBackoff(0, 45_000))
        assertEquals(60_000L, PairingController.nextBackoff(40_000, 5_000))
        assertEquals(40_000L, PairingController.nextBackoff(20_000, 5_000))
    }

    @Test
    fun `expires on the clock even if the server keeps saying pending`() =
        runTest {
            val api = FakeApi(PairingOffer("dc", "ABCD-EFGH", "u", 12, 5))
            val c = controller(api)
            c.start(server, device) {}
            advanceTimeBy(13_000)
            assertEquals(PairingState.Expired, c.state.value)
            assertEquals(listOf(5_000L, 10_000L), api.pollTimes)
        }

    @Test
    fun `expired answer from the server`() =
        runTest {
            val api = FakeApi()
            api.script += PairingPoll.Expired
            val c = controller(api)
            c.start(server, device) {}
            advanceTimeBy(6_000)
            assertEquals(PairingState.Expired, c.state.value)
        }

    @Test
    fun `deadline reached during a long backoff`() =
        runTest {
            val api = FakeApi(PairingOffer("dc", "ABCD-EFGH", "u", 8, 5))
            api.script += ApiException.Network(IOException("x"))
            val c = controller(api)
            c.start(server, device) {}
            advanceTimeBy(20_000)
            assertEquals(PairingState.Expired, c.state.value)
            assertEquals(listOf(5_000L), api.pollTimes)
        }

    @Test
    fun `a spent code is replaced by a new one at once instead of being polled again`() =
        runTest {
            val api = FakeApi(PairingOffer("dc", "ABCD-EFGH", "u", 600, 5))
            api.script.addAll(listOf(PairingPoll.Pending, PairingPoll.Spent))
            val c = controller(api)
            c.start(server, device) {}
            advanceTimeBy(10_001)
            // Polled twice (pending, then the 503); the second offer is shown with the notice, not "retrying".
            assertEquals(listOf(5_000L, 10_000L), api.pollTimes)
            assertEquals(2, api.starts)
            val renewed = assertIs<PairingState.AwaitingApproval>(c.state.value)
            assertTrue(renewed.renewedAfterSpent)
            assertEquals(false, renewed.retrying)
            assertEquals(600, renewed.secondsRemaining)

            // The new code is polled at its own interval and can still be approved.
            api.script += PairingPoll.Approved(paired)
            advanceTimeBy(5_000)
            assertEquals(PairingState.Approved, c.state.value)
            assertEquals(listOf(5_000L, 10_000L, 15_000L), api.pollTimes)
        }

    @Test
    fun `spent codes are renewed a bounded number of times, then a new code is left to the viewer`() =
        runTest {
            val api = FakeApi(PairingOffer("dc", "ABCD-EFGH", "u", 600, 5))
            repeat(PairingController.MAX_SPENT_RENEWALS + 1) { api.script += PairingPoll.Spent }
            val c = controller(api)
            c.start(server, device) {}
            advanceTimeBy(120_000)
            assertEquals(PairingState.Spent, c.state.value)
            assertEquals(PairingController.MAX_SPENT_RENEWALS + 1, api.starts)
            assertEquals(PairingController.MAX_SPENT_RENEWALS + 1, api.pollTimes.size, "no poll after the last spent code")

            // The explicit "New code" starts over with a fresh budget.
            c.start(server, device) {}
            runCurrent()
            assertIs<PairingState.AwaitingApproval>(c.state.value)
            assertEquals(false, (c.state.value as PairingState.AwaitingApproval).renewedAfterSpent)
        }

    @Test
    fun `a spent code whose replacement cannot be fetched fails, and a resumed code renews too`() =
        runTest {
            val api = FakeApi(PairingOffer("dc", "ABCD-EFGH", "u", 600, 5))
            api.script += PairingPoll.Spent
            api.startFailures.addAll(listOf(null, ApiException.Http(400, "deviceId required", null)))
            val c = controller(api)
            val dev: suspend () -> DeviceDescriptor = { device }
            c.ensureStarted(server, dev) {}
            advanceTimeBy(6_000)
            assertEquals(2, api.starts)
            assertIs<ApiException.Http>(assertIs<PairingState.Failed>(c.state.value).error)

            // Paused then resumed: the resumed code's spent answer still asks for a new one.
            val api2 = FakeApi(PairingOffer("dc", "ABCD-EFGH", "u", 600, 5))
            val c2 = controller(api2)
            c2.ensureStarted(server, dev) {}
            advanceTimeBy(1_000)
            c2.pause()
            api2.script += PairingPoll.Spent
            c2.ensureStarted(server, dev) {}
            advanceTimeBy(5_001)
            assertEquals(2, api2.starts)
            assertTrue(assertIs<PairingState.AwaitingApproval>(c2.state.value).renewedAfterSpent)

            // Background and back on the renewed code: the notice stays and the renewal budget is not reset.
            c2.pause()
            c2.ensureStarted(server, dev) {}
            runCurrent()
            assertEquals(2, api2.starts, "same renewed code resumed")
            assertTrue(assertIs<PairingState.AwaitingApproval>(c2.state.value).renewedAfterSpent)
            repeat(PairingController.MAX_SPENT_RENEWALS) { api2.script += PairingPoll.Spent }
            advanceTimeBy(120_000)
            assertEquals(PairingState.Spent, c2.state.value)
            assertEquals(PairingController.MAX_SPENT_RENEWALS + 1, api2.starts)
        }

    @Test
    fun `non transient failures stop`() =
        runTest {
            val api = FakeApi()
            api.script += ApiException.Http(400, "deviceCode required", null)
            val c = controller(api)
            c.start(server, device) {}
            advanceTimeBy(6_000)
            assertIs<ApiException.Http>(assertIs<PairingState.Failed>(c.state.value).error)
        }

    @Test
    fun `transient start failures are retried, then give up`() =
        runTest {
            val api = FakeApi()
            val busy = ApiException.Http(429, "too many pending pairings", null)
            api.startFailures.addAll(listOf(busy, busy))
            val c = controller(api)
            c.start(server, device) {}
            advanceTimeBy(5_001)
            assertEquals(PairingState.Starting, c.state.value)
            advanceTimeBy(10_000)
            assertIs<PairingState.AwaitingApproval>(c.state.value)
            assertEquals(3, api.starts)

            api.startFailures.addAll(listOf(busy, busy, busy))
            c.start(server, device) {}
            advanceTimeBy(60_000)
            assertIs<PairingState.Failed>(c.state.value)

            api.startFailures.add(ApiException.Http(400, "deviceId required", null))
            c.start(server, device) {}
            runCurrent()
            assertIs<PairingState.Failed>(c.state.value)
        }

    @Test
    fun `pause keeps the code and resume polls it, an expired pause gets a new code`() =
        runTest {
            val api = FakeApi()
            val c = controller(api)
            val dev: suspend () -> DeviceDescriptor = { device }
            c.ensureStarted(server, dev) {}
            advanceTimeBy(6_000)
            c.pause()
            advanceTimeBy(20_000)
            assertEquals(1, api.pollTimes.size)
            assertIs<PairingState.AwaitingApproval>(c.state.value)
            c.ensureStarted(server, dev) {}
            runCurrent()
            assertEquals(1, api.starts, "same code resumed")
            assertEquals(34, (c.state.value as PairingState.AwaitingApproval).secondsRemaining)
            advanceTimeBy(5_001)
            assertEquals(2, api.pollTimes.size)

            c.pause()
            advanceTimeBy(60_000) // past the 60 s expiry
            c.ensureStarted(server, dev) {}
            runCurrent()
            assertEquals(2, api.starts, "expired code replaced")
        }

    @Test
    fun `a failed device identity read surfaces as Failed and cancel stops it`() =
        runTest {
            val api = FakeApi()
            val c = controller(api)
            c.start(server, { error("no id") }) {}
            runCurrent()
            assertIs<IllegalStateException>(assertIs<PairingState.Failed>(c.state.value).error)

            c.start(server, {
                kotlinx.coroutines.delay(1_000)
                device
            }) {}
            c.cancel()
            advanceTimeBy(30_000)
            assertEquals(PairingState.Idle, c.state.value)
            assertEquals(0, api.pollTimes.size)
        }

    @Test
    fun `ensureStarted keeps a running attempt for the same server`() =
        runTest {
            val api = FakeApi()
            val c = controller(api)
            var starts = 0
            val dev: suspend () -> DeviceDescriptor = {
                starts++
                device
            }
            c.ensureStarted(server, dev) {}
            advanceTimeBy(1_000)
            c.ensureStarted(server, dev) {}
            assertEquals(1, starts)
            val other = ServerUrl.parseOrNull("http://10.0.0.3:8989")!!
            c.ensureStarted(other, dev) {}
            runCurrent()
            assertEquals(2, starts)
            c.cancel()
            c.ensureStarted(other, dev) {}
            runCurrent()
            assertEquals(3, starts)
        }

    @Test
    fun `a failed save surfaces as Failed`() =
        runTest {
            val api = FakeApi()
            api.script += PairingPoll.Approved(paired)
            val c = controller(api)
            c.start(server, device) { error("disk full") }
            advanceTimeBy(6_000)
            assertIs<IllegalStateException>(assertIs<PairingState.Failed>(c.state.value).error)
        }

    @Test
    fun `cancel stops polling and restart replaces the attempt`() =
        runTest {
            val api = FakeApi()
            val c = controller(api)
            c.start(server, device) {}
            advanceTimeBy(6_000)
            c.cancel()
            assertEquals(PairingState.Idle, c.state.value)
            advanceTimeBy(60_000)
            assertEquals(1, api.pollTimes.size)

            c.start(server, device) {}
            assertEquals(PairingState.Starting, c.state.value)
            c.start(server, device) {}
            advanceTimeBy(5_500)
            assertEquals(2, api.pollTimes.size)
        }
}
