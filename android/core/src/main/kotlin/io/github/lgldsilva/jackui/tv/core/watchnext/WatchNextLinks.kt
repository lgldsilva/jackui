package io.github.lgldsilva.jackui.tv.core.watchnext

import java.net.URI
import java.net.URISyntaxException
import java.net.URLDecoder
import java.net.URLEncoder
import java.security.MessageDigest
import java.util.Locale

/** Where a Watch Next row takes the viewer. */
sealed interface DeepLink {
    val infoHash: String
    val title: String
    val startSeconds: Double

    /** Straight to the player for [fileIndex]. */
    data class Play(
        override val infoHash: String,
        val fileIndex: Int,
        override val title: String,
        override val startSeconds: Double,
    ) : DeepLink

    /** The file is not known: Details, with Resume preselected. */
    data class Details(
        override val infoHash: String,
        override val title: String,
        override val startSeconds: Double,
    ) : DeepLink
}

/**
 * `jackui://play?h=<hash>&f=<file>&t=<seconds>&n=<title>&k=<secret>` (or
 * `jackui://details?…` without `f`). MainActivity is exported (the launcher
 * starts it), so any app could hand it such a link: [parse] accepts only links
 * carrying this install's secret ([WatchNextSync] rotates it whenever the rows
 * are cleared, e.g. on profile change) and strictly validated values.
 */
object WatchNextLinks {
    const val SCHEME = "jackui"
    private const val PLAY = "play"
    private const val DETAILS = "details"
    private val HEX_HASH = Regex("^(?:[0-9a-f]{40}|[0-9a-f]{64})$")
    private const val MAX_FILE_INDEX = 1_000_000
    private const val MAX_START_SECONDS = 1.0e7
    private const val MAX_TITLE = 200
    private const val MAX_LINK = 2048
    private const val MS = 1000.0
    const val FALLBACK_TITLE = "JackUI"

    fun build(
        key: String,
        fileIndex: Int?,
        title: String,
        positionMs: Long,
        secret: String,
    ): String {
        val host = if (fileIndex == null) DETAILS else PLAY
        val params =
            listOfNotNull(
                "h" to key,
                fileIndex?.let { "f" to it.toString() },
                "t" to (positionMs.coerceAtLeast(0) / MS).toLong().toString(),
                "n" to cleanTitle(title),
                "k" to secret,
            )
        return "$SCHEME://$host?" + params.joinToString("&") { (k, v) -> "$k=${encode(v)}" }
    }

    /** null for anything that is not a well-formed link signed with [secret]. */
    fun parse(
        link: String?,
        secret: String?,
    ): DeepLink? {
        if (link == null || secret.isNullOrEmpty() || link.length > MAX_LINK) return null
        val uri =
            try {
                URI(link)
            } catch (e: URISyntaxException) {
                return null
            }
        if (!SCHEME.equals(uri.scheme, ignoreCase = true)) return null
        val q = query(uri.rawQuery) ?: return null
        if (!constantTimeEquals(q["k"], secret)) return null
        val hash = normalizeHash(q["h"]) ?: return null
        val start = q["t"]?.toDoubleOrNull()?.takeIf { it.isFinite() && it in 0.0..MAX_START_SECONDS } ?: 0.0
        val title = q["n"]?.let(::cleanTitle)?.ifEmpty { null } ?: FALLBACK_TITLE
        return when (uri.host?.lowercase(Locale.ROOT)) {
            PLAY -> q["f"]?.toIntOrNull()?.takeIf { it in 0..MAX_FILE_INDEX }?.let { DeepLink.Play(hash, it, title, start) }
            DETAILS -> DeepLink.Details(hash, title, start)
            else -> null
        }
    }

    /** Lower-case v1 (40) or v2 (64) hex info-hash; null for anything else. */
    fun normalizeHash(raw: String?): String? = raw?.lowercase(Locale.ROOT)?.takeIf { HEX_HASH.matches(it) }

    /** First value of each parameter; null when the query is missing or not decodable. */
    private fun query(raw: String?): Map<String, String>? {
        if (raw.isNullOrEmpty()) return null
        val out = LinkedHashMap<String, String>()
        for (part in raw.split('&')) {
            val eq = part.indexOf('=')
            if (eq <= 0) continue
            val name = part.substring(0, eq)
            val value =
                try {
                    URLDecoder.decode(part.substring(eq + 1), Charsets.UTF_8)
                } catch (e: IllegalArgumentException) {
                    return null
                }
            out.putIfAbsent(name, value)
        }
        return out
    }

    /** Printable, single-line, bounded (it is shown by the launcher and the player). */
    fun cleanTitle(raw: String): String =
        raw
            .filterNot { it.isISOControl() }
            .trim()
            .take(MAX_TITLE)

    private fun encode(v: String): String = URLEncoder.encode(v, Charsets.UTF_8)

    private fun constantTimeEquals(
        a: String?,
        b: String,
    ): Boolean = a != null && MessageDigest.isEqual(a.toByteArray(Charsets.UTF_8), b.toByteArray(Charsets.UTF_8))
}
