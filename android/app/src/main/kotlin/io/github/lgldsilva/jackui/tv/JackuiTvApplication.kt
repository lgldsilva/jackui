package io.github.lgldsilva.jackui.tv

import android.app.Application
import coil3.ImageLoader
import coil3.PlatformContext
import coil3.SingletonImageLoader
import coil3.network.okhttp.OkHttpNetworkFetcherFactory
import dagger.hilt.android.HiltAndroidApp
import io.github.lgldsilva.jackui.tv.core.api.AuthProvider
import io.github.lgldsilva.jackui.tv.core.catalog.ArtUrls
import io.github.lgldsilva.jackui.tv.core.catalog.OwnApiBearerInterceptor
import okhttp3.OkHttpClient
import java.io.IOException
import javax.inject.Inject

@HiltAndroidApp
class JackuiTvApplication :
    Application(),
    SingletonImageLoader.Factory {
    @Inject lateinit var okHttp: OkHttpClient

    @Inject lateinit var auth: AuthProvider

    /**
     * Posters (slice 2) share the API connection pool. Unlike API calls,
     * images may follow redirects (`/api/stream/art/:hash` 302s to TMDB over
     * https, also from a plain-http LAN server, hence followSslRedirects).
     * OkHttp drops `Authorization` on any cross-host redirect; an https→http
     * downgrade is refused by the interceptor below. The session's bearer is
     * added per hop (network interceptor) and only to this server's own `/api/`
     * paths ([ArtUrls.mayAuthorize]) — never to TMDB or any other redirect target.
     */
    override fun newImageLoader(context: PlatformContext): ImageLoader {
        val images =
            okHttp
                .newBuilder()
                .followRedirects(true)
                .followSslRedirects(true)
                .addNetworkInterceptor(OwnApiBearerInterceptor(auth))
                .addInterceptor { chain ->
                    val response = chain.proceed(chain.request())
                    if (chain.request().url.isHttps && !response.request.url.isHttps) {
                        response.close()
                        throw IOException("refused https→http redirect")
                    }
                    response
                }.build()
        return ImageLoader
            .Builder(context)
            .components { add(OkHttpNetworkFetcherFactory(callFactory = { images })) }
            .build()
    }
}
