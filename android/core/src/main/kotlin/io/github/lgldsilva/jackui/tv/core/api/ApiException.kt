package io.github.lgldsilva.jackui.tv.core.api

import java.io.IOException
import java.net.UnknownHostException
import javax.net.ssl.SSLException

/** Every failure the JackUI client surfaces; the UI maps each kind to a message. */
sealed class ApiException(
    message: String,
    cause: Throwable? = null,
) : Exception(message, cause) {
    /** Could not reach the server (DNS, refused, reset). */
    class Network(
        cause: IOException,
    ) : ApiException("network error: ${cause.javaClass.simpleName}", cause) {
        val unknownHost: Boolean get() = cause is UnknownHostException
    }

    /** TLS handshake/certificate problem (self-signed, wrong host, expired). */
    class Tls(
        cause: SSLException,
    ) : ApiException("TLS error: ${cause.javaClass.simpleName}", cause)

    /** Connect/read/call deadline hit. */
    class Timeout(
        cause: IOException,
    ) : ApiException("timeout", cause)

    /** The server answered with a redirect; the client never follows one (credentials must not leave the origin). */
    class Redirect(
        val status: Int,
    ) : ApiException("unexpected redirect ($status)")

    /** Non-2xx JSON error (`{"error": "...", "code": "..."}`). */
    class Http(
        val status: Int,
        val serverMessage: String?,
        val code: String?,
    ) : ApiException("HTTP $status${serverMessage?.let { ": $it" } ?: ""}")

    /** The body was not what the contract says (not JSON, missing fields, too big, bad values). */
    class Protocol(
        detail: String,
        cause: Throwable? = null,
    ) : ApiException("protocol error: $detail", cause)

    /** No usable session (signed out, or the server refused the token after a renewal). */
    class Unauthorized : ApiException("not signed in")

    /** True when retrying later may succeed (network blips, 5xx, 429). */
    val transient: Boolean
        get() =
            when (this) {
                is Network, is Timeout -> true
                is Http -> status >= 500 || status == 429
                else -> false
            }
}
