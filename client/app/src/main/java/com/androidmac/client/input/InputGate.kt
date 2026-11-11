package com.androidmac.client.input

/** Shared by control and UI. An early frame or early active alone cannot enable input. */
class InputGate {
    var configId = 0; private set
    private var video = false
    private var active = false
    private var rendered = false
    val enabled: Boolean get() = configId != 0 && active && (!video || rendered)
    fun prepare(id: Int, hasVideo: Boolean) { configId = id; video = hasVideo; active = false; rendered = false }
    fun activate(id: Int) { if (id == configId) active = true }
    fun rendered(id: Int) { if (id == configId) rendered = true }
    fun close() { configId = 0; active = false; rendered = false }
}
