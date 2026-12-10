package io.github.lgldsilva.jackui.tv.core.api

/** Supplies credentials for catalog calls; implemented by the session manager. */
interface AuthProvider {
    /** Server + bearer while signed in (bearer null on open servers); null when there is no session. */
    suspend fun apiAuth(): ApiAuth?

    /**
     * The server answered 401 to [rejectedBearer]: forget it so the next [apiAuth] renews it.
     * A no-op when a concurrent caller already replaced it (avoids one renewal per failed call).
     */
    suspend fun invalidate(rejectedBearer: String)
}
