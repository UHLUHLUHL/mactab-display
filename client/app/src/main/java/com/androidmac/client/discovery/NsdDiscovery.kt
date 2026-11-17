package com.androidmac.client.discovery

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.callbackFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlin.coroutines.resume

/** A Mac's service; [lost] means it stopped advertising (only [name] is set then). */
data class DiscoveredServer(val name: String, val host: String, val port: Int, val lost: Boolean = false)

class NsdDiscovery(context: Context) {
    private val manager = context.getSystemService(NsdManager::class.java)
    @Suppress("DEPRECATION")
    fun discover(): Flow<DiscoveredServer> = callbackFlow {
        // API 33 resolution is serialized; sharing one listener for concurrent requests fails.
        val queue = Channel<NsdServiceInfo>(16)
        val resolver = launch {
            for (service in queue) {
                val resolved = suspendCancellableCoroutine<NsdServiceInfo?> { c ->
                    manager.resolveService(service, object : NsdManager.ResolveListener {
                        override fun onResolveFailed(info: NsdServiceInfo, code: Int) { if (c.isActive) c.resume(null) }
                        override fun onServiceResolved(info: NsdServiceInfo) { if (c.isActive) c.resume(info) }
                    })
                } ?: continue
                if (resolved.attributes["proto"]?.toString(Charsets.UTF_8) != "2") continue
                val address = resolved.host?.hostAddress ?: continue
                trySend(DiscoveredServer(resolved.serviceName, address, resolved.port))
            }
        }
        val listener = object : NsdManager.DiscoveryListener {
            override fun onDiscoveryStarted(type: String) = Unit
            override fun onDiscoveryStopped(type: String) = Unit
            override fun onServiceFound(info: NsdServiceInfo) { queue.trySend(info) }
            override fun onServiceLost(info: NsdServiceInfo) { trySend(DiscoveredServer(info.serviceName, "", 0, lost = true)) }
            override fun onStartDiscoveryFailed(type: String, code: Int) { close(IllegalStateException("mDNS: $code")) }
            override fun onStopDiscoveryFailed(type: String, code: Int) = Unit
        }
        manager.discoverServices("_androidmac._tcp.", NsdManager.PROTOCOL_DNS_SD, listener)
        awaitClose { resolver.cancel(); queue.close(); runCatching { manager.stopServiceDiscovery(listener) } }
    }
}
