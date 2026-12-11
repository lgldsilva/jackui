package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.ApiAuth
import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.AuthProvider
import io.github.lgldsilva.jackui.tv.core.api.CatalogApi
import io.github.lgldsilva.jackui.tv.core.api.Favorite
import io.github.lgldsilva.jackui.tv.core.api.LibraryEntry
import io.github.lgldsilva.jackui.tv.core.api.ReleaseQuality
import io.github.lgldsilva.jackui.tv.core.api.SearchCategory
import io.github.lgldsilva.jackui.tv.core.api.SearchResult
import io.github.lgldsilva.jackui.tv.core.api.TorrentDetails
import io.github.lgldsilva.jackui.tv.core.api.TorrentFile
import io.github.lgldsilva.jackui.tv.core.api.TrendingTitle
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.CompletableDeferred

const val H1 = "1111111111111111111111111111111111111111"
const val H2 = "2222222222222222222222222222222222222222"

val SERVER = ServerUrl.parseOrNull("https://jackui.example.com")!!

class FakeAuth(
    var auth: ApiAuth? = ApiAuth(SERVER, "t1"),
    /** What [apiAuth] answers after [invalidate]. */
    var renewed: ApiAuth? = ApiAuth(SERVER, "t2"),
) : AuthProvider {
    var invalidations = 0
    val rejected = mutableListOf<String>()

    override suspend fun apiAuth(): ApiAuth? = auth

    override suspend fun invalidate(rejectedBearer: String) {
        invalidations++
        rejected += rejectedBearer
        auth = renewed
    }
}

/** Each endpoint answers from a programmable handler; [calls] records what was asked. */
class FakeCatalogApi : CatalogApi {
    val calls = mutableListOf<String>()
    val auths = mutableListOf<ApiAuth>()
    var search: suspend (String, SearchCategory) -> List<SearchResult> = { _, _ -> emptyList() }
    var library: suspend () -> List<LibraryEntry> = { emptyList() }
    var trending: suspend () -> List<TrendingTitle> = { emptyList() }
    var favorites: suspend () -> List<Favorite> = { emptyList() }
    var addFavorite: suspend (String) -> Unit = {}
    var removeFavorite: suspend (String) -> Unit = {}
    var details: suspend (String, String?) -> TorrentDetails = { _, h -> details(h ?: H1) }

    override suspend fun search(
        auth: ApiAuth,
        query: String,
        category: SearchCategory,
    ): List<SearchResult> {
        record(auth, "search:$query:$category")
        return search(query, category)
    }

    override suspend fun library(
        auth: ApiAuth,
        limit: Int,
    ): List<LibraryEntry> {
        record(auth, "library:$limit")
        return library()
    }

    override suspend fun trending(auth: ApiAuth): List<TrendingTitle> {
        record(auth, "trending")
        return trending()
    }

    override suspend fun favorites(auth: ApiAuth): List<Favorite> {
        record(auth, "favorites")
        return favorites()
    }

    override suspend fun addFavorite(
        auth: ApiAuth,
        name: String,
        infoHash: String,
        magnet: String,
    ) {
        record(auth, "add:$name:$infoHash:$magnet")
        addFavorite(name)
    }

    override suspend fun removeFavorite(
        auth: ApiAuth,
        name: String,
    ) {
        record(auth, "remove:$name")
        removeFavorite(name)
    }

    var active: suspend (String) -> TorrentDetails = { throw ApiException.Http(404, null, null) }

    override suspend fun activeTorrent(
        auth: ApiAuth,
        infoHash: String,
    ): TorrentDetails {
        record(auth, "active:$infoHash")
        return active(infoHash)
    }

    override suspend fun torrentDetails(
        auth: ApiAuth,
        source: String,
        infoHash: String?,
    ): TorrentDetails {
        record(auth, "details:$source")
        return details(source, infoHash)
    }

    private fun record(
        auth: ApiAuth,
        call: String,
    ) {
        auths += auth
        calls += call
    }
}

/** Suspends until [complete]d: lets a test observe in-flight states. */
class Gate<T> {
    private val d = CompletableDeferred<T>()

    suspend fun await(): T = d.await()

    fun complete(value: T) = d.complete(value)

    fun fail(e: Throwable) = d.completeExceptionally(e)
}

fun result(
    title: String,
    hash: String? = H1,
    magnet: String? = "magnet:?xt=urn:btih:$hash",
    link: String? = null,
    favorited: Boolean = false,
) = SearchResult(
    title = title,
    tracker = "t",
    category = "Movies",
    categoryId = 2000,
    size = 100,
    seeders = 5,
    leechers = 1,
    magnetUri = magnet,
    link = link,
    infoHash = hash,
    publishDate = null,
    cached = false,
    quality = ReleaseQuality(),
    playable = true,
    mediaKind = "video",
    isFavorited = favorited,
    isDownloaded = false,
)

fun entry(
    name: String,
    resume: Double,
    duration: Double,
    last: Int = -1,
    primary: Int = 0,
    hash: String = H1,
    magnet: String = "magnet:?xt=urn:btih:$hash&dn=x",
) = LibraryEntry(1, hash, magnet, name, primary, last, 10, resume, duration, "video", false, null)

fun trending(
    title: String,
    original: String? = null,
    year: Int = 2024,
) = TrendingTitle(1, title, original, year, null, "", 7.0, "movie")

fun favorite(
    name: String,
    hash: String? = H1,
    magnet: String? = null,
) = Favorite(name, hash, magnet, null, 0, null)

fun file(
    index: Int,
    path: String,
    video: Boolean = path.endsWith(".mkv"),
) = TorrentFile(index, path, 10, video, 0.0)

fun details(
    hash: String = H1,
    files: List<TorrentFile> = listOf(file(0, "Pack/a.srt"), file(1, "Pack/b.mkv")),
    primary: Int = 1,
) = TorrentDetails(hash, "Pack", 20, files, 3, 2, primary)
