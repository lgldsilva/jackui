package io.github.lgldsilva.jackui.tv.platform

import androidx.datastore.core.DataStore
import androidx.datastore.preferences.core.Preferences
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.stringPreferencesKey
import io.github.lgldsilva.jackui.tv.core.session.KeyValueStore
import kotlinx.coroutines.flow.first

/** [KeyValueStore] over Preferences DataStore (one atomic `edit` per write). */
class DataStoreKeyValueStore(
    private val store: DataStore<Preferences>,
) : KeyValueStore {
    override suspend fun get(key: String): String? = store.data.first()[stringPreferencesKey(key)]

    override suspend fun putAll(entries: Map<String, String?>) {
        store.edit { prefs ->
            entries.forEach { (k, v) ->
                val pk = stringPreferencesKey(k)
                if (v == null) prefs.remove(pk) else prefs[pk] = v
            }
        }
    }
}
