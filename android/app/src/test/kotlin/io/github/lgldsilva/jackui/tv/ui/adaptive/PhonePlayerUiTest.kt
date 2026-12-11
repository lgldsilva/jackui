package io.github.lgldsilva.jackui.tv.ui.adaptive

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.assertIsNotFocused
import androidx.compose.ui.test.click
import androidx.compose.ui.test.doubleClick
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipe
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.MediaTrack
import io.github.lgldsilva.jackui.tv.core.player.AudioOption
import io.github.lgldsilva.jackui.tv.core.player.PlayMode
import io.github.lgldsilva.jackui.tv.core.player.PlaybackSession
import io.github.lgldsilva.jackui.tv.core.player.TracksState
import io.github.lgldsilva.jackui.tv.ui.PHONE_QUALIFIERS
import io.github.lgldsilva.jackui.tv.ui.clickable
import io.github.lgldsilva.jackui.tv.ui.player.AudioPanel
import io.github.lgldsilva.jackui.tv.ui.player.HudActions
import io.github.lgldsilva.jackui.tv.ui.player.HudModel
import io.github.lgldsilva.jackui.tv.ui.player.Panel
import io.github.lgldsilva.jackui.tv.ui.player.PlayerViewState
import io.github.lgldsilva.jackui.tv.ui.player.SHORT_SEEK
import io.github.lgldsilva.jackui.tv.ui.player.TouchPlayerHud
import io.github.lgldsilva.jackui.tv.ui.player.playerTouchGestures
import io.github.lgldsilva.jackui.tv.ui.str
import io.github.lgldsilva.jackui.tv.ui.tap
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config

/** The player's touch controls (phone): buttons, the seek bar (tap / drag / accessibility) and taps on the video. */
@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = PHONE_QUALIFIERS)
class PhonePlayerUiTest {
    @get:Rule
    val compose = createComposeRule()

    private val session = PlaybackSession(1, PlayMode.DIRECT, null, "https://s/x.mp4", 0, null)
    private val calls = mutableListOf<String>()
    private val seeks = mutableListOf<Long>()
    private val seeksTo = mutableListOf<Long>()
    private var pokes = 0
    private val actions =
        HudActions(
            togglePlay = { calls += "toggle" },
            seekBy = { seeks += it },
            openAudio = { calls += "audio" },
            openSubtitles = { calls += "subtitles" },
            seekTo = { seeksTo += it },
            exit = { calls += "exit" },
            poke = { pokes++ },
        )

    private fun track(
        index: Int,
        lang: String,
    ) = MediaTrack(index, "aac", lang, null, false, false, 2, false)

    private fun model(durationMs: Long = 600_000) =
        HudModel("Movie", session, playing = true, buffering = false, positionMs = 60_000, durationMs = durationMs, scrubTargetMs = null)

    private fun showHud(durationMs: Long = 600_000) = compose.setContent { JackuiTheme { TouchPlayerHud(model(durationMs), actions) } }

    @Test
    fun everyControlWorksByTouchAndNothingIsFocused() {
        showHud()
        compose.clickable(str(R.string.player_pause)).assertIsNotFocused()
        compose.tap(str(R.string.player_pause))
        compose.tap(str(R.string.player_back_10))
        compose.tap(str(R.string.player_fwd_10))
        compose.tap(str(R.string.player_audio))
        compose.tap(str(R.string.player_subtitles))
        compose.tap(str(R.string.player_exit))
        assertEquals(listOf("toggle", "audio", "subtitles", "exit"), calls)
        assertEquals(listOf(-SHORT_SEEK, SHORT_SEEK), seeks)
        compose.onNodeWithText("1:00").assertExists()
        compose.onNodeWithText("10:00").assertExists()
    }

