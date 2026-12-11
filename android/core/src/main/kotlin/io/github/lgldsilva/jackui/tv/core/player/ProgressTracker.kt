package io.github.lgldsilva.jackui.tv.core.player

import kotlin.math.abs

/**
 * Decides when a progress heartbeat is due: at most every [intervalMs] while
 * playing, at once on pause/stop, and never when the position barely moved
 * since the last one that was sent (a paused or stalled player stays quiet).
 */
class ProgressTracker(
    private val intervalMs: Long,
    private val minDeltaSec: Double,
    private val clock: () -> Long,
) {
    var positionSec: Double = 0.0
        private set
    var durationSec: Double = 0.0
        private set
    private var sentPositionSec: Double? = null
    private var sentAtMs: Long = Long.MIN_VALUE

    /** Records a player sample; true when a periodic heartbeat is due. */
    @Synchronized
    fun sample(
        positionMs: Long,
        durationMs: Long,
        playing: Boolean,
    ): Boolean {
        if (positionMs >= 0) positionSec = positionMs / MS
        if (durationMs > 0) durationSec = durationMs / MS
        return playing && moved() && (sentAtMs == Long.MIN_VALUE || clock() - sentAtMs >= intervalMs)
    }

    /**
     * Starts from the resume point as if it had already been sent: leaving
     * before anything played reports it back unchanged and saves nothing.
     */
    @Synchronized
    fun seed(seconds: Double) {
        positionSec = seconds.coerceAtLeast(0.0)
        sentPositionSec = positionSec
    }

    /** Uses the probe's duration until the player knows the real one. */
    @Synchronized
    fun fallbackDuration(seconds: Double) {
        if (durationSec <= 0 && seconds > 0) durationSec = seconds
    }

    /** The playhead reached the end: report it so the server marks the title watched. */
    @Synchronized
    fun ended() {
        if (durationSec > 0) positionSec = durationSec
    }

    /** True when there is something worth saving now (pause, stop). */
    @Synchronized
    fun pending(): Boolean = positionSec > 0 && moved()

    /** Marks the current position as sent; returns (position, duration) to send. */
    @Synchronized
    fun take(): Pair<Double, Double> {
        sentPositionSec = positionSec
        sentAtMs = clock()
        return positionSec to durationSec
    }

    /** A save failed: retry at the next interval (or pause/stop), never on every tick. */
    @Synchronized
    fun failed() {
        sentPositionSec = null
    }

    private fun moved(): Boolean = sentPositionSec?.let { abs(positionSec - it) >= minDeltaSec } ?: true

    private companion object {
        const val MS = 1000.0
    }
}
