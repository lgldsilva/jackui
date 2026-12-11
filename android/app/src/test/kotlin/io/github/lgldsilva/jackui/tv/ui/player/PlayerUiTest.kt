package io.github.lgldsilva.jackui.tv.ui.player

import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performKeyInput
import androidx.compose.ui.test.pressKey
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.core.api.MediaTrack
import io.github.lgldsilva.jackui.tv.core.player.AudioOption
import io.github.lgldsilva.jackui.tv.core.player.PlayMode
import io.github.lgldsilva.jackui.tv.core.player.PlaybackSession
import io.github.lgldsilva.jackui.tv.core.player.SubtitleKind
import io.github.lgldsilva.jackui.tv.core.player.SubtitleOption
import io.github.lgldsilva.jackui.tv.core.player.TracksState
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config

/** Remote-only navigation of the player overlays (D-pad key events, no touch). */
@OptIn(ExperimentalTestApi::class)
@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = "en-rUS-w960dp-h540dp-land-television")
class PlayerUiTest {
    @get:Rule
    val compose = createComposeRule()

    private fun audio(
        index: Int,
        lang: String,
        ordinal: Int,
    ) = AudioOption(MediaTrack(index, "aac", lang, null, false, false, 2, false), ordinal)

    private val sub = SubtitleOption("e:3", SubtitleKind.EMBEDDED, "ENG", "eng", "https://s/api/x", "text/vtt")

    @Test
    fun audioPanelStartsOnTheCurrentTrackAndSelectsWithTheDpad() {
        val picked = mutableListOf<AudioOption>()
        val tracks = TracksState(audio = listOf(audio(1, "eng", 0), audio(2, "por", 1)), selectedAudio = audio(1, "eng", 0))
        compose.setContent { JackuiTheme { AudioPanel(tracks, onSelect = { picked += it }) } }
        compose.waitForIdle()
        compose.onNodeWithText("ENG · AAC 2.0").assertIsFocused()
        compose.onRoot().performKeyInput {
            pressKey(Key.DirectionDown)
            pressKey(Key.DirectionCenter)
        }
        compose.waitForIdle()
        assertEquals(listOf(2), picked.map { it.track.index })
    }

    @Test
    fun subtitlePanelOffIsFocusedAndOnlineSearchIsReachable() {
        val picked = mutableListOf<SubtitleOption?>()
        var searched = 0
        compose.setContent {
            JackuiTheme {
                SubtitlePanel(
                    TracksState(subtitles = listOf(sub)),
                    onSelect = { picked += it },
                    onSearchOnline = { searched++ },
                )
            }
        }
        compose.waitForIdle()
        compose.onNodeWithText("Off").assertIsFocused()
        compose.onRoot().performKeyInput {
            pressKey(Key.DirectionDown)
            pressKey(Key.DirectionCenter)
        }
        compose.waitForIdle()
        assertEquals(listOf(sub), picked)
        compose.onRoot().performKeyInput {
            pressKey(Key.DirectionDown)
            pressKey(Key.DirectionCenter)
        }
        compose.waitForIdle()
        assertEquals(1, searched)
    }

    @Test
    fun hudButtonsAreDpadReachable() {
        val seeks = mutableListOf<Long>()
        var toggles = 0
        val focus = FocusRequester()
        val session = PlaybackSession(1, PlayMode.HLS, "vcodec=hevc", "https://s/x.m3u8", 0, null)
        val model =
            HudModel("Movie", session, playing = true, buffering = false, positionMs = 61_000, durationMs = 600_000, scrubTargetMs = null)
        compose.setContent {
            JackuiTheme { PlayerHud(model, HudActions({ toggles++ }, { seeks += it }, {}, {}), focus) }
        }
        compose.runOnIdle { focus.requestFocus() }
        compose.onNodeWithText("Pause").assertIsFocused()
        compose.onNodeWithText("Transcoding on the server (vcodec=hevc)").assertExists()
        compose.onRoot().performKeyInput {
            pressKey(Key.DirectionCenter)
            pressKey(Key.DirectionRight)
            pressKey(Key.DirectionCenter)
            pressKey(Key.DirectionLeft)
            pressKey(Key.DirectionLeft)
            pressKey(Key.DirectionCenter)
        }
        compose.waitForIdle()
        assertEquals(1, toggles)
        assertEquals(listOf(SHORT_SEEK, -SHORT_SEEK), seeks)
    }
}
