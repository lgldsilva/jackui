package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.Favorite
import io.github.lgldsilva.jackui.tv.core.api.LibraryEntry
import io.github.lgldsilva.jackui.tv.core.api.SearchResult
import io.github.lgldsilva.jackui.tv.core.api.TorrentDetails
import io.github.lgldsilva.jackui.tv.core.api.TorrentFile
import io.github.lgldsilva.jackui.tv.core.player.PlaybackResult
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/** What Details opens: enough to show a header at once and to ask the server for the file list. */
data class DetailsTarget(
    val title: String,
    /** Magnet or indexer link for `/api/stream/add`. */
    val source: String,
    val infoHash: String?,
    val size: Long = 0,
    val seeders: Int? = null,
    /** File to preselect (Continue Watching's last file). */
    val preferredFile: Int? = null,
    val resumeSeconds: Double = 0.0,
    /** Hint from the search enrichment until the favorites list answers. */
    val favoriteHint: Boolean = false,
    /**
     * Rebuilt from saved state with a bare magnet: read the active torrent
     * first, so `stream/add` doesn't replace the library's portable magnet.
     */
    val restored: Boolean = false,
) {
    companion object {
        fun from(r: SearchResult): DetailsTarget? {
            val source = r.source ?: return null
            return DetailsTarget(r.title, source, r.infoHash, r.size, r.seeders, favoriteHint = r.isFavorited)
        }

        fun from(e: LibraryEntry): DetailsTarget =
            DetailsTarget(
                title = e.name,
                source = e.magnet.ifBlank { bareMagnet(e.infoHash) },
                infoHash = e.infoHash,
                size = e.totalSize,
                preferredFile = HomeRules.playFileIndex(e),
                resumeSeconds = if (HomeRules.isUnfinished(e)) e.resumeSeconds else 0.0,
            )

        fun from(f: Favorite): DetailsTarget? {
            val source = f.magnet?.takeIf { it.isNotBlank() } ?: f.infoHash?.let(::bareMagnet) ?: return null
            return DetailsTarget(f.displayName, source, f.infoHash, f.totalSize, f.seeders, favoriteHint = true)
        }

        fun bareMagnet(infoHash: String): String = "magnet:?xt=urn:btih:$infoHash"
    }
}

/** What the player (slice 3) is asked to open. */
data class PlayRequest(
    val infoHash: String,
    val fileIndex: Int,
    val title: String,
    val magnet: String,
    /** Resume position; 0 = from the start. */
    val startSeconds: Double,
    /**
     * Rebuilt from saved state (process death): Details never activated the
     * torrent this time, so the player may have to (see `PlaybackPreparer`).
     */
    val restored: Boolean = false,
) {
    /** Same file: a restored copy (bare magnet) still names the same playback. */
    fun sameFile(other: PlayRequest): Boolean = infoHash.equals(other.infoHash, ignoreCase = true) && fileIndex == other.fileIndex
}

data class FavoriteState(
    val isFavorite: Boolean,
    val busy: Boolean = false,
    val error: Throwable? = null,
)

sealed interface DetailsState {
    data object Loading : DetailsState

    data class Failed(
        val error: Throwable,
    ) : DetailsState

    data class Loaded(
        val details: TorrentDetails,
        val rows: List<FileRow>,
        /** The file "Watch" plays by default (null: torrent without files). */
        val defaultFile: TorrentFile?,
        val favorite: FavoriteState,
        /** Where the player left off in this visit (wins over the target's resume point). */
        val lastPlayed: PlaybackResult? = null,
    ) : DetailsState
}

/**
 * Details of one torrent: header from the [target] at once, then the file
 * list (`/api/stream/add`), the favorite flag (from the favorites list, by
 * info hash) and favorite/unfavorite.
 */
