package io.github.lgldsilva.jackui.tv.core.player

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/**
 * Sends progress saves one at a time on the app scope ([background]): leaving
 * the screen right after a pause or the end must not cancel them. A failure is
 * retried at the next interval; a 403 (e.g. a guest account) stops them for
 * this playback.
 */
internal class Heartbeat(
    private val progress: ProgressTracker,
    private val background: CoroutineScope,
    private val send: suspend (Double, Double) -> Unit,
) {
    private var job: Job? = null

    @Volatile private var off = false

    /** No save in flight and saves still wanted. */
    val idle: Boolean get() = !off && job?.isActive != true

    fun save(point: Pair<Double, Double>) {
        job = background.launch { deliver(point) }
    }

    /** At close: wait for the one in flight (it may fail), then send whatever is still unsent. */
    suspend fun flush() {
        job?.join()
        if (!off && progress.pending()) deliver(progress.take())
    }

    private suspend fun deliver(point: Pair<Double, Double>) {
        try {
            send(point.first, point.second)
        } catch (e: CancellationException) {
            throw e
        } catch (
            @Suppress("TooGenericExceptionCaught") e: Exception,
        ) {
            if (e is ApiException.Http && e.status == HTTP_FORBIDDEN) off = true else progress.failed()
        }
    }

    private companion object {
        const val HTTP_FORBIDDEN = 403
    }
}
