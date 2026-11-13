package com.androidmac.client.service

/**
 * Rate limit for keyframe requests. A request inside [intervalUs] of the last one sent is not lost:
 * one deferred send is planned for when the interval ends, and it goes out only if the IDR is still
 * missing then. Thread safe; the caller does the actual scheduling.
 */
class KeyframeThrottle(private val intervalUs: Long = 200_000) {
    private var sent = false
    private var lastSentUs = 0L
    /** A deferred send is planned and has not fired yet. */
    var pending = false; private set

    /** [SEND_NOW], [ALREADY_PLANNED], or the delay in µs after which [fire] should run. */
    @Synchronized fun request(nowUs: Long): Long {
        if (!sent || nowUs - lastSentUs >= intervalUs) {
            sent = true; lastSentUs = nowUs; pending = false // a planned send would only repeat this one
            return SEND_NOW
        }
        if (pending) return ALREADY_PLANNED
        pending = true
        return lastSentUs + intervalUs - nowUs
    }

    /** The planned time came: whether to send now. [stillNeeded] is false once the IDR arrived. */
    @Synchronized fun fire(nowUs: Long, stillNeeded: Boolean): Boolean {
        if (!pending) return false
        pending = false
        if (!stillNeeded) return false
        sent = true; lastSentUs = nowUs
        return true
    }

    @Synchronized fun cancel() { pending = false }

    companion object {
        const val SEND_NOW = 0L
        const val ALREADY_PLANNED = -1L
    }
}
