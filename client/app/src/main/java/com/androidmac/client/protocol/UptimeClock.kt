package com.androidmac.client.protocol

import android.os.Build
import android.os.SystemClock
import android.view.MotionEvent

object UptimeClock {
    fun nowUs(): Long = if (Build.VERSION.SDK_INT >= 35) SystemClock.uptimeNanos() / 1000 else System.nanoTime() / 1000
    fun eventUs(event: MotionEvent, history: Int = -1): Long = when {
        Build.VERSION.SDK_INT >= 34 && history >= 0 -> event.getHistoricalEventTimeNanos(history) / 1000
        Build.VERSION.SDK_INT >= 34 -> event.eventTimeNanos / 1000
        history >= 0 -> event.getHistoricalEventTime(history) * 1000
        else -> event.eventTime * 1000
    }
}
