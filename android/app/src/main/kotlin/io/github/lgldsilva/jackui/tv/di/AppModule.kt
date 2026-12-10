package io.github.lgldsilva.jackui.tv.di

import android.content.Context
import androidx.datastore.core.DataStore
import androidx.datastore.preferences.core.PreferenceDataStoreFactory
import androidx.datastore.preferences.core.Preferences
import androidx.datastore.preferences.preferencesDataStoreFile
import dagger.Module
import dagger.Provides
import dagger.hilt.InstallIn
import dagger.hilt.android.qualifiers.ApplicationContext
import dagger.hilt.components.SingletonComponent
import io.github.lgldsilva.jackui.tv.BuildConfig
import io.github.lgldsilva.jackui.tv.core.api.AuthProvider
import io.github.lgldsilva.jackui.tv.core.api.CatalogApi
import io.github.lgldsilva.jackui.tv.core.api.CatalogClient
import io.github.lgldsilva.jackui.tv.core.api.DevicePairingApi
import io.github.lgldsilva.jackui.tv.core.api.DeviceSessionApi
import io.github.lgldsilva.jackui.tv.core.api.JackuiApi
import io.github.lgldsilva.jackui.tv.core.api.ServerProbeApi
import io.github.lgldsilva.jackui.tv.core.api.defaultApiClient
import io.github.lgldsilva.jackui.tv.core.catalog.CatalogRepository
import io.github.lgldsilva.jackui.tv.core.discovery.ServerDiscovery
import io.github.lgldsilva.jackui.tv.core.session.CredentialStore
import io.github.lgldsilva.jackui.tv.core.session.EncryptedCredentialStore
import io.github.lgldsilva.jackui.tv.core.session.SessionManager
import io.github.lgldsilva.jackui.tv.platform.DataStoreKeyValueStore
import io.github.lgldsilva.jackui.tv.platform.KeystoreSecretCipher
import io.github.lgldsilva.jackui.tv.platform.NsdServerDiscovery
import okhttp3.OkHttpClient
import javax.inject.Singleton

@Module
@InstallIn(SingletonComponent::class)
object AppModule {
    @Provides
    @Singleton
    fun okHttp(): OkHttpClient = defaultApiClient("JackUI-TV/${BuildConfig.VERSION_NAME}")

    @Provides
    @Singleton
    fun api(client: OkHttpClient): JackuiApi = JackuiApi(client)

    @Provides
    fun probeApi(api: JackuiApi): ServerProbeApi = api

    @Provides
    fun pairingApi(api: JackuiApi): DevicePairingApi = api

    @Provides
    fun sessionApi(api: JackuiApi): DeviceSessionApi = api

    @Provides
    @Singleton
    fun dataStore(
        @ApplicationContext context: Context,
    ): DataStore<Preferences> = PreferenceDataStoreFactory.create { context.preferencesDataStoreFile("jackui_tv") }

    @Provides
    @Singleton
    fun credentialStore(dataStore: DataStore<Preferences>): CredentialStore =
        EncryptedCredentialStore(DataStoreKeyValueStore(dataStore), KeystoreSecretCipher())

    @Provides
    @Singleton
    fun sessionManager(
        probe: ServerProbeApi,
        sessions: DeviceSessionApi,
        store: CredentialStore,
    ): SessionManager = SessionManager(probe, sessions, store)

    @Provides
    @Singleton
    fun catalogApi(client: OkHttpClient): CatalogApi = CatalogClient(client)

    @Provides
    fun authProvider(session: SessionManager): AuthProvider = session

    @Provides
    @Singleton
    fun catalogRepository(
        api: CatalogApi,
        auth: AuthProvider,
    ): CatalogRepository = CatalogRepository(api, auth)

    @Provides
    @Singleton
    fun discovery(
        @ApplicationContext context: Context,
    ): ServerDiscovery = NsdServerDiscovery(context)
}