class DetailsController(
    private val repo: CatalogRepository,
    private val scope: CoroutineScope,
    val target: DetailsTarget,
) {
    private val _state = MutableStateFlow<DetailsState>(DetailsState.Loading)
    val state: StateFlow<DetailsState> = _state.asStateFlow()
    private var loadJob: Job? = null
    private var favoriteJob: Job? = null

    /** Names the user's favorites use for this torrent (the web stores the search title OR the torrent name). */
    private var favoriteNames: List<String> = emptyList()

    fun load() {
        loadJob?.cancel()
        favoriteJob?.cancel()
        _state.value = DetailsState.Loading
        loadJob =
            scope.launch {
                val details =
                    attempt { details() }.getOrElse {
                        _state.value = DetailsState.Failed(it)
                        return@launch
                    }
                val favorite = FavoriteState(isFavorite = target.favoriteHint)
                _state.value =
                    DetailsState.Loaded(
                        details = details,
                        rows = FileTree.rows(details.files),
                        defaultFile = FileTree.defaultFile(details.files, target.preferredFile, details.primaryFile),
                        favorite = favorite,
                    )
                attempt { repo.favorites() }.onSuccess { list ->
                    favoriteNames = list.filter { it.infoHash == details.infoHash }.map { it.name }
                    updateLoaded { it.copy(favorite = it.favorite.copy(isFavorite = favoriteNames.isNotEmpty())) }
                }
            }
    }

    private suspend fun details(): TorrentDetails {
        val hash = target.infoHash
        if (target.restored && hash != null) {
            try {
                return repo.activeTorrent(hash)
            } catch (e: ApiException.Http) {
                if (e.status != HTTP_NOT_FOUND) throw e
            }
        }
        return repo.torrentDetails(target.source, target.infoHash)
    }

    fun toggleFavorite() {
        val loaded = _state.value as? DetailsState.Loaded ?: return
        if (loaded.favorite.busy || loadJob?.isActive == true) return
        val add = !loaded.favorite.isFavorite
        updateLoaded { it.copy(favorite = it.favorite.copy(busy = true, error = null)) }
        favoriteJob =
            scope.launch {
                val d = loaded.details
                val result =
                    attempt {
                        if (add) {
                            repo.addFavorite(d.name, d.infoHash, favoriteMagnet(d.infoHash))
                            favoriteNames = listOf(d.name)
                        } else {
                            favoriteNames.ifEmpty { listOf(d.name) }.forEach { repo.removeFavorite(it) }
                            favoriteNames = emptyList()
                        }
                    }
                updateLoaded {
                    val fav = result.fold({ FavoriteState(isFavorite = add) }, { e -> it.favorite.copy(busy = false, error = e) })
                    it.copy(favorite = fav)
                }
            }
    }

    /**
     * Back from the player: "Resume" now points at where the viewer stopped
     * (or restarts a file watched to the end), without re-adding the torrent.
     */
    fun applyPlayback(result: PlaybackResult) {
        updateLoaded { loaded ->
            if (result.infoHash != loaded.details.infoHash) return@updateLoaded loaded
            val played = loaded.details.files.firstOrNull { it.index == result.fileIndex }
            loaded.copy(lastPlayed = result, defaultFile = played ?: loaded.defaultFile)
        }
    }

    /** "Watch" on [file] (null = the default file). Null while not loaded / no files. */
    fun playRequest(file: TorrentFile? = null): PlayRequest? {
        val loaded = _state.value as? DetailsState.Loaded ?: return null
        val chosen = file ?: loaded.defaultFile ?: return null
        val last = loaded.lastPlayed
        // Rows without a tracked file (old library entries) resume on the default file.
        val resumeFile = last?.fileIndex ?: target.preferredFile ?: loaded.defaultFile?.index
        val resumeAt = last?.resumeSeconds ?: target.resumeSeconds
        val resume = if (chosen.index == resumeFile) resumeAt else 0.0
        val d = loaded.details
        return PlayRequest(d.infoHash, chosen.index, d.displayName, favoriteMagnet(d.infoHash), resume)
    }

    /** A magnet is portable; an indexer link expires — fall back to the bare-hash magnet (server resolves it). */
    private fun favoriteMagnet(infoHash: String): String =
        target.source.takeIf { it.startsWith("magnet:", ignoreCase = true) } ?: DetailsTarget.bareMagnet(infoHash)

    private fun updateLoaded(change: (DetailsState.Loaded) -> DetailsState.Loaded) {
        _state.update { if (it is DetailsState.Loaded) change(it) else it }
    }

    @Suppress("TooGenericExceptionCaught") // network + session storage failures become screen state
    private suspend fun <T> attempt(block: suspend () -> T): Result<T> =
        try {
            Result.success(block())
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Result.failure(e)
        }
}

private const val HTTP_NOT_FOUND = 404
