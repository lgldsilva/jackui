package io.github.lgldsilva.jackui.tv.ui

import android.util.Log
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import io.github.lgldsilva.jackui.tv.core.session.SessionManager
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import javax.inject.Inject

/** App-wide session: restores at start-up and exposes logout / server change / PIN. */
@HiltViewModel
class SessionViewModel
    @Inject
    constructor(
        private val session: SessionManager,
    ) : ViewModel() {
        val state: StateFlow<SessionState> = session.state

        init {
            retry()
        }

        fun retry() = guarded { session.restore() }

        fun logout() = guarded { session.logout() }

        fun forgetServer() = guarded { session.forgetServer() }

        fun submitPin(pin: String) = guarded { session.submitPin(pin) }

        @Suppress("TooGenericExceptionCaught") // DataStore/keystore IO must not crash the TV app
        private fun guarded(block: suspend () -> Unit) {
            viewModelScope.launch {
                try {
                    block()
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    Log.w(TAG, "session action failed: ${e.javaClass.simpleName}")
                }
            }
        }

        private companion object {
            const val TAG = "JackuiSession"
        }
    }
