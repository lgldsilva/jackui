package io.github.lgldsilva.jackui.tv

import android.app.Application
import coil3.ImageLoader
import coil3.PlatformContext
import coil3.SingletonImageLoader
import coil3.network.okhttp.OkHttpNetworkFetcherFactory
import dagger.hilt.android.HiltAndroidApp
import okhttp3.OkHttpClient
import javax.inject.Inject

@HiltAndroidApp
class JackuiTvApplication :
    Application(),
    SingletonImageLoader.Factory {
    @Inject lateinit var okHttp: OkHttpClient

    /**
     * Posters (slice 2) share the API connection pool. Unlike API calls,
     * images may follow redirects (`/api/stream/art/:hash` 302s to TMDB);
     * OkHttp drops `Authorization` on a cross-host redirect, and https→http
     * downgrades are refused.
     */
    override fun newImageLoader(context: PlatformContext): ImageLoader {
        val images =
            okHttp
                .newBuilder()
                .followRedirects(true)
                .followSslRedirects(false)
                .build()
        return ImageLoader
            .Builder(context)
            .components { add(OkHttpNetworkFetcherFactory(callFactory = { images })) }
            .build()
    }
}
