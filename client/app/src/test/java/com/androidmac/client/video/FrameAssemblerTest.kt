package com.androidmac.client.video

import org.junit.Assert.*
import org.junit.Test

class FrameAssemblerTest {
    private val output = mutableListOf<EncodedFrame>()
    private val recoveries = mutableListOf<String>()
    private fun assembler() = FrameAssembler(17, 1, { output.add(it) }, { recoveries.add(it) })
    private fun p(id: Long, type: Int = 2, index: Int = 0, count: Int = 1, send: Long = 0, last: Long = 0) =
        VideoPacket(if (type == 1) 3 else 0, type, 17, id, id, send, last, 1, index, count, id * 8333,
            byteArrayOf((id * 10 + index).toByte()))

    @Test fun reorderedFragmentsAndFramesFeedInOrder() {
        val a = assembler(); a.accept(p(1, 1), 0)
        a.accept(p(3), 100); a.accept(p(2, index = 1, count = 2, send = 1000, last = 1000), 200)
        a.accept(p(2, index = 0, count = 2, last = 1000), 300)
        assertEquals(listOf(1L, 2L, 3L), output.map { it.frameId })
        assertArrayEquals(byteArrayOf(20, 21), output[1].data)
        assertTrue(recoveries.isEmpty())
    }
    @Test fun pacingDeadlineIsBasedOnRemainingSendOffset() {
        val a = assembler(); a.accept(p(1, 1, 0, 2, 0, 7000), 1000)
        a.poll(8000); assertTrue(recoveries.isEmpty())
        a.accept(p(1, 1, 1, 2, 7000, 7000), 8500)
        assertEquals(1, output.size)
    }
    @Test fun wholeMissingFrameRequiresIdrAndBlocksDependentP() {
        val a = assembler(); a.accept(p(1, 1), 0); a.accept(p(3), 100)
        a.poll(2099); assertTrue(recoveries.isEmpty())
        a.poll(2100); a.accept(p(4), 2200)
        assertEquals(listOf(1L), output.map { it.frameId })
        assertTrue(a.waitingForIdr)
        a.accept(p(5, 1), 2300); a.accept(p(6), 2400)
        assertEquals(listOf(1L, 5L, 6L), output.map { it.frameId })
    }
    @Test fun missingKnownNonReferenceFrameCanBeSkipped() {
        val a = assembler(); a.accept(p(1, 1), 0)
        a.accept(p(2, 4, 0, 2), 100); a.accept(p(3), 200); a.poll(2100)
        assertEquals(listOf(1L, 3L), output.map { it.frameId }); assertTrue(recoveries.isEmpty())
    }
    @Test fun missingReferenceFrameWithoutLaterTrafficStillExpires() {
        val a = assembler(); a.accept(p(1, 1), 0); a.accept(p(2, 2, 0, 2), 100)
        a.poll(2100); assertTrue(a.waitingForIdr); assertEquals(1, recoveries.size)
    }
    @Test fun duplicateOldSessionAndOldConfigCannotAffectDecoder() {
        val a = assembler(); a.accept(p(1, 1).copy(sessionId = 16), 0)
        a.accept(p(1, 1).copy(configId = 2), 0); assertTrue(output.isEmpty())
        a.accept(p(1, 1), 0); a.accept(p(1, 1), 100); assertEquals(1, output.size)
    }
    @Test fun frameIdsWrapWithoutStalling() {
        val a = assembler(); a.accept(p(0xffffffffL, 1), 0); a.accept(p(0), 100)
        assertEquals(listOf(0xffffffffL, 0L), output.map { it.frameId })
    }
    @Test fun inconsistentFragmentMetadataTriggersRecovery() {
        val a = assembler(); a.accept(p(1, 1, 0, 2), 0)
        a.accept(p(1, 1, 1, 3), 100); assertEquals(listOf("inconsistent_frame"), recoveries)
    }
    @Test fun lateFinalFragmentCannotResurrectExpiredReference() {
        val a = assembler(); a.accept(p(1, 1), 0); a.accept(p(2, 2, 0, 2), 100)
        a.accept(p(2, 2, 1, 2), 2200); assertTrue(a.waitingForIdr); assertEquals(1, output.size)
    }
}
