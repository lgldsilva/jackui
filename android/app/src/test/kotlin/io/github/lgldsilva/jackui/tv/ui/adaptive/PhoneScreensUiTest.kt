package io.github.lgldsilva.jackui.tv.ui.adaptive

import androidx.activity.ComponentActivity
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.test.TouchInjectionScope
import androidx.compose.ui.test.assertIsNotFocused
import androidx.compose.ui.test.assertWidthIsEqualTo
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipe
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.lgldsilva.jackui.tv.R
import io.github.lgldsilva.jackui.tv.core.api.Favorite
import io.github.lgldsilva.jackui.tv.core.api.LibraryEntry
import io.github.lgldsilva.jackui.tv.core.api.ReleaseQuality
import io.github.lgldsilva.jackui.tv.core.api.SearchCategory
import io.github.lgldsilva.jackui.tv.core.api.SearchResult
import io.github.lgldsilva.jackui.tv.core.api.TorrentDetails
import io.github.lgldsilva.jackui.tv.core.api.TorrentFile
import io.github.lgldsilva.jackui.tv.core.api.TrendingTitle
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsState
import io.github.lgldsilva.jackui.tv.core.catalog.DetailsTarget
import io.github.lgldsilva.jackui.tv.core.catalog.FavoriteState
import io.github.lgldsilva.jackui.tv.core.catalog.FileTree
import io.github.lgldsilva.jackui.tv.core.catalog.HomeState
import io.github.lgldsilva.jackui.tv.core.catalog.PlayRequest
import io.github.lgldsilva.jackui.tv.core.catalog.RowState
import io.github.lgldsilva.jackui.tv.core.catalog.SearchResults
import io.github.lgldsilva.jackui.tv.core.catalog.SearchState
import io.github.lgldsilva.jackui.tv.core.layout.FormFactor
import io.github.lgldsilva.jackui.tv.core.pairing.PairingState
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.session.ProfileAction
import io.github.lgldsilva.jackui.tv.core.session.ProfileChoice
import io.github.lgldsilva.jackui.tv.core.session.ProfileDirectory
import io.github.lgldsilva.jackui.tv.core.session.ProfilePickerState
import io.github.lgldsilva.jackui.tv.ui.PHONE_QUALIFIERS
import io.github.lgldsilva.jackui.tv.ui.clickable
import io.github.lgldsilva.jackui.tv.ui.details.DetailsActions
import io.github.lgldsilva.jackui.tv.ui.details.DetailsContent
import io.github.lgldsilva.jackui.tv.ui.home.HomeActions
import io.github.lgldsilva.jackui.tv.ui.home.HomeContent
import io.github.lgldsilva.jackui.tv.ui.offlineImages
import io.github.lgldsilva.jackui.tv.ui.pairing.PairingActions
import io.github.lgldsilva.jackui.tv.ui.pairing.PairingContent
import io.github.lgldsilva.jackui.tv.ui.pairing.PairingOptions
import io.github.lgldsilva.jackui.tv.ui.profiles.ProfilesContent
import io.github.lgldsilva.jackui.tv.ui.search.SearchActions
import io.github.lgldsilva.jackui.tv.ui.search.SearchContent
import io.github.lgldsilva.jackui.tv.ui.str
import io.github.lgldsilva.jackui.tv.ui.tap
import io.github.lgldsilva.jackui.tv.ui.theme.JackuiTheme
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config

/** Home, Search, Details, Profiles and Pairing on a phone held upright, driven only by touch. */
@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = PHONE_QUALIFIERS)
class PhoneScreensUiTest {
    @get:Rule
    val compose = createAndroidComposeRule<ComponentActivity>()

    private val server = ServerUrl.parseOrNull("https://jackui.example.com")!!
    private val calls = mutableListOf<String>()

    @Before
    fun images() = offlineImages()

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

    @Test
    fun homePostersAreSizedForAPhoneAndOpenOnATap() {
        val opened = mutableListOf<DetailsTarget>()
        val searched = mutableListOf<String>()
        val state =
            HomeState(
                continueWatching = RowState.Loaded((1..6).map { entry(it, "Title $it") }),
                trending = RowState.Loaded(listOf(TrendingTitle(10, "Charlie", "Charlie", 2024, null, "", 7.5, "movie"))),
                favorites = RowState.Loaded(listOf(Favorite("Echo", "%040x".format(3), null, null, 2_000, 4))),
            )
        compose.setContent { JackuiTheme { HomeContent(state, server, HomeActions({ opened += it }, { searched += it }, {})) } }
        // poster column = the phone card width; the first card is not focused on arrival
        compose.clickable("Title 1").assertWidthIsEqualTo(FormFactor.PHONE.dimens.cardWidth).assertIsNotFocused()
        compose.tap("Title 1")
        assertEquals(listOf("Title 1"), opened.map { it.title })
        // the Continue Watching rail scrolls sideways under the finger
        val rail = compose.clickable("Title 1").getUnclippedBoundsInRoot().let { (it.top + it.bottom) / 2 }
        repeat(2) { flingAcross(start = { Offset(width * 0.95f, rail.toPx()) }, end = { Offset(width * 0.05f, rail.toPx()) }) }
        compose.tap("Title 6")
        assertEquals(listOf("Title 1", "Title 6"), opened.map { it.title })
        compose.tap("Charlie")
        assertEquals(1, searched.size)
    }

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

