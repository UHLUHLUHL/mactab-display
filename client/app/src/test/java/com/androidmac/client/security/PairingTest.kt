package com.androidmac.client.security

import org.junit.Assert.assertEquals
import org.junit.Test

class PairingTest {
    // Shared with the Mac's pairing_test.go.
    @Test fun codeVector() {
        val code = Pairing.code("11".repeat(32), "22".repeat(32), ByteArray(32) { 3 }, ByteArray(32) { 4 })
        assertEquals("870987", code)
    }
    @Test fun commitVector() {
        assertEquals("6693014dc4b85c27c069eabf1f08a1fffc6561d1452164899b0ada78fd7b161a",
            Pairing.commit(ByteArray(32) { 4 }).joinToString("") { "%02x".format(it) })
    }
}
