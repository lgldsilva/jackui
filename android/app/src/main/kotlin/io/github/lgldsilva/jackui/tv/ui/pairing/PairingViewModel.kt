package io.github.lgldsilva.jackui.tv.ui.pairing

import android.content.Context
import android.os.SystemClock
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import dagger.hilt.android.qualifiers.ApplicationContext
import io.github.lgldsilva.jackui.tv.core.api.DeviceDescriptor
import io.github.lgldsilva.jackui.tv.core.api.DevicePairingApi
import io.github.lgldsilva.jackui.tv.core.api.PairedDevice
import io.github.lgldsilva.jackui.tv.core.pairing.PairingController
import io.github.lgldsilva.jackui.tv.core.pairing.PairingState
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.session.CredentialStore
import io.github.lgldsilva.jackui.tv.core.session.SessionManager
import io.github.lgldsilva.jackui.tv.platform.DeviceNames
import kotlinx.coroutines.flow.StateFlow
import javax.inject.Inject

@HiltViewModel
class PairingViewModel
    @Inject
    constructor(
        api: DevicePairingApi,
        private val session: SessionManager,
        private val store: CredentialStore,
        @param:ApplicationContext private val context: Context,
    ) : ViewModel() {
        private val controller = PairingController(api, viewModelScope) { SystemClock.elapsedRealtime() }
        val state: StateFlow<PairingState> = controller.state

        /**
         * Requests a code for [server] and polls until approved, denied or expired.
         * The device identity is read inside the attempt, so [cancel] stops it too
         * and a failed read shows up as [PairingState.Failed].
         */
        fun start(server: ServerUrl) = controller.start(server, deviceOf(), approve(server))

        /** Starts only if no attempt for [server] is running (screen re-entering). */
        fun ensureStarted(server: ServerUrl) = controller.ensureStarted(server, deviceOf(), approve(server))

        private fun deviceOf(): suspend () -> DeviceDescriptor =
            { DeviceDescriptor(store.deviceId(), DeviceNames.name(context), DeviceNames.model()) }

        private fun approve(server: ServerUrl): suspend (PairedDevice) -> Unit = { paired -> session.completePairing(server, paired) }

        /** App went to background: stop polling but keep the code for [ensureStarted]. */
        fun pause() = controller.pause()

        fun cancel() = controller.cancel()
    }
