//go:build darwin

// Package monoclock reads the Mac monotonic clock used by protocol v2
// (section 2): mach_continuous_time in microseconds, including sleep.
package monoclock

/*
#include <mach/mach_time.h>
#include <stdint.h>

static int64_t mtNowMicros(void) {
    static mach_timebase_info_data_t tb;
    if (tb.denom == 0) mach_timebase_info(&tb);
    uint64_t t = mach_continuous_time();
    // ticks * numer / denom = ns; split to avoid overflow.
    uint64_t ns = (t / tb.denom) * tb.numer + (t % tb.denom) * tb.numer / tb.denom;
    return (int64_t)(ns / 1000);
}
*/
import "C"

// NowMicros returns the current mach_continuous_time in microseconds.
func NowMicros() int64 { return int64(C.mtNowMicros()) }
