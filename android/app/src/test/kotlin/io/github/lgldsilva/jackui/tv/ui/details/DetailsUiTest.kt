package io.github.lgldsilva.jackui.tv.ui.details

import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.TorrentDetails
import io.github.lgldsilva.jackui.tv.core.api.TorrentFile
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsState
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.FavoriteState
import io.github.lgldsilva.jackui.tv.core.catalog.FileTree
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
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
import java.io.IOException

@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = TV_QUALIFIERS)
class DetailsUiTest {
    @get:Rule
    val compose = createComposeRule()

    private val hash = "a".repeat(40)
    private val target = DetailsTarget("Show S01", "magnet:?xt=urn:btih:$hash", hash, size = 3_000, seeders = 7)
    private val calls = mutableListOf<String>()
    private val played = mutableListOf<PlayRequest>()

    private fun resumeAt(file: TorrentFile?): Double = if (file == null) 75.0 else 0.0

    private fun request(file: TorrentFile?) = PlayRequest(hash, file?.index ?: 0, "Show S01", target.source, resumeAt(file))

    private val actions =
        DetailsActions(::request, { played += it }, { calls += "favorite" }, { calls += "retry" }, { calls += "back" })

    private fun loaded(
        files: List<TorrentFile>,
        favorite: FavoriteState = FavoriteState(isFavorite = false),
    ): DetailsState.Loaded {
        val details = TorrentDetails(hash, "Show S01", files.sumOf { it.size }, files, 3, 7, 0)
        return DetailsState.Loaded(details, FileTree.rows(files), files.firstOrNull(), favorite)
    }

    private val episodes =
        listOf(
            TorrentFile(0, "Show S01/Season 1/E01.mkv", 1_000, true, 1.0),
            TorrentFile(1, "Show S01/Season 1/E02.mkv", 1_000, true, 0.0),
            TorrentFile(2, "Show S01/Extras/notes.txt", 10, false, 0.0),
        )

    @Test
    fun loadingFocusesBack() {
        compose.setContent { JackuiTheme { DetailsContent(target, DetailsState.Loading, actions) } }
        compose.onNodeWithText(str(R.string.details_loading)).assertExists()
        compose.clickable(str(R.string.details_back)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("back"), calls)
    }

    @Test
    fun failureFocusesRetryAndRightReachesBack() {
        compose.setContent { JackuiTheme { DetailsContent(target, DetailsState.Failed(ApiException.Network(IOException("x"))), actions) } }
        compose.onNodeWithText(str(R.string.error_network)).assertExists()
        compose.clickable(str(R.string.retry)).assertIsFocused()
        compose.press(listOf(Key.DirectionCenter, Key.DirectionRight, Key.DirectionCenter))
        assertEquals(listOf("retry", "back"), calls)
    }

    @Test
    fun loadedFocusesResumeThenFavoriteThenTheFileTree() {
        compose.setContent { JackuiTheme { DetailsContent(target, loaded(episodes), actions) } }
        compose.onNodeWithText("Season 1", substring = true).assertExists()
        compose.onNodeWithText(str(R.string.details_on_server), substring = true).assertExists()
        val resume = str(R.string.details_resume, "1:15")
        compose.clickable(resume).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf(request(null)), played)

        compose.dpad(Key.DirectionRight)
        compose.clickable(str(R.string.details_favorite)).assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(listOf("favorite"), calls)

        // folders are headers, not stops; FileTree sorts "Extras" before "Season 1"
        compose.dpad(Key.DirectionDown)
        compose.clickable("notes.txt").assertIsFocused()
        compose.press(listOf(Key.DirectionDown, Key.DirectionDown))
        compose.clickable("E02.mkv").assertIsFocused()
        compose.dpad(Key.DirectionCenter)
        assertEquals(1, played.last().fileIndex)
    }

    @Test
    fun aTorrentWithoutFilesStillGivesTheRemoteAFocus() {
        val state = loaded(emptyList(), FavoriteState(isFavorite = true, error = ApiException.Http(500, null, null)))
        val none = actions.copy(playRequest = { null })
        compose.setContent { JackuiTheme { DetailsContent(target, state, none) } }
        compose.onNodeWithText(str(R.string.details_no_files)).assertExists()
        compose.onNodeWithText(str(R.string.details_watch)).assertDoesNotExist()
        compose.onNodeWithText(str(R.string.details_favorite_failed, str(R.string.error_server))).assertExists()
        compose.clickable(str(R.string.details_unfavorite)).assertIsFocused()
    }
}
