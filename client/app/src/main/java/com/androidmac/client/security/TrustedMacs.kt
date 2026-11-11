package com.androidmac.client.security

import android.content.Context

/** Fingerprints of the Macs this tablet paired with, with a display name. */
class TrustedMacs(context: Context) {
    private val prefs = context.getSharedPreferences("trusted_macs", Context.MODE_PRIVATE)
    fun contains(fp: String) = prefs.contains(fp)
    fun add(fp: String, name: String) { prefs.edit().putString(fp, name).apply() }
    fun remove(fp: String) { prefs.edit().remove(fp).apply() }
    fun clear() { prefs.edit().clear().apply() }
    /** Fingerprint → name. */
    fun all(): Map<String, String> = prefs.all.mapValues { it.value as? String ?: "" }
}
