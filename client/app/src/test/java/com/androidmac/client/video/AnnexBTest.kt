package com.androidmac.client.video

import org.junit.Assert.*
import org.junit.Test

class AnnexBTest {
    @Test fun splitsMixedStartCodesWithoutSplittingEscapedPayload() {
        val b = byteArrayOf(0,0,0,1,0x67,0,0,3,1,0,0,1,0x68,4,0,0,0,1,0x65,5)
        val nals = AnnexB.split(b)
        assertEquals(listOf(7,8,5), nals.map { AnnexB.type(it, false) })
        assertArrayEquals(b, nals.fold(byteArrayOf()) { a, n -> a + n })
    }
    @Test fun rejectsMissingStartCodeAndEmptyNal() {
        assertThrows(IllegalArgumentException::class.java) { AnnexB.split(byteArrayOf(1,2,3)) }
        assertThrows(IllegalArgumentException::class.java) { AnnexB.type(byteArrayOf(0,0,1), false) }
    }
}
