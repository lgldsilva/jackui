package io.github.lgldsilva.jackui.tv.core.discovery

import io.github.lgldsilva.jackui.tv.core.server.ServerUrl
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map

/** DNS-SD service type the server announces with `JACKUI_MDNS=1` (internal/mdns). */
const val JACKUI_SERVICE_TYPE = "_jackui._tcp"

/** A raw resolved mDNS record — untrusted LAN input. */
data class DiscoveredService(
    val instanceName: String,
    val host: String,
    val port: Int,
    val txt: Map<String, String> = emptyMap(),
)

/** A server the setup screen can offer. */
data class DiscoveredServer(
    val name: String,
    val url: ServerUrl,
)

/** Browses the LAN for JackUI servers. Cold: collecting starts discovery, cancelling stops it. */
fun interface ServerDiscovery {
    /** Emits the full current list each time it changes. */
    fun services(): Flow<List<DiscoveredService>>
}

/** Discovery for hosts without mDNS (tests, emulators without multicast). */
object NoDiscovery : ServerDiscovery {
    override fun services(): Flow<List<DiscoveredService>> = kotlinx.coroutines.flow.flowOf(emptyList())
}

private const val MAX_NAME = 64

/**
 * Turns a record into an offer. The TXT `url=` (the server's external base
 * URL) wins when it passes [ServerUrl] validation; otherwise `http://host:port`.
 * Records with nothing valid are dropped.
 */
fun DiscoveredService.toServer(): DiscoveredServer? {
    val fromTxt = txt["url"]?.let(ServerUrl::parseOrNull)
    val url = fromTxt ?: hostUrl() ?: return null
    val cleanName =
        instanceName
            .filterNot { ServerUrl.isForbiddenChar(it) }
            .trim()
            .take(MAX_NAME)
            .ifEmpty { url.httpUrl.host }
    return DiscoveredServer(cleanName, url)
}

private fun DiscoveredService.hostUrl(): ServerUrl? {
    if (port !in 1..65535 || host.isBlank()) return null
    val h = host.trimEnd('.')
    val authority = if (h.contains(':') && !h.startsWith("[")) "[$h]" else h
    return ServerUrl.parseOrNull("http://$authority:$port")
}

/** Validated, de-duplicated (by URL) servers, sorted by name. */
fun ServerDiscovery.servers(): Flow<List<DiscoveredServer>> =
    services()
        .map { list -> list.mapNotNull { it.toServer() }.distinctBy { it.url }.sortedBy { it.name.lowercase() } }
        .distinctUntilChanged()
