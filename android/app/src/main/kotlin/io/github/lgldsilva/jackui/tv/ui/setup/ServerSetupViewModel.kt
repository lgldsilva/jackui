package io.github.lgldsilva.jackui.tv.ui.setup

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import io.github.lgldsilva.jackui.tv.core.api.ServerProbeApi
import io.github.lgldsilva.jackui.tv.core.discovery.ServerDiscovery
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.session.SessionManager
import io.github.lgldsilva.jackui.tv.core.setup.ConnectedServer
import io.github.lgldsilva.jackui.tv.core.setup.ServerSetupController
import io.github.lgldsilva.jackui.tv.core.setup.SetupState
import kotlinx.coroutines.flow.StateFlow
import javax.inject.Inject

@HiltViewModel
class ServerSetupViewModel
    @Inject
    constructor(
        probe: ServerProbeApi,
        discovery: ServerDiscovery,
        private val session: SessionManager,
    ) : ViewModel() {
        private val controller = ServerSetupController(probe, discovery, viewModelScope)
        val state: StateFlow<SetupState> = controller.state

        fun onInputChange(value: String) = controller.onInputChange(value)

        fun connectInput() = controller.connectInput(::onConnected)

        fun connect(url: ServerUrl) = controller.connect(url, ::onConnected)

        fun startDiscovery() = controller.startDiscovery()

        fun stopDiscovery() = controller.stopDiscovery()

        private suspend fun onConnected(server: ConnectedServer) = session.useServer(server.url, server.authEnabled)
    }
