package io.github.lgldsilva.jackui.tv.ui

import androidx.lifecycle.ViewModel
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.ViewModelStore
import androidx.lifecycle.viewmodel.CreationExtras
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotSame
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test
import kotlin.reflect.KClass

class ProfileStoresTest {
    class Probe : ViewModel() {
        var cleared = false

        override fun onCleared() {
            cleared = true
        }
    }

    private val factory =
        object : ViewModelProvider.Factory {
            @Suppress("UNCHECKED_CAST")
            override fun <T : ViewModel> create(
                modelClass: KClass<T>,
                extras: CreationExtras,
            ): T = Probe() as T
        }

    private fun probe(store: ViewModelStore): Probe = ViewModelProvider.create(store, factory)[Probe::class]

    @Test
    fun aProfileKeepsItsStoreAndASwitchClearsThePreviousOne() {
        val stores = ProfileStores()
        val alice = stores.storeFor(3L)
        val aliceVm = probe(alice)
        assertSame(alice, stores.storeFor(3L))
        assertSame(aliceVm, probe(stores.storeFor(3L)))

        val bob = stores.storeFor(4L)
        assertNotSame(alice, bob)
        assertTrue(aliceVm.cleared)
        val bobVm = probe(bob)
        assertFalse(bobVm.cleared)

        val clear = ViewModel::class.java.getDeclaredMethod("onCleared").apply { isAccessible = true }
        clear.invoke(stores)
        assertTrue(bobVm.cleared)
    }

    @Test
    fun clearDropsTheCurrentProfileAndTheSameKeyStartsFresh() {
        val stores = ProfileStores()
        val vm = probe(stores.storeFor("s#3"))
        stores.clear()
        assertTrue(vm.cleared)
        assertNotSame(vm, probe(stores.storeFor("s#3")))
        stores.clear()
        stores.clear() // idempotent
    }
}