    @Test
    fun aTapOnTheSeekBarJumpsThereAndADragSeeksOnRelease() {
        showHud()
        val bar = compose.onNodeWithContentDescription(str(R.string.player_seek))
        bar.performTouchInput { click(percentOffset(0.75f, 0.5f)) }
        compose.waitForIdle()
        assertEquals(1, seeksTo.size)
        assertEquals(450_000.0, seeksTo.single().toDouble(), 2_000.0)

        bar.performTouchInput { swipe(percentOffset(0.1f, 0.5f), percentOffset(0.5f, 0.5f), durationMillis = 400) }
        compose.waitForIdle()
        assertEquals("one seek for the whole drag, on release", 2, seeksTo.size)
        assertEquals(300_000.0, seeksTo.last().toDouble(), 2_000.0)
        assertTrue("the drag keeps the controls up", pokes > 0)

        // the thumb waits on the target instead of snapping back to the (stale) position
        compose.onNodeWithText("5:00").assertExists()
        // accessibility services set the position directly
        bar.performSemanticsAction(SemanticsActions.SetProgress) { it(0.25f) }
        assertEquals(150_000L, seeksTo.last())
    }

    @Test
    fun anUnknownDurationShowsTheBarButDoesNotSeek() {
        showHud(durationMs = 0)
        compose.onNodeWithText("--:--").assertExists()
        compose.onNodeWithContentDescription(str(R.string.player_seek)).performTouchInput { click(percentOffset(0.5f, 0.5f)) }
        compose.waitForIdle()
        assertTrue(seeksTo.isEmpty())
    }

    @Test
    fun tapsOnTheVideoToggleTheControlsCloseAPanelAndDoubleTapsSeek() {
        val view = PlayerViewState()
        compose.setContent {
            JackuiTheme {
                Box(Modifier.fillMaxSize().background(Color.Black).playerTouchGestures(view) { seeks += it })
            }
        }
        val root = compose.onRoot()
        assertTrue(view.hudVisible)
        root.performTouchInput { click(center) }
        compose.mainClock.advanceTimeBy(500)
        compose.waitForIdle()
        assertFalse(view.hudVisible)
        root.performTouchInput { click(center) }
        compose.mainClock.advanceTimeBy(500)
        compose.waitForIdle()
        assertTrue(view.hudVisible)

        view.panel = Panel.AUDIO
        root.performTouchInput { click(center) }
        compose.mainClock.advanceTimeBy(500)
        compose.waitForIdle()
        assertNull(view.panel)
        assertTrue("closing the panel leaves the controls as they were", view.hudVisible)

        root.performTouchInput { doubleClick(percentOffset(0.8f, 0.5f)) }
        compose.waitForIdle()
        root.performTouchInput { doubleClick(percentOffset(0.2f, 0.5f)) }
        compose.waitForIdle()
        assertEquals(listOf(SHORT_SEEK, -SHORT_SEEK), seeks)
    }

    @Test
    fun aTapOnAControlStaysOnItAndKeepsTheControlsUp() {
        val view = PlayerViewState()
        compose.setContent {
            JackuiTheme {
                Box(Modifier.fillMaxSize().playerTouchGestures(view) { seeks += it }) {
                    TouchPlayerHud(model(), HudActions({ calls += "toggle" }, { seeks += it }, {}, {}, poke = { pokes++ }))
                }
            }
        }
        compose.tap(str(R.string.player_fwd_10))
        compose.tap(str(R.string.player_pause))
        compose.mainClock.advanceTimeBy(500)
        compose.waitForIdle()
        assertTrue("a button tap never reaches the video (which would hide the controls)", view.hudVisible)
        assertEquals(listOf(SHORT_SEEK), seeks)
        assertEquals(listOf("toggle"), calls)
        assertEquals("each control bumps the auto-hide timer", 2, pokes)
    }

    @Test
    fun aTrackIsPickedByTouchAndThePanelFitsTheScreen() {
        val picked = mutableListOf<Int>()
        val audio = listOf("eng", "por").mapIndexed { i, lang -> AudioOption(track(i + 1, lang), i) }
        compose.setContent {
            JackuiTheme { AudioPanel(TracksState(audio = audio, selectedAudio = audio[0]), onSelect = { picked += it.track.index }) }
        }
        compose.clickable("ENG · AAC 2.0").assertIsNotFocused()
        compose.tap("POR · AAC 2.0")
        assertEquals(listOf(2), picked)
    }
}
