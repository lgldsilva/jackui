package io.github.lgldsilva.jackui.tv.ui

import androidx.activity.compose.LocalActivity
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.remember
import androidx.lifecycle.HasDefaultViewModelProviderFactory
import androidx.lifecycle.ViewModel
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.ViewModelStore
import androidx.lifecycle.ViewModelStoreOwner
import androidx.lifecycle.viewmodel.CreationExtras
import androidx.lifecycle.viewmodel.compose.LocalViewModelStoreOwner
import androidx.lifecycle.viewmodel.compose.viewModel

/**
 * Keeps one [ViewModelStore] per signed-in profile, so the shell's ViewModels
 * (Home rails, Details, the player) never show one profile's data to another:
 * switching profile clears the previous store. Lives at activity scope, so a
 * configuration change keeps the current profile's ViewModels.
 */
class ProfileStores : ViewModel() {
    private var key: Any? = null
    private var store: ViewModelStore? = null

    fun storeFor(profile: Any?): ViewModelStore {
        store?.takeIf { key == profile }?.let { return it }
        store?.clear()
        key = profile
        return ViewModelStore().also { store = it }
    }

    /** Drops the current profile's ViewModels (sign-out, server change). */
    fun clear() {
        store?.clear()
        store = null
        key = null
    }

    override fun onCleared() = clear()
}

/** Runs [content] with ViewModels scoped to [profile] (see [ProfileStores]). */
@Composable
fun ProfileScope(
    profile: Any?,
    content: @Composable () -> Unit,
) {
    val parent = checkNotNull(LocalViewModelStoreOwner.current) { "no ViewModelStoreOwner" }
    val stores: ProfileStores = viewModel(viewModelStoreOwner = parent)
    val activity = LocalActivity.current
    val owner =
        remember(profile, parent) {
            val factoryOwner = (parent as? HasDefaultViewModelProviderFactory) ?: (activity as? HasDefaultViewModelProviderFactory)
            ScopedOwner(stores.storeFor(profile), factoryOwner)
        }
    CompositionLocalProvider(LocalViewModelStoreOwner provides owner) { content() }
}

/** A store with the activity's (Hilt) factory and creation extras. */
private class ScopedOwner(
    override val viewModelStore: ViewModelStore,
    private val factoryOwner: HasDefaultViewModelProviderFactory?,
) : ViewModelStoreOwner,
    HasDefaultViewModelProviderFactory {
    override val defaultViewModelProviderFactory: ViewModelProvider.Factory
        get() = checkNotNull(factoryOwner) { "no default ViewModel factory" }.defaultViewModelProviderFactory

    override val defaultViewModelCreationExtras: CreationExtras
        get() = factoryOwner?.defaultViewModelCreationExtras ?: CreationExtras.Empty
}
