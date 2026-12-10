package io.github.lgldsilva.jackui.tv.core.catalog

import io.github.lgldsilva.jackui.tv.core.api.AuthProvider
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.runBlocking
import okhttp3.Interceptor
import okhttp3.Response

/**
 * For the image loader: adds `Authorization: Bearer` to requests for this
 * server's own `/api/` paths (`/api/stream/art/:hash` needs the session) and
 * to nothing else. Install it as a NETWORK interceptor so every redirect hop
 * is checked on its own URL. Runs on OkHttp/Coil worker threads, never Main,
 * so blocking on a (possibly renewing) token is acceptable.
 */
class OwnApiBearerInterceptor(
    private val auth: AuthProvider,
) : Interceptor {
    override fun intercept(chain: Interceptor.Chain): Response {
        val request = chain.request()
        // Cheap pre-filter: TMDB / CDN images never touch the session (no mutex, no renewal).
        if (!request.url.encodedPath.contains("/api/")) return chain.proceed(request)
        val current =
            try {
                runBlocking { auth.apiAuth() }
            } catch (e: CancellationException) {
                throw e
            } catch (
                @Suppress("TooGenericExceptionCaught") e: Exception,
            ) {
                // Renewal or keystore failure: load without the header (401 → placeholder); a
                // non-IOException escaping an interceptor would crash OkHttp's dispatcher thread.
                null
            }
        val bearer = current?.bearer
        if (bearer == null || !ArtUrls.mayAuthorize(current, request.url) || bearer.any { it !in '!'..'~' }) {
            return chain.proceed(request)
        }
        return chain.proceed(request.newBuilder().header("Authorization", "Bearer $bearer").build())
    }
}
