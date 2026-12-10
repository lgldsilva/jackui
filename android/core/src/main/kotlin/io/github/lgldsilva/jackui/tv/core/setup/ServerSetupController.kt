package io.github.lgldsilva.jackui.tv.core.setup

import io.github.lgldsilva.jackui.tv.core.api.ApiException
import io.github.lgldsilva.jackui.tv.core.api.ServerProbeApi
import io.github.lgldsilva.jackui.tv.core.api.ServerStatus
import io.github.lgldsilva.jackui.tv.core.discovery.DiscoveredServer
import io.github.lgldsilva.jackui.tv.core.discovery.ServerDiscovery
import io.github.lgldsilva.jackui.tv.core.discovery.servers
import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import io.github.lgldsilva.jackui.tv.core.server.ServerUrlError
import io.github.lgldsilva.jackui.tv.core.server.ServerUrlResult
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.onCompletion
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/** Why connecting to a server failed. */
sealed interface SetupError {
    data class InvalidUrl(
        val reason: ServerUrlError,
    ) : SetupError

    data class Unreachable(
        val error: ApiException,
    ) : SetupError

    /** Saving the chosen server failed on this device. */
    data class Local(
        val error: Exception,
    ) : SetupError
}

data class SetupState(
    val input: String = "",
    val discovered: List<DiscoveredServer> = emptyList(),
    val discovering: Boolean = false,
    val connecting: Boolean = false,
    val error: SetupError? = null,
)

/** A server that answered `/status` and `/api/auth/config`. */
data class ConnectedServer(
    val url: ServerUrl,
    val status: ServerStatus,
    val authEnabled: Boolean,
)

/**
 * Server Setup: manual URL entry (validated by [ServerUrl]) plus mDNS
 * discovery; [connect] probes the server before handing it to [onConnected].
 */
class ServerSetupController(
    private val probe: ServerProbeApi,
    private val discovery: ServerDiscovery,
    private val scope: CoroutineScope,
) {
    private val _state = MutableStateFlow(SetupState())
    val state: StateFlow<SetupState> = _state.asStateFlow()
    private var discoveryJob: Job? = null
    private var connectJob: Job? = null

    fun onInputChange(value: String) {
        _state.update { it.copy(input = value.take(ServerUrl.MAX_LENGTH), error = null) }
    }

    /** Starts browsing; idempotent. */
    fun startDiscovery() {
        if (discoveryJob?.isActive == true) return
        _state.update { it.copy(discovering = true) }
        discoveryJob =
            scope.launch {
                discovery
                    .servers()
                    .onCompletion { _state.update { it.copy(discovering = false) } }
                    .collect { list -> _state.update { it.copy(discovered = list) } }
            }
    }

    fun stopDiscovery() {
        discoveryJob?.cancel()
        discoveryJob = null
    }

    /** Connects to the typed address. */
    fun connectInput(onConnected: suspend (ConnectedServer) -> Unit) {
        when (val parsed = ServerUrl.parse(_state.value.input)) {
            is ServerUrlResult.Invalid -> _state.update { it.copy(error = SetupError.InvalidUrl(parsed.error)) }
            is ServerUrlResult.Valid -> connect(parsed.url, onConnected)
        }
    }

    /** Connects to [url] (manual or discovered); ignored while another attempt runs. */
    fun connect(
        url: ServerUrl,
        onConnected: suspend (ConnectedServer) -> Unit,
    ) {
        if (connectJob?.isActive == true) return
        _state.update { it.copy(connecting = true, error = null, input = url.value) }
        connectJob =
            scope.launch {
                val error = attempt(url, onConnected)
                _state.update { it.copy(connecting = false, error = error) }
            }
    }

    @Suppress("TooGenericExceptionCaught") // a failed save must surface on screen, not crash the scope
    private suspend fun attempt(
        url: ServerUrl,
        onConnected: suspend (ConnectedServer) -> Unit,
    ): SetupError? {
        val result =
            try {
                ConnectedServer(url, probe.status(url), probe.authEnabled(url))
            } catch (e: ApiException) {
                return SetupError.Unreachable(e)
            }
        return try {
            onConnected(result)
            stopDiscovery()
            null
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            SetupError.Local(e)
        }
    }
}
