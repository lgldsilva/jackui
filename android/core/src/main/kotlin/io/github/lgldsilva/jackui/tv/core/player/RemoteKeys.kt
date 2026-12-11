package io.github.lgldsilva.jackui.tv.core.player

/** What a remote / gamepad / media key means in the player. */
enum class PlayerCommand {
    TOGGLE_PLAY,
    PLAY,
    PAUSE,
    SCRUB_BACK,
    SCRUB_FORWARD,
    JUMP_BACK,
    JUMP_FORWARD,
    SHOW_HUD,
    AUDIO_PANEL,
    SUBTITLE_PANEL,
    EXIT,
}

/**
 * Key → command. `android.view.KeyEvent.KEYCODE_*` values are stable API
 * constants, mirrored here so the mapping is unit-tested on the JVM. With the
 * HUD hidden the D-pad drives playback (left/right scrub, center toggles);
 * with the HUD shown the D-pad moves focus between its buttons (null = let the
 * focus system have it). Media keys work in both.
 */
object RemoteKeys {
    const val DPAD_UP = 19
    const val DPAD_DOWN = 20
    const val DPAD_LEFT = 21
    const val DPAD_RIGHT = 22
    const val DPAD_CENTER = 23
    const val SPACE = 62
    const val ENTER = 66
    const val MEDIA_PLAY_PAUSE = 85
    const val MEDIA_STOP = 86
    const val MEDIA_NEXT = 87
    const val MEDIA_PREVIOUS = 88
    const val MEDIA_REWIND = 89
    const val MEDIA_FAST_FORWARD = 90
    const val BUTTON_A = 96
    const val BUTTON_L1 = 102
    const val BUTTON_R1 = 103
    const val MEDIA_PLAY = 126
    const val MEDIA_PAUSE = 127
    const val NUMPAD_ENTER = 160
    const val CAPTIONS = 175
    const val MEDIA_AUDIO_TRACK = 222

    private val MEDIA: Map<Int, PlayerCommand> =
        mapOf(
            MEDIA_PLAY_PAUSE to PlayerCommand.TOGGLE_PLAY,
            SPACE to PlayerCommand.TOGGLE_PLAY,
            MEDIA_PLAY to PlayerCommand.PLAY,
            MEDIA_PAUSE to PlayerCommand.PAUSE,
            MEDIA_STOP to PlayerCommand.EXIT,
            MEDIA_REWIND to PlayerCommand.JUMP_BACK,
            MEDIA_PREVIOUS to PlayerCommand.JUMP_BACK,
            BUTTON_L1 to PlayerCommand.JUMP_BACK,
            MEDIA_FAST_FORWARD to PlayerCommand.JUMP_FORWARD,
            MEDIA_NEXT to PlayerCommand.JUMP_FORWARD,
            BUTTON_R1 to PlayerCommand.JUMP_FORWARD,
            CAPTIONS to PlayerCommand.SUBTITLE_PANEL,
            MEDIA_AUDIO_TRACK to PlayerCommand.AUDIO_PANEL,
        )

    private val HIDDEN_HUD: Map<Int, PlayerCommand> =
        mapOf(
            DPAD_LEFT to PlayerCommand.SCRUB_BACK,
            DPAD_RIGHT to PlayerCommand.SCRUB_FORWARD,
            DPAD_CENTER to PlayerCommand.TOGGLE_PLAY,
            ENTER to PlayerCommand.TOGGLE_PLAY,
            NUMPAD_ENTER to PlayerCommand.TOGGLE_PLAY,
            BUTTON_A to PlayerCommand.TOGGLE_PLAY,
            DPAD_UP to PlayerCommand.SHOW_HUD,
            DPAD_DOWN to PlayerCommand.SHOW_HUD,
        )

    fun command(
        keyCode: Int,
        hudVisible: Boolean,
    ): PlayerCommand? = MEDIA[keyCode] ?: if (hudVisible) null else HIDDEN_HUD[keyCode]

    /** Releasing these ends a scrub (the seek is applied once, on key-up). */
    fun isScrubKey(keyCode: Int): Boolean = keyCode == DPAD_LEFT || keyCode == DPAD_RIGHT
}

/**
 * Hold-to-scrub: key repeats move a target position (accelerating the longer
 * the key is held) without seeking; the seek happens once, on release — one
 * request to the server instead of one per repeat (each HLS seek may restart
 * the transcode).
 */
class Scrubber {
    /** Where the playhead will go on release; null when not scrubbing. */
    var targetMs: Long? = null
        private set

    fun move(
        forward: Boolean,
        repeatCount: Int,
        currentMs: Long,
        durationMs: Long,
    ): Long {
        val from = targetMs ?: currentMs
        val step = stepMs(repeatCount)
        val raw = if (forward) from + step else from - step
        val max = if (durationMs > 0) durationMs else Long.MAX_VALUE
        return raw.coerceIn(0, max).also { targetMs = it }
    }

    /** The position to seek to (null if no scrub was in progress). */
    fun release(): Long? = targetMs.also { targetMs = null }

    companion object {
        const val SHORT_MS = 10_000L
        const val LONG_MS = 30_000L
        const val FAST_MS = 60_000L
        private const val LONG_AFTER = 10
        private const val FAST_AFTER = 30

        fun stepMs(repeatCount: Int): Long =
            when {
                repeatCount >= FAST_AFTER -> FAST_MS
                repeatCount >= LONG_AFTER -> LONG_MS
                else -> SHORT_MS
            }
    }
}

/**
 * Media3 `PlaybackException.errorCode` (+ the HTTP status when the cause is an
 * `InvalidResponseCodeException`) → recovery class. The code ranges are
 * Media3's stable public constants.
 */
object PlaybackErrors {
    const val BEHIND_LIVE_WINDOW = 1002
    const val TIMEOUT = 1003
    const val IO_NETWORK_CONNECTION_FAILED = 2001
    const val IO_NETWORK_CONNECTION_TIMEOUT = 2002
    const val IO_BAD_HTTP_STATUS = 2004
    const val IO_UNSPECIFIED = 2000
    const val PARSING_FIRST = 3001
    const val PARSING_LAST = 3004
    const val DECODING_FIRST = 4001
    const val AUDIO_TRACK_LAST = 5003
    private const val HTTP_UNAUTHORIZED = 401
    private const val HTTP_FORBIDDEN = 403
    private const val HTTP_TOO_MANY = 429
    private const val HTTP_SERVER_ERROR = 500

    fun classify(
        errorCode: Int,
        httpStatus: Int?,
    ): PlaybackFailure =
        when {
            httpStatus == HTTP_UNAUTHORIZED || httpStatus == HTTP_FORBIDDEN -> PlaybackFailure.AUTH

            errorCode == IO_BAD_HTTP_STATUS -> httpFailure(httpStatus)

            errorCode in PARSING_FIRST..PARSING_LAST || errorCode in DECODING_FIRST..AUDIO_TRACK_LAST -> PlaybackFailure.DECODER

            errorCode == IO_UNSPECIFIED ||
                errorCode == IO_NETWORK_CONNECTION_FAILED ||
                errorCode == IO_NETWORK_CONNECTION_TIMEOUT ||
                errorCode == BEHIND_LIVE_WINDOW ||
                errorCode == TIMEOUT -> PlaybackFailure.NETWORK

            else -> PlaybackFailure.OTHER
        }

    private fun httpFailure(status: Int?): PlaybackFailure =
        if (status != null && (status >= HTTP_SERVER_ERROR || status == HTTP_TOO_MANY)) PlaybackFailure.NETWORK else PlaybackFailure.OTHER
}
