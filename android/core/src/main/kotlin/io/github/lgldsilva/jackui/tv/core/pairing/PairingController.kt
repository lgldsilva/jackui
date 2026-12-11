package io.github.lgldsilva.jackui.tv.core.pairing

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.DeviceDescriptor
import io.github.lgldsilva.jackui.tv.core.api.DevicePairingApi
import io.github.lgldsilva.jackui.tv.core.api.PairedDevice
import io.github.lgldsilva.jackui.tv.core.api.PairingOffer
import io.github.lgldsilva.jackui.tv.core.api.PairingPoll
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/** Pairing screen state. */
sealed interface PairingState {
    data object Idle : PairingState

    data object Starting : PairingState

    /** Show [userCode] and a QR of [verificationUrl]; [retrying] after a failed poll. */
    data class AwaitingApproval(
        val userCode: String,
        val verificationUrl: String,
        val secondsRemaining: Int,
        val retrying: Boolean = false,
        /** This code replaces one the server burnt while finishing an approval ([PairingPoll.Spent]): approve again. */
        val renewedAfterSpent: Boolean = false,
    ) : PairingState

    data object Approved : PairingState

    data object Expired : PairingState

    data object Denied : PairingState

    /** The server kept failing to finish approvals ([PairingController.MAX_SPENT_RENEWALS] fresh codes burnt): ask for a new code. */
    data object Spent : PairingState

    /** [error] is an [ApiException] for server/network failures, anything else for a local failure (e.g. saving the key). */
    data class Failed(
        val error: Exception,
    ) : PairingState
}

/**
 * Drives the device-code flow: start → poll at the server's interval (RFC 8628
 * `slow_down` adds 5 s; transient errors back off exponentially up to
 * [MAX_BACKOFF_MS] without giving up before the code expires) → hand the
 * approved device to [onApproved] (which persists it) → [PairingState.Approved].
 *
 * Time comes from coroutine `delay` plus [nowMs] (monotonic), so tests run on
 * virtual time.
 */
