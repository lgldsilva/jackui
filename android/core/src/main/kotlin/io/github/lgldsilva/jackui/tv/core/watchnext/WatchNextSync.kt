package io.github.lgldsilva.jackui.tv.core.watchnext

import io.github.lgldsilva.jackui.tv.core.api.LibraryEntry
import io.github.lgldsilva.jackui.tv.core.catalog.HomeRules
import io.github.lgldsilva.jackui.tv.core.player.PlaybackResult
import io.github.lgldsilva.jackui.tv.core.session.KeyValueStore
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import java.security.SecureRandom
import java.time.OffsetDateTime
import java.time.format.DateTimeParseException
import java.util.Base64

/**
 * Keeps the launcher's Watch Next row in step with Continue Watching:
 * [replaceAll] mirrors the Home rail (the server's view), [onPlayback] updates
 * one title when the player closes, [onSession] clears the row when the
 * profile changes or the TV signs out (another profile must not see it).
 *
 * Never throws: a device without TvProvider (or one that refuses us) turns
 * the feature off for the process ([Result.UNAVAILABLE]); any other failure
 * is reported as [Result.FAILED] and retried on the next update.
 */
class WatchNextSync(
    private val store: WatchNextStore,
    private val kv: KeyValueStore,
    private val nowMs: () -> Long = System::currentTimeMillis,
    private val newSecret: () -> String = ::randomSecret,
) {
    /** STALE: the write was for a profile that no longer owns the row (dropped). */
    enum class Result { APPLIED, UNAVAILABLE, FAILED, STALE }

    private val mutex = Mutex()

    @Volatile
    var available: Boolean = true
        private set

    /**
     * The Home rail answered: these (already unfinished, newest first) are the titles to show.
     * [owner] is the profile the data belongs to ([ownerOf] when it was fetched): a write for any
     * other than the row's current owner (the profile signed out meanwhile) is dropped.
     */
    suspend fun replaceAll(
        owner: String?,
        entries: List<LibraryEntry>,
    ): Result =
        guarded(owner) {
            val secret = secretLocked()
            // A title the server already counts as watched (≥ 90 %) is not "continue watching" any more.
            // Without a parsable play time, a fallback below the newest known one keeps the server order
            // and stays stable while that newest time does (unchanged rows are not rewritten).
            val kept = entries.filterNot { it.watched }
            val base = kept.mapNotNull { e -> e.lastPlayedAt?.let(::epochMsOrNull) }.maxOrNull() ?: FALLBACK_BASE_MS
            val items = kept.mapIndexedNotNull { i, e -> itemFrom(e, base - 1 - i, secret) }
            apply(WatchNextPlanner.plan(items, store.published()))
        }

    /** The player of [owner]'s profile closed on [result]: upsert the title, or drop it once watched. */
    suspend fun onPlayback(
        owner: String?,
        title: String,
        result: PlaybackResult,
    ): Result =
        guarded(owner) {
            val key = WatchNextLinks.normalizeHash(result.infoHash) ?: return@guarded Result.APPLIED
            val published = store.published()
            val others = published.map { it.item }.filterNot { it.key == key }
            val desired =
                when {
                    result.watched -> others
                    result.positionSec <= 0 -> return@guarded Result.APPLIED
                    else -> others + item(key, title, result.fileIndex, result.positionSec, result.durationSec, nowMs(), secretLocked())
                }
            apply(WatchNextPlanner.plan(desired, published))
        }

    /**
     * Follows the session: a different signed-in profile (or a sign-out /
     * server change) empties the row and rotates the link secret, so links
     * published for the previous profile stop working.
     */
    suspend fun onSession(state: SessionState): Result {
        val owner = ownerOf(state) ?: return Result.APPLIED
        return mutex.withLock {
            attemptStorage {
                if ((kv.get(K_OWNER) ?: NO_OWNER) == owner) return@attemptStorage Result.APPLIED
                val result = clearLocked()
                kv.putAll(mapOf(K_OWNER to owner.takeIf { it != NO_OWNER }))
                result
            }
        }
    }

    /** The deep link a launcher row (or another app) handed us; null unless it is ours and well-formed. */
    @Suppress("TooGenericExceptionCaught") // DataStore failures come as many unrelated types
    suspend fun resolve(link: String?): DeepLink? =
        mutex.withLock {
            try {
                WatchNextLinks.parse(link, kv.get(K_SECRET))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                null
            }
        }

    /** Empties the row and rotates the secret. */
    suspend fun clear(): Result = mutex.withLock { attemptStorage { clearLocked() } }

    /** Local storage (DataStore) failing: reported, never thrown into the caller's collector. */
    @Suppress("TooGenericExceptionCaught") // DataStore failures come as many unrelated types
    private suspend fun attemptStorage(block: suspend () -> Result): Result =
        try {
            block()
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Result.FAILED
        }

    private suspend fun clearLocked(): Result {
        kv.putAll(mapOf(K_SECRET to newSecret()))
        if (!available) return Result.UNAVAILABLE
        return attempt {
            store.deleteAll()
            Result.APPLIED
        }
    }

    @Suppress("TooGenericExceptionCaught") // provider failures come as many unrelated runtime types
    private suspend fun attempt(block: suspend () -> Result): Result =
        try {
            block()
        } catch (e: CancellationException) {
            throw e
        } catch (e: WatchNextUnavailableException) {
            available = false
            Result.UNAVAILABLE
        } catch (e: Exception) {
            Result.FAILED
        }

    private suspend fun guarded(
        owner: String?,
        block: suspend () -> Result,
    ): Result =
        mutex.withLock {
            when {
                !available -> Result.UNAVAILABLE
                else -> attempt { if (owner == null || kv.get(K_OWNER) != owner) Result.STALE else block() }
            }
        }

    private suspend fun apply(ops: List<WatchNextOp>): Result {
        ops.forEach { op ->
            when (op) {
                is WatchNextOp.Insert -> store.insert(op.item)
                is WatchNextOp.Update -> store.update(op.id, op.item)
                is WatchNextOp.Delete -> store.delete(op.id)
            }
        }
        return Result.APPLIED
    }

    private suspend fun secretLocked(): String =
        kv.get(K_SECRET) ?: newSecret().also { kv.putAll(mapOf(K_SECRET to it)) }

    private fun itemFrom(
        e: LibraryEntry,
        fallbackEngagementMs: Long,
        secret: String,
    ): WatchNextItem? {
        val key = WatchNextLinks.normalizeHash(e.infoHash) ?: return null
        val engagement = e.lastPlayedAt?.let(::epochMsOrNull) ?: fallbackEngagementMs
        return item(key, e.name, HomeRules.playFileIndex(e), e.resumeSeconds, e.durationSeconds, engagement, secret)
    }

    private fun item(
        key: String,
        rawTitle: String,
        fileIndex: Int?,
        positionSec: Double,
        durationSec: Double,
        engagementMs: Long,
        secret: String,
    ): WatchNextItem {
        val title = WatchNextLinks.cleanTitle(rawTitle).ifEmpty { WatchNextLinks.FALLBACK_TITLE }
        val position = (positionSec.coerceAtLeast(0.0) * MS).toLong()
        return WatchNextItem(
            key = key,
            title = title,
            fileIndex = fileIndex,
            positionMs = position,
            durationMs = (durationSec.coerceAtLeast(0.0) * MS).toLong(),
            lastEngagementMs = engagementMs,
            link = WatchNextLinks.build(key, fileIndex, title, position, secret),
        )
    }

    private fun epochMsOrNull(raw: String): Long? =
        try {
            OffsetDateTime.parse(raw).toInstant().toEpochMilli()
        } catch (e: DateTimeParseException) {
            null
        }

    companion object {
        /**
         * Who the row belongs to in [state]: the signed-in user id, "open" on an open server, ""
         * after a sign-out / server change; null while the state says nothing (loading, PIN, …).
         */
        fun ownerOf(state: SessionState): String? =
            when (state) {
                is SessionState.Authenticated -> if (state.open) OPEN_OWNER else state.user?.id?.toString()
                SessionState.NoServer -> NO_OWNER
                is SessionState.Unpaired -> if (state.adding) null else NO_OWNER
                else -> null
            }

        const val K_SECRET = "watchnext_link_secret"
        const val K_OWNER = "watchnext_owner"
        private const val OPEN_OWNER = "open"
        private const val NO_OWNER = ""
        private const val MS = 1000.0
        private const val SECRET_BYTES = 24

        /** 2024-01-01T00:00:00Z: fallback engagement base when no play time parses (never 1970). */
        private const val FALLBACK_BASE_MS = 1_704_067_200_000L

        private fun randomSecret(): String {
            val bytes = ByteArray(SECRET_BYTES).also { SecureRandom().nextBytes(it) }
            return Base64.getUrlEncoder().withoutPadding().encodeToString(bytes)
        }
    }
}
