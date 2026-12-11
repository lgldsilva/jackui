package io.github.lgldsilva.jackui.tv.ui

import android.util.Log
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import io.github.lgldsilva.jackui.tv.core.session.ProfileAction
import io.github.lgldsilva.jackui.tv.core.session.SessionManager
import io.github.lgldsilva.jackui.tv.core.session.SessionState
import io.github.lgldsilva.jackui.tv.core.session.carryOut
import io.github.lgldsilva.jackui.tv.core.session.offersProfiles
import io.github.lgldsilva.jackui.tv.core.watchnext.WatchNextSync
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import javax.inject.Inject

/** App-wide session: restores at start-up and exposes logout / server change / PIN / profiles. */
@HiltViewModel
class SessionViewModel
    @Inject
    constructor(
        private val session: SessionManager,
        private val watchNext: WatchNextSync,
    ) : ViewModel() {
        val state: StateFlow<SessionState> = session.state

        private val _profilesOpen = MutableStateFlow(false)

        /** The profile picker is shown above the current screen. */
        val profilesOpen: StateFlow<Boolean> = _profilesOpen.asStateFlow()

        init {
            retry()
            // Another profile (or a sign-out) must not find the previous one's rows on the launcher.
            viewModelScope.launch {
                session.state.collect {
                    // A state without the picker closes it, so it never pops up again later by itself.
                    if (!it.offersProfiles) closeProfiles()
                    watchNext.onSession(it)
                }
            }
        }

        fun retry() = guarded { session.restore() }

        fun logout() = guarded { session.logout() }

        fun forgetServer() = guarded { session.forgetServer() }

        fun submitPin(pin: String) = guarded { session.submitPin(pin) }

        fun openProfiles() {
            _profilesOpen.value = true
        }

        fun closeProfiles() {
            _profilesOpen.value = false
        }

        /** A row of the picker was chosen: close it and carry the choice out. */
        fun pickProfile(action: ProfileAction) {
            closeProfiles()
            guarded { session.carryOut(action) }
        }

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
