package monoclock

import (
	"testing"
	"time"
)

func TestNowMicrosAdvances(t *testing.T) {
	a := NowMicros()
	time.Sleep(20 * time.Millisecond)
	b := NowMicros()
	if d := b - a; d < 15_000 || d > 500_000 {
		t.Fatalf("20 ms sleep measured as %d µs", d)
	}
}
