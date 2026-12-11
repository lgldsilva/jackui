package io.github.lgldsilva.jackui.tv.ui.home

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.requestFocus
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.Favorite
import io.github.lgldsilva.jackui.tv.core.api.LibraryEntry
import io.github.lgldsilva.jackui.tv.core.api.TrendingTitle
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.HomeRules
import io.github.lgldsilva.jackui.tv.core.catalog.HomeState
import io.github.lgldsilva.jackui.tv.core.catalog.RowState
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.ui.TV_QUALIFIERS
import io.github.lgldsilva.jackui.tv.ui.clickable
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus
import io.github.lgldsilva.jackui.tv.ui.dpad
import io.github.lgldsilva.jackui.tv.ui.offlineImages
import io.github.lgldsilva.jackui.tv.ui.str
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme
import org.junit.Assert.assertEquals
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import java.io.IOException

@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = TV_QUALIFIERS)
class HomeUiTest {
    @get:Rule
    val compose = createComposeRule()

    private val server = ServerUrl.parseOrNull("http://127.0.0.1:9")!!
    private val opened = mutableListOf<DetailsTarget>()
    private val searched = mutableListOf<String>()
    private var retries = 0
    private val actions = HomeActions({ opened += it }, { searched += it }, { retries++ })

    private fun entry(
        id: Int,
        name: String,
    ) = LibraryEntry(
        id,
        "%040x".format(id),
        "magnet:?xt=urn:btih:${"%040x".format(id)}",
        name,
        0,
        0,
        1_000,
        600.0,
        3_600.0,
        "movie",
        false,
        null,
    )

    private fun trending(
        id: Int,
        title: String,
    ) = TrendingTitle(id, title, "$title (original)", 2024, null, "", 7.5, "movie")

    private val loaded =
        HomeState(
            continueWatching = RowState.Loaded(listOf(entry(1, "Alpha"), entry(2, "Bravo"))),
            trending = RowState.Loaded(listOf(trending(10, "Charlie"), trending(11, "Delta"))),
            favorites = RowState.Loaded(listOf(Favorite("Echo", "%040x".format(3), null, null, 2_000, 4))),
        )

    @Before
    fun noNetwork() = offlineImages()

    @Test
    fun dpadMovesWithinAndAcrossRailsAndEachRailRestoresItsCard() {
        compose.setContent { JackuiTheme { HomeContent(loaded, server, actions) } }
        compose.clickable("Alpha").requestFocus()
        compose.dpad(Key.DirectionRight)
        compose.clickable("Bravo").assertIsFocused()

        compose.dpad(Key.DirectionDown)
        compose.dpad(Key.DirectionLeft)
        compose.clickable("Charlie").assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf(HomeRules.searchQuery(trending(10, "Charlie"))), searched)

        // back up: the rail restores the card it last had, not the one above "Charlie"
        compose.dpad(Key.DirectionUp)
        compose.clickable("Bravo").assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("Bravo"), opened.map { it.title })

        compose.dpad(Key.DirectionDown)
        compose.dpad(Key.DirectionDown)
        compose.clickable("Echo").assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("Bravo", "Echo"), opened.map { it.title })
    }

    @Test
    fun returningFromDetailsFocusesTheCardThatOpenedIt() {
        var onDetails by mutableStateOf(false)
        val open =
            actions.copy(onOpen = {
                opened += it
                onDetails = true
            })
        compose.setContent {
            JackuiTheme {
                // what the shell does: the tab's saved state outlives the Details page
                val tabs = rememberSaveableStateHolder()
                if (onDetails) {
                    TextButton(str(R.string.details_back), { onDetails = false }, Modifier.focusRequester(rememberInitialFocus()))
                } else {
                    tabs.SaveableStateProvider("home") { HomeContent(loaded, server, open) }
                }
            }
        }
        compose.clickable("Alpha").requestFocus()
        compose.dpad(Key.DirectionRight)
        compose.dpad(Key.DirectionCenter)
        compose.clickable(str(R.string.details_back)).assertIsFocused()

        compose.dpad(Key.DirectionCenter)
        compose.clickable("Bravo").assertIsFocused()
        assertEquals(listOf("Bravo"), opened.map { it.title })
    }

    @Test
    fun emptyFailedLoadingAndDisabledRails() {
        var state by mutableStateOf(
            HomeState(
                continueWatching = RowState.Loaded(emptyList()),
                trending = RowState.Disabled,
                favorites = RowState.Failed(ApiException.Network(IOException("down"))),
            ),
        )
        compose.setContent { JackuiTheme { HomeContent(state, server, actions) } }
        compose.onNodeWithText(str(R.string.home_continue_empty)).assertExists()
        compose.onNodeWithText(str(R.string.home_trending)).assertDoesNotExist()
        compose.onNodeWithText(str(R.string.error_network)).assertExists()
        compose.clickable(str(R.string.retry)).requestFocus()
        compose.dpad(Key.DirectionCenter)
        assertEquals(1, retries)

        state = HomeState(trending = RowState.Loaded(emptyList()), favorites = RowState.Loaded(emptyList()))
        compose.onNodeWithText(str(R.string.loading)).assertExists()
        compose.onNodeWithText(str(R.string.home_trending_empty)).assertExists()
        compose.onNodeWithText(str(R.string.home_favorites_empty)).assertExists()
    }
}
