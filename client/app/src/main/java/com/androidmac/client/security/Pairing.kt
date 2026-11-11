package com.androidmac.client.security

import java.security.MessageDigest
import java.security.SecureRandom

/**
 * Pairing values shared with the Mac (protocol v2 6.5). Fingerprints are the SHA-256 of a DER certificate as
 * lowercase hex; the code hash takes their raw bytes.
 */
object Pairing {
    const val NONCE_SIZE = 32
    private const val COMMIT_LABEL = "MacTab pair commit v1"
    private const val CODE_LABEL = "MacTab pair code v1"

    fun nonce(): ByteArray = ByteArray(NONCE_SIZE).also { SecureRandom().nextBytes(it) }

    fun fingerprint(der: ByteArray): String = MessageDigest.getInstance("SHA-256").digest(der).toHex()

    fun commit(nonce: ByteArray): ByteArray = MessageDigest.getInstance("SHA-256").run {
        update(COMMIT_LABEL.toByteArray()); update(nonce); digest()
    }

    fun code(macFp: String, tabFp: String, macNonce: ByteArray, tabNonce: ByteArray): String {
        require(macNonce.size == NONCE_SIZE && tabNonce.size == NONCE_SIZE) { "pairing nonce size" }
        val h = MessageDigest.getInstance("SHA-256").run {
            update(CODE_LABEL.toByteArray()); update(macFp.hexBytes()); update(tabFp.hexBytes())
            update(macNonce); update(tabNonce); digest()
        }
        val n = ((h[0].toLong() and 0xff) shl 24) or ((h[1].toLong() and 0xff) shl 16) or
            ((h[2].toLong() and 0xff) shl 8) or (h[3].toLong() and 0xff)
        return "%06d".format(n % 1_000_000)
    }

    private fun ByteArray.toHex() = joinToString("") { "%02x".format(it) }
    private fun String.hexBytes(): ByteArray {
        require(length == 64) { "fingerprint length" }
        return ByteArray(32) { substring(it * 2, it * 2 + 2).toInt(16).toByte() }
    }
}
