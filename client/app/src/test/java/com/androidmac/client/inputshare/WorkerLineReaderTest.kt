package com.androidmac.client.inputshare

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Test
import java.io.BufferedReader
import java.io.IOException
import java.io.StringReader

class WorkerLineReaderTest {
    private fun reader(s: String) = BufferedReader(StringReader(s))

    @Test
    fun readsLinesAndKeepsTheRestBufferedForTheSession() {
        val r = reader("{\"type\":\"hello\"}\r\n{\"type\":\"ping\"}\n")
        assertEquals("{\"type\":\"hello\"}", InputWorkerService.readBoundedLine(r, 4096))
        // The session reuses the same reader, so bytes after the hello must not be lost.
        assertEquals("{\"type\":\"ping\"}", r.readLine())
    }

    @Test
    fun acceptsALineOfExactlyTheLimit() {
        val line = "a".repeat(4096)
        assertEquals(line, InputWorkerService.readBoundedLine(reader("$line\n"), 4096))
    }

    @Test
    fun refusesAnOversizedLineWithoutWaitingForItsEnd() {
        // No newline at all: an unauthenticated peer streaming bytes must be cut off at the limit.
        assertThrows(IOException::class.java) {
            InputWorkerService.readBoundedLine(reader("a".repeat(5000)), 4096)
        }
    }

    @Test
    fun returnsNullAtEndOfStream() {
        assertNull(InputWorkerService.readBoundedLine(reader(""), 4096))
        assertNull(InputWorkerService.readBoundedLine(reader("partial"), 4096))
    }
}