class PairingController(
    private val api: DevicePairingApi,
    private val scope: CoroutineScope,
    private val nowMs: () -> Long,
) {
    private val _state = MutableStateFlow<PairingState>(PairingState.Idle)
    val state: StateFlow<PairingState> = _state.asStateFlow()
    private var job: Job? = null
    private var activeServer: ServerUrl? = null

    /** The live offer: kept across [pause] so resuming polls the SAME code. */
    private var offer: PairingOffer? = null
    private var deadline = 0L

    /** Fresh codes fetched after [PairingPoll.Spent] in this attempt (kept across [pause], like [offer]). */
    private var renewals = 0

    /** Starts (or restarts) pairing against [server]; cancels any previous attempt. */
    fun start(
        server: ServerUrl,
        device: DeviceDescriptor,
        onApproved: suspend (PairedDevice) -> Unit,
    ) = start(server, { device }, onApproved)

    /** As above, reading the device identity inside the attempt (so [cancel] also stops that read). */
    fun start(
        server: ServerUrl,
        device: suspend () -> DeviceDescriptor,
        onApproved: suspend (PairedDevice) -> Unit,
    ) {
        job?.cancel()
        activeServer = server
        offer = null
        renewals = 0
        _state.value = PairingState.Starting
        job = scope.launch { run(server, device, onApproved) }
    }

    /**
     * Re-entering the screen (activity recreation, back from background):
     * keep a running attempt, resume polling a paused, unexpired code, and
     * only otherwise ask for a new code — each new code holds one of the
     * server's few pending pairings per IP for 10 minutes.
     */
    fun ensureStarted(
        server: ServerUrl,
        device: suspend () -> DeviceDescriptor,
        onApproved: suspend (PairedDevice) -> Unit,
    ) {
        if (activeServer == server && job?.isActive == true) return
        val paused = offer?.takeIf { activeServer == server && deadline > nowMs() }
        if (paused == null) return start(server, device, onApproved)
        job = scope.launch { awaitApproval(server, paused, device, onApproved) }
    }

    /** Stops polling but keeps the code (app in background); [ensureStarted] resumes it. */
    fun pause() {
        job?.cancel()
        job = null
    }

    /** Stops and forgets the attempt; the pending code just expires server-side. */
    fun cancel() {
        pause()
        activeServer = null
        offer = null
        renewals = 0
        _state.value = PairingState.Idle
    }

    private suspend fun run(
        server: ServerUrl,
        device: suspend () -> DeviceDescriptor,
        onApproved: suspend (PairedDevice) -> Unit,
    ) {
        val started = requestOffer(server, device) ?: return
        adopt(started)
        awaitApproval(server, started, device, onApproved)
    }

    private fun adopt(started: PairingOffer) {
        offer = started
        deadline = nowMs() + started.expiresInSeconds * 1000L
    }

    /** `/device/start`, retrying transient failures (429 = too many pending codes, 5xx, network) a few times. */
    @Suppress("TooGenericExceptionCaught") // a failed device-id read must surface on screen
    private suspend fun requestOffer(
        server: ServerUrl,
        device: suspend () -> DeviceDescriptor,
    ): PairingOffer? {
        var backoff = 0L
        repeat(START_ATTEMPTS) { attempt ->
            try {
                return api.startPairing(server, device())
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (e !is ApiException || !e.transient || attempt == START_ATTEMPTS - 1) {
                    _state.value = PairingState.Failed(e)
                    return null
                }
                backoff = nextBackoff(backoff, START_RETRY_MS)
                delay(backoff)
            }
        }
        return null
    }

    /**
     * Polls [first] to a terminal answer. A [PairingPoll.Spent] code (the server
     * burnt it finishing an approval) is replaced by a fresh one right away, at
     * most [MAX_SPENT_RENEWALS] times per attempt — each needs a new approval,
     * so this never loops on its own; past that the viewer asks for a new code.
     */
    private suspend fun awaitApproval(
        server: ServerUrl,
        first: PairingOffer,
        device: suspend () -> DeviceDescriptor,
        onApproved: suspend (PairedDevice) -> Unit,
    ) {
        var current = first
        while (true) {
            val final = pollOffer(server, current, renewed = renewals > 0)
            this.offer = null
            if (final.getOrNull() != PairingPoll.Spent) {
                _state.value = finish(final, onApproved)
                return
            }
            if (renewals == MAX_SPENT_RENEWALS) {
                _state.value = PairingState.Spent
                return
            }
            renewals++
            _state.value = PairingState.Starting
            current = requestOffer(server, device) ?: return
            adopt(current)
        }
    }

    private suspend fun pollOffer(
        server: ServerUrl,
        offer: PairingOffer,
        renewed: Boolean,
    ): Result<PairingPoll> {
        val deadline = this.deadline
        _state.value =
            PairingState.AwaitingApproval(offer.userCode, offer.verificationUrl, secondsLeft(deadline), renewedAfterSpent = renewed)
        return coroutineScope {
            val ticker = launch { tick(deadline) }
            poll(server, offer, deadline).also { ticker.cancel() }
        }
    }

    @Suppress("TooGenericExceptionCaught") // a failed save must surface on screen, not crash the scope
    private suspend fun finish(
        final: Result<PairingPoll>,
        onApproved: suspend (PairedDevice) -> Unit,
    ): PairingState {
        val poll = final.getOrElse { return PairingState.Failed(it as Exception) }
        return when (poll) {
            is PairingPoll.Approved -> {
                try {
                    onApproved(poll.device)
                    PairingState.Approved
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    PairingState.Failed(e)
                }
            }

            PairingPoll.Denied -> {
                PairingState.Denied
            }

            else -> {
                PairingState.Expired
            }
        }
    }

    private suspend fun tick(deadline: Long) {
        while (isActiveAwaiting()) {
            val remaining = secondsLeft(deadline)
            _state.update { s -> if (s is PairingState.AwaitingApproval) s.copy(secondsRemaining = remaining) else s }
            delay(TICK_MS)
        }
    }

    private fun isActiveAwaiting(): Boolean = _state.value is PairingState.AwaitingApproval

    /** Polls until a terminal answer (or [PairingPoll.Expired] at the deadline); failure = non-transient error. */
    private suspend fun poll(
        server: ServerUrl,
        offer: PairingOffer,
        deadline: Long,
    ): Result<PairingPoll> {
        var interval = offer.intervalSeconds * 1000L
        var backoff = 0L
        while (true) {
            val remaining = deadline - nowMs()
            if (remaining <= 0) return Result.success(PairingPoll.Expired)
            delay(minOf(if (backoff > 0) backoff else interval, remaining))
            if (deadline - nowMs() <= 0) return Result.success(PairingPoll.Expired)
            val result =
                try {
                    api.pollPairing(server, offer.deviceCode)
                } catch (e: ApiException) {
                    if (!e.transient) return Result.failure(e)
                    backoff = nextBackoff(backoff, interval)
                    setRetrying(true)
                    continue
                }
            backoff = 0
            setRetrying(false)
            when (result) {
                PairingPoll.Pending -> Unit
                is PairingPoll.SlowDown -> interval = maxOf(interval + SLOW_DOWN_STEP_MS, (result.intervalSeconds ?: 0) * 1000L)
                else -> return Result.success(result)
            }
        }
    }

    private fun setRetrying(retrying: Boolean) {
        _state.update { s -> if (s is PairingState.AwaitingApproval) s.copy(retrying = retrying) else s }
    }

    private fun secondsLeft(deadline: Long): Int = ((deadline - nowMs()).coerceAtLeast(0) / 1000L).toInt()

    companion object {
        const val TICK_MS = 1000L
        const val SLOW_DOWN_STEP_MS = 5000L
        const val MAX_BACKOFF_MS = 60_000L
        const val START_ATTEMPTS = 3
        const val START_RETRY_MS = 2_500L

        /** Fresh codes fetched on their own after [PairingPoll.Spent] before leaving it to the viewer. */
        const val MAX_SPENT_RENEWALS = 2

        internal fun nextBackoff(
            previous: Long,
            interval: Long,
        ): Long = if (previous == 0L) minOf(interval * 2, MAX_BACKOFF_MS) else minOf(previous * 2, MAX_BACKOFF_MS)
    }
}
