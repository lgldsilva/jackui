package io.github.lgldsilva.jackui.tv.core.api

/** UI-facing classification of a failure; the app maps each to a localized message. */
enum class ErrorKind {
    UNKNOWN_HOST,
    NETWORK,
    TLS,
    TIMEOUT,
    REDIRECT,
    RATE_LIMITED,
    NOT_FOUND,
    SERVER,
    PROTOCOL,
    UNAUTHORIZED,
    LOCAL,
}

/** Classifies any failure surfaced by the client or the local stores. */
fun errorKind(error: Throwable): ErrorKind =
    when (error) {
        is ApiException.Network -> if (error.unknownHost) ErrorKind.UNKNOWN_HOST else ErrorKind.NETWORK
        is ApiException.Tls -> ErrorKind.TLS
        is ApiException.Timeout -> ErrorKind.TIMEOUT
        is ApiException.Redirect -> ErrorKind.REDIRECT
        is ApiException.Http -> httpKind(error.status)
        is ApiException.Protocol -> ErrorKind.PROTOCOL
        is ApiException.Unauthorized -> ErrorKind.UNAUTHORIZED
        else -> ErrorKind.LOCAL
    }

private fun httpKind(status: Int): ErrorKind =
    when (status) {
        429 -> ErrorKind.RATE_LIMITED
        404 -> ErrorKind.NOT_FOUND
        401, 403 -> ErrorKind.UNAUTHORIZED
        else -> ErrorKind.SERVER
    }
