package com.androidmac.client

import android.content.Context
import android.content.pm.ActivityInfo

/** Tablet-side settings. Resolution, frame rate and mode are chosen on the Mac. */
class ClientSettings(context: Context) {
    private val prefs = context.getSharedPreferences("settings", Context.MODE_PRIVATE)

    init {
        // One-time migration: upgrading from single-mode MacTab should not bypass the new mode picker on launch.
        if (!prefs.getBoolean("autoConnectDefaultOffMigrated", false)) {
            prefs.edit()
                .putBoolean("autoConnect", false)
                .putBoolean("autoConnectDefaultOffMigrated", true)
                .apply()
        }
    }

    var fingerGestures: Boolean
        get() = prefs.getBoolean("fingerGestures", true)
        set(v) = prefs.edit().putBoolean("fingerGestures", v).apply()
    /** How decoded frames are shown: "smooth" (paced to the capture cadence) or "latency" (as soon as decoded). */
    var presentMode: String
        get() = if (prefs.getString("presentMode", "smooth") == "latency") "latency" else "smooth"
        set(v) = prefs.edit().putString("presentMode", if (v == "latency") "latency" else "smooth").apply()
    /** "auto", "landscape" or "portrait". */
    var orientation: String
        get() = prefs.getString("orientation", "auto") ?: "auto"
        set(v) = prefs.edit().putString("orientation", v).apply()
    /** Floating control opacity, 0.2–1. */
    var overlayAlpha: Float
        get() = prefs.getFloat("overlayAlpha", 0.8f).coerceIn(0.2f, 1f)
        set(v) = prefs.edit().putFloat("overlayAlpha", v.coerceIn(0.2f, 1f)).apply()
    /** Floating bubble: on the right edge, and its height as a share of the free space. */
    var bubbleRight: Boolean
        get() = prefs.getBoolean("bubbleRight", true)
        set(v) = prefs.edit().putBoolean("bubbleRight", v).apply()
    var bubbleY: Float
        get() = prefs.getFloat("bubbleY", 0.45f)
        set(v) = prefs.edit().putFloat("bubbleY", v).apply()
    /** Connect to [lastMac] as soon as it is found on the network. */
    var autoConnect: Boolean
        get() = prefs.getBoolean("autoConnect", false)
        set(v) = prefs.edit().putBoolean("autoConnect", v).apply()
    /** mDNS service name of the last Mac connected to, "" if none. */
    var lastMac: String
        get() = prefs.getString("lastMac", "") ?: ""
        set(v) = prefs.edit().putString("lastMac", v).apply()
    /** "display" (extend/tablet monitor) or "inputshare" (Mac keyboard/mouse sharing). */
    var connectionMode: String
        get() = prefs.getString("connectionMode", "display") ?: "display"
        set(v) = prefs.edit().putString("connectionMode", if (v == "inputshare") "inputshare" else "display").apply()

    val requestedOrientation: Int get() = when (orientation) {
        "landscape" -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
        "portrait" -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
        else -> ActivityInfo.SCREEN_ORIENTATION_FULL_USER
    }
}
