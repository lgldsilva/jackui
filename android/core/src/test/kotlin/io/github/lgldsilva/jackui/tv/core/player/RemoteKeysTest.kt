package io.github.lgldsilva.jackui.tv.core.player

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class RemoteKeysTest {
    @Test
    fun `d-pad drives playback only while the HUD is hidden`() {
        assertEquals(PlayerCommand.SCRUB_BACK, RemoteKeys.command(RemoteKeys.DPAD_LEFT, hudVisible = false))
        assertEquals(PlayerCommand.SCRUB_FORWARD, RemoteKeys.command(RemoteKeys.DPAD_RIGHT, hudVisible = false))
        assertEquals(PlayerCommand.TOGGLE_PLAY, RemoteKeys.command(RemoteKeys.DPAD_CENTER, hudVisible = false))
        assertEquals(PlayerCommand.SHOW_HUD, RemoteKeys.command(RemoteKeys.DPAD_DOWN, hudVisible = false))
        assertNull(RemoteKeys.command(RemoteKeys.DPAD_LEFT, hudVisible = true))
        assertNull(RemoteKeys.command(RemoteKeys.ENTER, hudVisible = true))
        assertNull(RemoteKeys.command(4242, hudVisible = false))
    }

    @Test
    fun `media keys work everywhere`() {
        for (hud in listOf(true, false)) {
            assertEquals(PlayerCommand.TOGGLE_PLAY, RemoteKeys.command(RemoteKeys.MEDIA_PLAY_PAUSE, hud))
            assertEquals(PlayerCommand.PLAY, RemoteKeys.command(RemoteKeys.MEDIA_PLAY, hud))
            assertEquals(PlayerCommand.PAUSE, RemoteKeys.command(RemoteKeys.MEDIA_PAUSE, hud))
            assertEquals(PlayerCommand.JUMP_FORWARD, RemoteKeys.command(RemoteKeys.MEDIA_FAST_FORWARD, hud))
            assertEquals(PlayerCommand.JUMP_BACK, RemoteKeys.command(RemoteKeys.BUTTON_L1, hud))
            assertEquals(PlayerCommand.SUBTITLE_PANEL, RemoteKeys.command(RemoteKeys.CAPTIONS, hud))
            assertEquals(PlayerCommand.AUDIO_PANEL, RemoteKeys.command(RemoteKeys.MEDIA_AUDIO_TRACK, hud))
            assertEquals(PlayerCommand.EXIT, RemoteKeys.command(RemoteKeys.MEDIA_STOP, hud))
        }
        assertTrue(RemoteKeys.isScrubKey(RemoteKeys.DPAD_LEFT) && RemoteKeys.isScrubKey(RemoteKeys.DPAD_RIGHT))
        assertFalse(RemoteKeys.isScrubKey(RemoteKeys.DPAD_UP))
    }

    @Test
    fun `holding accelerates, release seeks once, bounds are kept`() {
        val s = Scrubber()
        assertNull(s.release())
        assertEquals(70_000, s.move(forward = true, repeatCount = 0, currentMs = 60_000, durationMs = 600_000))
        assertEquals(100_000, s.move(forward = true, repeatCount = 10, currentMs = 60_000, durationMs = 600_000))
        assertEquals(160_000, s.move(forward = true, repeatCount = 30, currentMs = 60_000, durationMs = 600_000))
        assertEquals(160_000, s.targetMs)
        assertEquals(160_000, s.release())
        assertNull(s.targetMs)
        assertEquals(0, s.move(forward = false, repeatCount = 0, currentMs = 3_000, durationMs = 0))
        s.release()
        assertEquals(20_000, s.move(forward = true, repeatCount = 0, currentMs = 15_000, durationMs = 20_000))
    }

    @Test
    fun `errors map to a recovery`() {
        assertEquals(PlaybackFailure.AUTH, PlaybackErrors.classify(PlaybackErrors.IO_BAD_HTTP_STATUS, 401))
        assertEquals(PlaybackFailure.AUTH, PlaybackErrors.classify(PlaybackErrors.IO_BAD_HTTP_STATUS, 403))
        assertEquals(PlaybackFailure.NETWORK, PlaybackErrors.classify(PlaybackErrors.IO_BAD_HTTP_STATUS, 502))
        assertEquals(PlaybackFailure.NETWORK, PlaybackErrors.classify(PlaybackErrors.IO_BAD_HTTP_STATUS, 429))
        assertEquals(PlaybackFailure.OTHER, PlaybackErrors.classify(PlaybackErrors.IO_BAD_HTTP_STATUS, 404))
        assertEquals(PlaybackFailure.OTHER, PlaybackErrors.classify(PlaybackErrors.IO_BAD_HTTP_STATUS, null))
        assertEquals(PlaybackFailure.DECODER, PlaybackErrors.classify(3003, null))
        assertEquals(PlaybackFailure.DECODER, PlaybackErrors.classify(4003, null))
        assertEquals(PlaybackFailure.DECODER, PlaybackErrors.classify(5001, null))
        for (code in listOf(1002, 1003, 2000, 2001, 2002)) assertEquals(PlaybackFailure.NETWORK, PlaybackErrors.classify(code, null))
        assertEquals(PlaybackFailure.OTHER, PlaybackErrors.classify(2005, null))
        assertEquals(PlaybackFailure.OTHER, PlaybackErrors.classify(6000, null))
    }
}
