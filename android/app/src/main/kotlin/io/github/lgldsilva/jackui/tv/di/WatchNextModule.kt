package io.github.lgldsilva.jackui.tv.di

import android.content.Context
import androidx.datastore.core.DataStore
import androidx.datastore.preferences.core.Preferences
import dagger.Module
import dagger.Provides
import dagger.hilt.InstallIn
import dagger.hilt.android.qualifiers.ApplicationContext
import dagger.hilt.components.SingletonComponent
import io.github.lgldsilva.jackui.tv.core.watchnext.WatchNextStore
import io.github.lgldsilva.jackui.tv.core.watchnext.WatchNextSync
import io.github.lgldsilva.jackui.tv.platform.DataStoreKeyValueStore
import io.github.lgldsilva.jackui.tv.platform.TvProviderWatchNextStore
import javax.inject.Singleton

@Module
@InstallIn(SingletonComponent::class)
object WatchNextModule {
    @Provides
    @Singleton
    fun watchNextStore(
        @ApplicationContext context: Context,
    ): WatchNextStore = TvProviderWatchNextStore(context)

    @Provides
    @Singleton
    fun watchNextSync(
        store: WatchNextStore,
        dataStore: DataStore<Preferences>,
    ): WatchNextSync = WatchNextSync(store, DataStoreKeyValueStore(dataStore))
}
