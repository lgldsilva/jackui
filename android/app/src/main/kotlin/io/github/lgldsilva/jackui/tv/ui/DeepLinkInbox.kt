package io.github.lgldsilva.jackui.tv.ui

import android.content.Intent
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import javax.inject.Inject
import javax.inject.Singleton

/**
 * The latest `jackui://` link MainActivity was started with (a Watch Next row),
 * held until the signed-in shell takes it ([take]); a newer one replaces it.
 * Nothing is trusted here: the shell resolves it through `WatchNextSync`.
 */
@Singleton
class DeepLinkInbox
    @Inject
    constructor() {
        private val _pending = MutableStateFlow<String?>(null)
        val pending: StateFlow<String?> = _pending.asStateFlow()

        fun offer(intent: Intent?) {
            if (intent?.action != Intent.ACTION_VIEW) return
            intent.data?.toString()?.let { _pending.value = it }
        }

        /** Removes [link] if it is still the pending one. */
        fun take(link: String) {
            _pending.compareAndSet(link, null)
        }
    }