    @Test
    fun searchTypesSubmitsPicksACategoryAndOpensAResultByTouch() {
        val queries = mutableListOf<String>()
        val categories = mutableListOf<SearchCategory>()
        val opened = mutableListOf<DetailsTarget>()
        var submits = 0
        val results = (1..20).map { result("Result $it", it) }
        val state = SearchState("movie", SearchCategory.ALL, SearchResults.Loaded("movie", SearchCategory.ALL, results))
        compose.setContent {
            JackuiTheme {
                SearchContent(
                    state,
                    SearchActions({ queries += it }, { submits++ }, { categories += it }, {}, { opened += it }),
                    null,
                )
            }
        }
        val field = compose.onNode(hasSetTextAction())
        field.assertIsNotFocused()
        // the field spans the phone's width (the buttons sit under it)
        val bounds = field.getUnclippedBoundsInRoot()
        assertTrue(bounds.right - bounds.left > 340.dp)
        field.performClick()
        field.performTextInput("dune")
        assertEquals("dune", queries.last().takeLast(4))
        compose.tap(str(R.string.search_go))
        assertEquals(1, submits)
        // the last chip is off-screen on a phone: the chips row scrolls, and a tap still picks it
        compose.clickable(str(R.string.search_cat_other)).performClick()
        compose.waitForIdle()
        assertEquals(listOf(SearchCategory.OTHER), categories)
        compose.tap("Result 1")
        assertEquals(listOf("Result 1"), opened.map { it.title })
        // results scroll under the finger
        repeat(6) { flingAcross(start = { Offset(centerX, height * 0.95f) }, end = { Offset(centerX, height * 0.45f) }) }
        compose.onNodeWithText("Result 20").assertExists()
    }

    /** A real finger swipe across the screen (not a semantics scroll), from [start] to [end]. */
    private fun flingAcross(
        start: TouchInjectionScope.() -> Offset,
        end: TouchInjectionScope.() -> Offset,
    ) {
        compose.onRoot().performTouchInput { swipe(start(), end(), durationMillis = 300) }
        compose.waitForIdle()
    }

    @Test
    fun detailsPlaysTheDefaultAndAFileByTouch() {
        val hash = "a".repeat(40)
        val target = DetailsTarget("Show S01", "magnet:?xt=urn:btih:$hash", hash, size = 3_000, seeders = 7)
        val files =
            listOf(
                TorrentFile(0, "Show S01/Season 1/E01.mkv", 1_000, true, 1.0),
                TorrentFile(1, "Show S01/Season 1/E02.mkv", 1_000, true, 0.0),
            )
        val details = TorrentDetails(hash, "Show S01", 2_000, files, 3, 7, 0)
        val state = DetailsState.Loaded(details, FileTree.rows(files), files.first(), FavoriteState(isFavorite = false))
        val played = mutableListOf<PlayRequest>()
        val actions =
            DetailsActions(
                { f -> PlayRequest(hash, f?.index ?: 0, "Show S01", target.source, 0.0) },
                { played += it },
                { calls += "favorite" },
                {},
                { calls += "back" },
            )
        compose.setContent { JackuiTheme { DetailsContent(target, state, actions) } }
        compose.clickable(str(R.string.details_watch)).assertIsNotFocused()
        compose.tap(str(R.string.details_watch))
        compose.tap(str(R.string.details_favorite))
        compose.onNodeWithText("E02.mkv").performClick()
        compose.waitForIdle()
        assertEquals(listOf(0, 1), played.map { it.fileIndex })
        assertEquals(listOf("favorite"), calls)
    }

    @Test
    fun profilesPickAndAddByTouch() {
        val picks = mutableListOf<ProfileAction>()
        val choices =
            listOf(
                ProfileChoice(7, "alice", false, onThisTv = true, current = true),
                ProfileChoice(9, "bob", false, onThisTv = true, current = false),
            )
        compose.setContent {
            JackuiTheme {
                ProfilesContent(
                    ProfilePickerState.Loaded(ProfileDirectory(choices, listed = true)),
                    { picks += it },
                    {},
                    { calls += "close" },
                )
            }
        }
        compose.tap("bob")
        compose.tap(str(R.string.profiles_add))
        compose.tap(str(R.string.profiles_back))
        assertEquals(listOf(ProfileAction.of(choices[1]), ProfileAction.Pair), picks)
        assertEquals(listOf("close"), calls)
    }

    @Test
    fun pairingStacksTheQrUnderTheCodeAndANewCodeIsATapAway() {
        val awaiting = PairingState.AwaitingApproval("ABCD-EFGH", "https://jackui.example.com/link?code=ABCD-EFGH", 125)
        var state: PairingState by mutableStateOf(awaiting)
        val actions = PairingActions({ calls += "new" }, {}, { calls += "change" })
        compose.setContent { JackuiTheme { PairingContent(server, state, PairingOptions(), actions) } }
        val code = compose.onNodeWithText("ABCD-EFGH").getUnclippedBoundsInRoot()
        val scan = compose.onNodeWithText(str(R.string.pairing_scan)).getUnclippedBoundsInRoot()
        assertTrue("QR below the code on a phone", scan.top > code.bottom)
        compose.clickable(str(R.string.change_server)).assertIsNotFocused()

        state = PairingState.Spent
        compose.waitForIdle()
        compose.tap(str(R.string.pairing_new_code))
        assertEquals(listOf("new"), calls)
    }
}
