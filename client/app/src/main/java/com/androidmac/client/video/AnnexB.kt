package com.androidmac.client.video

object AnnexB {
    /** Returns NALs including their start codes. Rejects malformed/truncated access units. */
    fun split(data: ByteArray): List<ByteArray> {
        val starts = ArrayList<Int>()
        var i = 0
        while (i + 2 < data.size) {
            if (data[i] == 0.toByte() && data[i + 1] == 0.toByte()) {
                val n = if (data[i + 2] == 1.toByte()) 3 else if (i + 3 < data.size && data[i + 2] == 0.toByte() && data[i + 3] == 1.toByte()) 4 else 0
                if (n != 0) { starts.add(i); i += n; continue }
            }
            i++
        }
        require(starts.isNotEmpty() && starts[0] == 0) { "Annex-B start code missing" }
        return starts.mapIndexed { n, start -> data.copyOfRange(start, starts.getOrElse(n + 1) { data.size }) }
    }
    fun type(nal: ByteArray, hevc: Boolean): Int {
        val start = if (nal[2] == 1.toByte()) 3 else 4
        require(nal.size > start + if (hevc) 1 else 0)
        return if (hevc) (nal[start].toInt() ushr 1) and 63 else nal[start].toInt() and 31
    }
}
