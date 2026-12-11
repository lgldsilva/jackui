package io.github.lgldsilva.jackui.tv.ui.search

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.requestFocus
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.ReleaseQuality
import io.github.lgldsilva.jackui.tv.core.api.SearchCategory
import io.github.lgldsilva.jackui.tv.core.api.SearchResult
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.SearchResults
import io.github.lgldsilva.jackui.tv.core.catalog.SearchState
import io.github.lgldsilva.jackui.tv.ui.TV_QUALIFIERS
import io.github.lgldsilva.jackui.tv.ui.clickable
import io.github.lgldsilva.jackui.tv.ui.common.TextButton
import io.github.lgldsilva.jackui.tv.ui.common.rememberInitialFocus
import io.github.lgldsilva.jackui.tv.ui.dpad
import io.github.lgldsilva.jackui.tv.ui.str
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import java.io.IOException

@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = TV_QUALIFIERS)
class SearchUiTest {
    @get:Rule
    val compose = createComposeRule()

    private val categories = mutableListOf<SearchCategory>()
    private val opened = mutableListOf<DetailsTarget>()
    private var submits = 0
    private var retries = 0
    private val actions = SearchActions({}, { submits++ }, { categories += it }, { retries++ }, { opened += it })

    private fun result(
        title: String,
        seeders: Int,
    ) = SearchResult(
        title,
        "tracker",
        "Movies",
        2000,
        1_500_000_000,
        seeders,
        1,
        "magnet:?xt=urn:btih:${title.hashCode()}",
        null,
        null,
        null,
        false,
        ReleaseQuality(resolution = "1080p"),
        true,
        "video",
        false,
        false,
    )

    private val two = listOf(result("Alpha 2024", 10), result("Bravo 2023", 3))
    private val loaded = SearchState("movie", SearchCategory.ALL, SearchResults.Loaded("movie", SearchCategory.ALL, two))

    @Test
    fun fieldFirstThenChipsThenResultsWithTheDpad() {
        compose.setContent { JackuiTheme { SearchContent(loaded, actions, voice = null) } }
        compose.onNode(hasSetTextAction()).assertIsFocused()
        compose.onNodeWithText(str(R.string.search_voice)).assertDoesNotExist()

        compose.dpad(Key.DirectionDown)
        compose.clickable(str(R.string.search_cat_all)).assertIsFocused()
        compose.dpad(Key.DirectionRight)
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf(SearchCategory.MOVIES), categories)

        compose.dpad(Key.DirectionDown)
        compose.clickable("Alpha 2024").assertIsFocused()
        compose.dpad(Key.DirectionDown)
        compose.clickable("Bravo 2023").assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("Bravo 2023"), opened.map { it.title })

        // up from the list lands back on the chip row's last focus
        compose.dpad(Key.DirectionUp)
        compose.dpad(Key.DirectionUp)
        compose.clickable(str(R.string.search_cat_movies)).assertIsFocused()
    }

    @Test
    fun downEntersTheChipsOnTheSelectedCategoryAndPickingOneKeepsTheFocus() {
        var state by mutableStateOf(loaded.copy(category = SearchCategory.SERIES))
        val pick =
            actions.copy(onCategory = {
                categories += it
                state = state.copy(category = it)
            })
        compose.setContent { JackuiTheme { SearchContent(state, pick, voice = null) } }
        compose.dpad(Key.DirectionDown)
        compose.clickable(str(R.string.search_cat_series)).assertIsFocused()

        compose.dpad(Key.DirectionRight)
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf(SearchCategory.MUSIC), categories)
        compose.clickable(str(R.string.search_cat_music)).assertIsFocused()
        compose.dpad(Key.DirectionLeft)
        compose.clickable(str(R.string.search_cat_series)).assertIsFocused()
    }

    @Test
    fun returningFromDetailsFocusesTheResultThatOpenedIt() {
        var onDetails by mutableStateOf(false)
        val open =
            actions.copy(onOpen = {
                opened += it
                onDetails = true
            })
        compose.setContent {
            JackuiTheme {
                val tabs = rememberSaveableStateHolder()
                if (onDetails) {
                    TextButton(str(R.string.details_back), { onDetails = false }, Modifier.focusRequester(rememberInitialFocus()))
                } else {
                    tabs.SaveableStateProvider("search") { SearchContent(loaded, open, voice = null) }
                }
            }
        }
        compose.clickable("Bravo 2023").requestFocus()
        compose.dpad(Key.DirectionCenter)
        compose.dpad(Key.DirectionCenter)
        compose.clickable("Bravo 2023").assertIsFocused()
    }

    @Test
    fun idleLoadingEmptyAndFailedResults() {
        var state by mutableStateOf(SearchState())
        compose.setContent { JackuiTheme { SearchContent(state, actions, voice = null) } }
        compose.onNodeWithText(str(R.string.search_idle)).assertExists()

        state = SearchState("xyz", results = SearchResults.Loading("xyz"))
        compose.onNodeWithText(str(R.string.search_loading, "xyz")).assertExists()

        state = SearchState("xyz", results = SearchResults.Loaded("xyz", SearchCategory.ALL, emptyList()))
        compose.onNodeWithText(str(R.string.search_empty, "xyz")).assertExists()

        state = SearchState("xyz", results = SearchResults.Failed("xyz", ApiException.Http(502, null, null)))
        compose.onNodeWithText(str(R.string.error_server)).assertExists()
        compose.clickable(str(R.string.retry)).requestFocus()
        compose.dpad(Key.DirectionCenter)
        assertEquals(1, retries)
    }

    @Test
    fun searchButtonAndAVoiceSearchThatCannotStart() {
        var launches = 0
        val voice = VoiceSearch(available = true) { launches++ == -1 }
        compose.setContent { JackuiTheme { SearchContent(loaded, actions, voice) } }
        compose.clickable(str(R.string.search_go)).requestFocus()
        compose.dpad(Key.DirectionCenter)
        assertEquals(1, submits)
        compose.dpad(Key.DirectionRight)
        compose.clickable(str(R.string.search_voice)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(1, launches)
        compose.onNodeWithText(str(R.string.search_voice_unavailable)).assertExists()
    }
}
