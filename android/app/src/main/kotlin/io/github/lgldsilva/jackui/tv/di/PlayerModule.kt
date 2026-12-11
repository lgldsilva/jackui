package io.github.lgldsilva.jackui.tv.di

import android.content.Context
import androidx.annotation.OptIn
import androidx.datastore.core.DataStore
import androidx.datastore.preferences.core.Preferences
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DefaultDataSource
import androidx.media3.datasource.okhttp.OkHttpDataSource
import dagger.Module
import dagger.Provides
import dagger.hilt.InstallIn
import dagger.hilt.android.qualifiers.ApplicationContext
import dagger.hilt.components.SingletonComponent
import io.github.lgldsilva.jackui.tv.core.api.AuthProvider
import io.github.lgldsilva.jackui.tv.core.api.PlayerApi
import io.github.lgldsilva.jackui.tv.core.api.PlayerClient
import io.github.lgldsilva.jackui.tv.core.catalog.OwnApiBearerInterceptor
import io.github.lgldsilva.jackui.tv.core.player.DeviceCapabilitiesProvider
import io.github.lgldsilva.jackui.tv.core.player.PlayerRepository
import io.github.lgldsilva.jackui.tv.core.player.StoredTrackPreferences
import io.github.lgldsilva.jackui.tv.core.player.TrackPreferences
import io.github.lgldsilva.jackui.tv.platform.AndroidCapabilitiesProvider
import io.github.lgldsilva.jackui.tv.platform.DataStoreKeyValueStore
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import okhttp3.OkHttpClient
import java.time.Duration
import javax.inject.Qualifier
import javax.inject.Singleton

/** Work that must outlive a screen (the player's last progress save and lease release after Back). */
@Qualifier
@Retention(AnnotationRetention.BINARY)
annotation class AppScope

@Module
@InstallIn(SingletonComponent::class)
object PlayerModule {
    @Provides
    @Singleton
    @AppScope
    fun appScope(): CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.Default)

    @Provides
    @Singleton
    fun playerApi(client: OkHttpClient): PlayerApi = PlayerClient(client)

    @Provides
    @Singleton
    fun playerRepository(
        api: PlayerApi,
        auth: AuthProvider,
    ): PlayerRepository = PlayerRepository(api, auth)

    @Provides
    @Singleton
    fun trackPreferences(dataStore: DataStore<Preferences>): TrackPreferences = StoredTrackPreferences(DataStoreKeyValueStore(dataStore))

    @Provides
    @Singleton
    fun capabilities(
        @ApplicationContext context: Context,
    ): DeviceCapabilitiesProvider = AndroidCapabilitiesProvider(context)

    /**
     * The player's HTTP stack: same no-redirect client, but no call deadline (a
     * movie is one long Range response) and a patient read timeout (the swarm
     * may stall). The bearer is added per request — fresh after a renewal — and
     * only to this server's `/api/` paths, checked on every hop.
     */
    @OptIn(UnstableApi::class)
    @Provides
    @Singleton
    fun mediaDataSource(
        @ApplicationContext context: Context,
        client: OkHttpClient,
        auth: AuthProvider,
    ): DataSource.Factory {
        val media =
            client
                .newBuilder()
                .callTimeout(Duration.ZERO)
                .readTimeout(MEDIA_READ_TIMEOUT)
                .addNetworkInterceptor(OwnApiBearerInterceptor(auth))
                .build()
        // DefaultDataSource adds the `data:` scheme (pre-fetched subtitles) and hands http(s) to OkHttp.
        return DefaultDataSource.Factory(context, OkHttpDataSource.Factory(media))
    }

    private val MEDIA_READ_TIMEOUT: Duration = Duration.ofSeconds(60)
}
