package io.github.lgldsilva.jackui.tv.ui.pairing

import android.content.Context
import android.os.SystemClock
import android.util.Log
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import dagger.hilt.android.qualifiers.ApplicationContext
import io.github.lgldsilva.jackui.tv.core.api.DeviceDescriptor
import io.github.lgldsilva.jackui.tv.core.api.DevicePairingApi
import io.github.lgldsilva.jackui.tv.core.pairing.PairingController
import io.github.lgldsilva.jackui.tv.core.pairing.PairingState
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.session.CredentialStore
import io.github.lgldsilva.jackui.tv.core.session.SessionManager
import io.github.lgldsilva.jackui.tv.platform.DeviceNames
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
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

        /** Requests a code for [server] and polls until approved, denied or expired. */
        @Suppress("TooGenericExceptionCaught") // the device id read must not crash the screen
        fun start(server: ServerUrl) {
            viewModelScope.launch {
                val device =
                    try {
                        DeviceDescriptor(store.deviceId(), DeviceNames.name(context), DeviceNames.model())
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: Exception) {
                        Log.w("JackuiPairing", "device id unavailable: ${e.javaClass.simpleName}")
                        return@launch
                    }
                controller.start(server, device) { paired -> session.completePairing(server, paired) }
            }
        }

        fun cancel() = controller.cancel()
    }
