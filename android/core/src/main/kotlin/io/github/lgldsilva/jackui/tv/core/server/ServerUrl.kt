package io.github.lgldsilva.jackui.tv.core.server

import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

/** Why a typed (or discovered) server address was refused. */
enum class ServerUrlError {
    EMPTY,
    TOO_LONG,
    CONTROL_CHARACTERS,
    WHITESPACE,
    UNSUPPORTED_SCHEME,
    CREDENTIALS,
    QUERY_OR_FRAGMENT,
    MALFORMED,
}

/** Outcome of [ServerUrl.parse]. */
sealed interface ServerUrlResult {
    data class Valid(val url: ServerUrl) : ServerUrlResult

    data class Invalid(val error: ServerUrlError) : ServerUrlResult
}

/**
 * A validated JackUI base URL: http(s) only, no userinfo, no query/fragment,
 * no control or invisible characters, trailing slash removed. A path prefix is
 * kept (reverse proxies may serve JackUI under `/jackui`).
 */
class ServerUrl private constructor(
    val httpUrl: HttpUrl,
) {
    /** Canonical form, e.g. `https://jackui.example.com` or `http://10.0.0.2:8989/jackui`. */
    val value: String = httpUrl.toString().trimEnd('/')

    /** True for plain http — the UI warns before sending credentials over it. */
    val isCleartext: Boolean get() = !httpUrl.isHttps

    /**
     * Builds a URL for an API path (`/api/...`). Only absolute paths on THIS
     * server are accepted, so a server-provided value (e.g. the pairing
     * `verificationPath`) can never point the TV, or the QR, at another host.
     */
    fun resolve(pathAndQuery: String): HttpUrl? {
        if (!pathAndQuery.startsWith("/") || pathAndQuery.startsWith("//")) return null
        if (pathAndQuery.any { it == '\\' || isForbiddenChar(it) || it.isWhitespace() }) return null
        val url = (value + pathAndQuery).toHttpUrlOrNull() ?: return null
        val sameOrigin = url.scheme == httpUrl.scheme && url.host == httpUrl.host && url.port == httpUrl.port
        return url.takeIf { sameOrigin }
    }

    override fun equals(other: Any?): Boolean = other is ServerUrl && other.value == value

    override fun hashCode(): Int = value.hashCode()

    override fun toString(): String = value

    companion object {
        const val MAX_LENGTH = 2048
        private val SCHEME = Regex("^([A-Za-z][A-Za-z0-9+.-]*)://")
        private val SCHEME_LIKE = Regex("^([A-Za-z][A-Za-z0-9+.-]*):(?![0-9])")

        /** Parses and validates user/discovery input. Never throws. */
        fun parse(input: String): ServerUrlResult {
            val trimmed = input.trim()
            precheck(trimmed)?.let { return ServerUrlResult.Invalid(it) }
            val withScheme = withScheme(trimmed) ?: return ServerUrlResult.Invalid(ServerUrlError.UNSUPPORTED_SCHEME)
            val url = withScheme.toHttpUrlOrNull() ?: return ServerUrlResult.Invalid(ServerUrlError.MALFORMED)
            postcheck(withScheme, url)?.let { return ServerUrlResult.Invalid(it) }
            val normalized = url.newBuilder().encodedPath(normalizedPath(url)).build()
            return ServerUrlResult.Valid(ServerUrl(normalized))
        }

        /** [parse] for callers that only care about the happy path. */
        fun parseOrNull(input: String): ServerUrl? = (parse(input) as? ServerUrlResult.Valid)?.url

        private fun precheck(s: String): ServerUrlError? =
            when {
                s.isEmpty() -> ServerUrlError.EMPTY
                s.length > MAX_LENGTH -> ServerUrlError.TOO_LONG
                s.any(::isForbiddenChar) -> ServerUrlError.CONTROL_CHARACTERS
                s.any { it.isWhitespace() } -> ServerUrlError.WHITESPACE
                s.contains('\\') -> ServerUrlError.MALFORMED
                else -> null
            }

        private fun postcheck(
            raw: String,
            url: HttpUrl,
        ): ServerUrlError? {
            val authority = raw.substringAfter("://").substringBefore('/')
            return when {
                authority.contains('@') || url.username.isNotEmpty() || url.password.isNotEmpty() -> ServerUrlError.CREDENTIALS
                raw.contains('?') || raw.contains('#') -> ServerUrlError.QUERY_OR_FRAGMENT
                else -> null
            }
        }

        /** Adds a scheme when missing; null when the input names a non-http scheme. */
        private fun withScheme(s: String): String? {
            SCHEME.find(s)?.let { m ->
                val scheme = m.groupValues[1].lowercase()
                return if (scheme == "http" || scheme == "https") s else null
            }
            if (SCHEME_LIKE.containsMatchIn(s)) return null
            return (if (looksLocal(s)) "http://" else "https://") + s
        }

        private fun normalizedPath(url: HttpUrl): String = url.encodedPath.trimEnd('/').ifEmpty { "/" }

        /**
         * A scheme-less address on the LAN (private IPv4, single-label host,
         * `.local`/`.lan`/`.home.arpa`, IPv6 literal) defaults to http — the
         * homelab case; everything else defaults to https.
         */
        internal fun looksLocal(s: String): Boolean {
            val hostPort = s.substringBefore('/')
            if (hostPort.startsWith("[")) return true
            val host = hostPort.substringBefore(':').lowercase()
            return !host.contains('.') ||
                LOCAL_SUFFIXES.any { host.endsWith(it) } ||
                isPrivateIpv4(host)
        }

        private val LOCAL_SUFFIXES = listOf(".local", ".lan", ".home.arpa")

        internal fun isPrivateIpv4(host: String): Boolean {
            val parts = host.split('.')
            if (parts.size != 4) return false
            val octets = parts.map { p -> p.toIntOrNull()?.takeIf { it in 0..255 } ?: return false }
            val (a, b) = octets
            return a == 10 || a == 127 || (a == 192 && b == 168) || (a == 172 && b in 16..31) || (a == 169 && b == 254)
        }

        /** C0/C1 controls, DEL, and invisible format chars (zero-width, bidi overrides). */
        internal fun isForbiddenChar(c: Char): Boolean = Character.isISOControl(c) || Character.getType(c) == Character.FORMAT.toInt()
    }
}
