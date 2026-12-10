package io.github.lgldsilva.jackui.tv.platform

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Build
import io.github.lgldsilva.jackui.tv.core.discovery.DiscoveredService
import io.github.lgldsilva.jackui.tv.core.discovery.JACKUI_SERVICE_TYPE
import io.github.lgldsilva.jackui.tv.core.discovery.ServerDiscovery
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.callbackFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.coroutines.resume

/**
 * mDNS browse for `_jackui._tcp` via [NsdManager]. Resolves are serialized
 * (older platforms allow only one in flight) and bounded; TXT values are
 * capped. Everything emitted is still untrusted: core's `toServer()` validates.
 */
class NsdServerDiscovery(
    context: Context,
) : ServerDiscovery {
    private val nsd = context.getSystemService(NsdManager::class.java)

    override fun services(): Flow<List<DiscoveredService>> =
        callbackFlow {
            val found = LinkedHashMap<String, DiscoveredService>()
            val toResolve = Channel<NsdServiceInfo>(capacity = MAX_PENDING)

            fun publish() = trySend(synchronized(found) { found.values.toList() })
            val listener =
                object : NsdManager.DiscoveryListener {
                    override fun onStartDiscoveryFailed(
                        serviceType: String,
                        errorCode: Int,
                    ) {
                        close()
                    }

                    override fun onStopDiscoveryFailed(
                        serviceType: String,
                        errorCode: Int,
                    ) = Unit

                    override fun onDiscoveryStarted(serviceType: String) = Unit

                    override fun onDiscoveryStopped(serviceType: String) = Unit

                    override fun onServiceFound(info: NsdServiceInfo) {
                        toResolve.trySend(info)
                    }

                    override fun onServiceLost(info: NsdServiceInfo) {
                        synchronized(found) { found.remove(info.serviceName) }
                        publish()
                    }
                }
            publish()
            val resolver =
                launch {
                    for (info in toResolve) {
                        val svc = resolve(info) ?: continue
                        synchronized(found) { if (found.size < MAX_SERVICES || svc.instanceName in found) found[svc.instanceName] = svc }
                        publish()
                    }
                }
            nsd.discoverServices(JACKUI_SERVICE_TYPE, NsdManager.PROTOCOL_DNS_SD, listener)
            awaitClose {
                resolver.cancel()
                runCatching { nsd.stopServiceDiscovery(listener) }
            }
        }

    @Suppress("DEPRECATION") // resolveService/host: the replacements need API 34; minSdk is 26
    private suspend fun resolve(info: NsdServiceInfo): DiscoveredService? =
        withTimeoutOrNull(RESOLVE_TIMEOUT_MS) {
            suspendCancellableCoroutine { cont ->
                val listener =
                    object : NsdManager.ResolveListener {
                        override fun onResolveFailed(
                            serviceInfo: NsdServiceInfo,
                            errorCode: Int,
                        ) {
                            if (cont.isActive) cont.resume(null)
                        }

                        override fun onServiceResolved(resolved: NsdServiceInfo) {
                            val host = resolved.host?.hostAddress
                            val svc = host?.let { DiscoveredService(resolved.serviceName, it, resolved.port, txt(resolved)) }
                            if (cont.isActive) cont.resume(svc)
                        }
                    }
                nsd.resolveService(info, listener)
                // API 34+ can abort a pending resolve on timeout/cancel; older
                // platforms let it expire on its own (a following resolve may
                // fail once with FAILURE_ALREADY_ACTIVE and is skipped).
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                    cont.invokeOnCancellation { runCatching { nsd.stopServiceResolution(listener) } }
                }
            }
        }

    private fun txt(info: NsdServiceInfo): Map<String, String> =
        info.attributes
            .orEmpty()
            .entries
            .take(MAX_TXT_KEYS)
            .mapNotNull { (k, v) -> v?.takeIf { it.size <= MAX_TXT_VALUE }?.let { k to String(it, Charsets.UTF_8) } }
            .toMap()

    private companion object {
        const val MAX_PENDING = 32
        const val MAX_SERVICES = 32
        const val MAX_TXT_KEYS = 16
        const val MAX_TXT_VALUE = 512
        const val RESOLVE_TIMEOUT_MS = 5_000L
    }
}
