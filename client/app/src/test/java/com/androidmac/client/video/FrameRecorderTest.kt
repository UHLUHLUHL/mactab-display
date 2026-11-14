package com.androidmac.client.video

import org.junit.Assert.*
import org.junit.Test

class FrameRecorderTest {
    private fun row(r: FrameRecorder, k: Long) {
        val base = 1_000_000_000L + k * 8_333_000L
        r.record(100 + k, 5_000_000 + k * 8_333, base - 20_000_000, base - 15_000_000, base - 14_000_000,
            base - 14_000_000, base - 13_900_000, base - 8_000_000, base, 40_000 + k.toInt(), k == 0L)
    }

    @Test fun drainsEveryRowOnceWithContinuousSeqAndRelativeTimes() {
        val r = FrameRecorder(capacity = 256)
        for (k in 0L until 20) row(r, k)
        val lines = ArrayList<String>()
        r.drain(offsetUs = 4_000_000, uncertaintyUs = 300) { lines.add(it) }
        assertEquals(3, lines.size) // H + 16 + 4
        assertTrue(lines[0], lines[0].startsWith("H seq=") && lines[0].contains("base=1000000000 off=4000000 unc=300 frames=20 lost=0"))
        val seqs = lines.map { it.substringAfter("seq=").substringBefore(' ').toLong() }
        assertEquals(listOf(seqs[0], seqs[0] + 1, seqs[0] + 2), seqs)
        val frames = lines.drop(1).flatMap { it.substringAfter(' ').substringAfter(' ').split(';') }
        assertEquals(20, frames.size)
        val f0 = frames[0].split(',')
        // id, cap (mac 5 s − off 4 s = tablet 1 s = base → 0), first −20 ms, …, release 0, size, idr
        assertEquals(listOf("100", "0", "-20000", "-15000", "-14000", "-14000", "-13900", "-8000", "0", "40000", "1", "0", "0"), f0)
        assertEquals("8333", frames[1].split(',')[8])
        val again = ArrayList<String>()
        r.drain(4_000_000, 300) { again.add(it) }
        assertTrue(again.isEmpty())
    }

    @Test fun unknownOffsetLeavesCaptureEmptyAndOverrunReportsLostRows() {
        val r = FrameRecorder(capacity = 64)
        for (k in 0L until 100) row(r, k)
        val lines = ArrayList<String>()
        r.drain(null, null) { lines.add(it) }
        assertTrue(lines[0], lines[0].contains("off=? unc=? frames=48 lost=52"))
        assertEquals("", lines[1].substringAfter(' ').substringAfter(' ').split(';')[0].split(',')[1])
        r.skip(); row(r, 100)
        val next = ArrayList<String>()
        r.drain(null, null) { next.add(it) }
        assertTrue(next[0].contains("frames=1 lost=0"))
    }
}
