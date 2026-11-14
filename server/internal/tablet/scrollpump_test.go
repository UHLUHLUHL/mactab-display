package tablet

import (
	"math"
	"sync"
	"testing"
	"time"
)

// Steps made every 8.3 ms that arrive bunched still come out as one even step per tick,
// and nothing is lost.
func TestScrollPumpEvensOutBunchedArrivals(t *testing.T) {
	var mu sync.Mutex
	var now int64 = 1_000_000 // Mac µs
	var out []float64
	clock := func() int64 { mu.Lock(); defer mu.Unlock(); return now }
	p := &scrollPump{path: []pathPoint{{tUs: 0}}, minLag: 1_000_000, post: func(dx, dy float64) { out = append(out, dy) },
		stop: make(chan struct{}), done: make(chan struct{}), nowUs: clock, delayUs: scrollPumpDelay.Microseconds()}
	const period = 8333
	// Step k is made at tablet time k·period; arrivals alternate 2 ms and 9 ms late.
	for k := 1; k <= 60; k++ {
		lag := int64(2000)
		if k%2 == 0 {
			lag = 9000
		}
		arrive := 1_000_000 + int64(k)*period + lag
		for tick := now + period; tick <= arrive; tick += period { // ticks before this arrival
			mu.Lock()
			now = tick
			mu.Unlock()
			p.tick()
		}
		p.add(int64(k)*period, 0, 10)
	}
	close(p.stop)
	close(p.done)
	x, y := p.path[len(p.path)-1].x-p.posted[0], p.path[len(p.path)-1].y-p.posted[1]
	total := y
	for _, v := range out {
		total += v
	}
	if x != 0 || math.Abs(total-600) > 1e-9 {
		t.Fatalf("total %v, want 600", total)
	}
	// After the start, every tick moves 10 points (±1 for the tick's phase against the steps).
	for i, v := range out[4 : len(out)-1] {
		if math.Abs(v-10) > 1 {
			t.Fatalf("tick %d moved %v: %v", i+4, v, out)
		}
	}
}

func TestScrollPumpFinishReturnsTheRest(t *testing.T) {
	p := newScrollPump(0, func() int64 { return 0 }, time.Hour, func(dx, dy float64) {})
	p.add(8333, 3, 4)
	p.add(16666, 1, 1)
	if dx, dy := p.finish(); dx != 4 || dy != 5 {
		t.Fatalf("rest %v,%v", dx, dy)
	}
}
