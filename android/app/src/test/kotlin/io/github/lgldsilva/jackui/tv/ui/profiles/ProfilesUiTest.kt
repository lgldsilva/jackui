package io.github.lgldsilva.jackui.tv.ui.profiles

import androidx.activity.ComponentActivity
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.session.ProfileAction
import io.github.lgldsilva.jackui.tv.core.session.ProfileChoice
import io.github.lgldsilva.jackui.tv.core.session.ProfileDirectory
import io.github.lgldsilva.jackui.tv.core.session.ProfilePickerState
import io.github.lgldsilva.jackui.tv.ui.TV_QUALIFIERS
import io.github.lgldsilva.jackui.tv.ui.clickable
import io.github.lgldsilva.jackui.tv.ui.dpad
import io.github.lgldsilva.jackui.tv.ui.press
import io.github.lgldsilva.jackui.tv.ui.str
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config

@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = TV_QUALIFIERS)
class ProfilesUiTest {
    @get:Rule
    val compose = createAndroidComposeRule<ComponentActivity>()

    private val picks = mutableListOf<ProfileAction>()
    private val calls = mutableListOf<String>()
    private val choices =
        listOf(
            ProfileChoice(7, "alice", false, onThisTv = true, current = true),
            ProfileChoice(9, "bob", true, onThisTv = true, current = false),
            ProfileChoice(11, "carol", null, onThisTv = true, current = false),
            ProfileChoice(12, "eve", false, onThisTv = false, current = false),
        )

    private fun show(initial: ProfilePickerState): (ProfilePickerState) -> Unit {
        var state by mutableStateOf(initial)
        compose.setContent {
            JackuiTheme { ProfilesContent(state, { picks += it }, onRetry = { calls += "retry" }, onClose = { calls += "close" }) }
        }
        return { state = it }
    }

    @Test
    fun theCurrentProfileIsFocusedFirstAndDownWalksTheRows() {
        show(ProfilePickerState.Loaded(ProfileDirectory(choices, listed = true)))
        compose.clickable(str(R.string.profiles_current, "alice")).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        compose.dpad(Key.DirectionDown)
        compose.clickable(str(R.string.profiles_pin, "bob")).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        compose.press(listOf(Key.DirectionDown, Key.DirectionCenter))
        compose.clickable("carol").assertIsFocused()
        compose.press(listOf(Key.DirectionDown, Key.DirectionCenter))
        compose.clickable(str(R.string.profiles_pair, "eve")).assertIsFocused()
        compose.press(listOf(Key.DirectionDown, Key.DirectionCenter))
        compose.clickable(str(R.string.profiles_add)).assertIsFocused()
        assertEquals(
            listOf(ProfileAction.Stay, ProfileAction.Switch(9), ProfileAction.Switch(11), ProfileAction.Pair, ProfileAction.Pair),
            picks,
        )
        compose.press(listOf(Key.DirectionRight, Key.DirectionCenter))
        assertEquals(listOf("close"), calls)
    }

    @Test
    fun backClosesThePicker() {
        show(ProfilePickerState.Loading)
        compose.onNodeWithText(str(R.string.loading)).assertExists()
        compose.runOnUiThread { compose.activity.onBackPressedDispatcher.onBackPressed() }
        compose.waitForIdle()
        assertEquals(listOf("close"), calls)
    }

    @Test
    fun anUnreachableServerShowsTheStoredProfiles() {
        val dir = ProfileDirectory(choices.take(2).map { it.copy(hasPin = null) }, listed = false, error = ApiException.Unauthorized())
        show(ProfilePickerState.Loaded(dir))
        compose.onNodeWithText(str(R.string.profiles_local_only, str(R.string.error_unauthorized))).assertExists()
        compose.clickable(str(R.string.profiles_current, "alice")).assertIsFocused()
        compose.press(listOf(Key.DirectionDown, Key.DirectionCenter))
        assertEquals(listOf<ProfileAction>(ProfileAction.Switch(9)), picks)
    }

    @Test
    fun aLocalStorageFailureFocusesRetry() {
        val update = show(ProfilePickerState.Loaded(ProfileDirectory(emptyList(), listed = true)))
        compose.clickable(str(R.string.profiles_add)).assertIsFocused()
        update(ProfilePickerState.Failed(IllegalStateException("keystore busy")))
        compose.onNodeWithText(str(R.string.error_local)).assertExists()
        compose.clickable(str(R.string.retry)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        compose.onNodeWithText(str(R.string.profiles_add)).assertDoesNotExist()
        assertEquals(listOf("retry"), calls)
    }
}
