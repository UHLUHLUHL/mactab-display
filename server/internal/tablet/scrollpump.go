package tablet

import (
	"sync"
	"time"
)

// scrollPump re-times a finger scroll onto a steady clock. The tablet samples the fingers every
// 8.3 ms, as often as the Mac's display refreshes, but the steps arrive here 5–13 ms after they
// were made (2026-11-14, home Wi-Fi). Posted on arrival, some display frames got two steps and some
// none, so apps drew a new frame for only 35–99 of 120 refreshes a second while scrolling and the
// content moved in uneven jumps. The pump keeps the fingers' path on the tablet's clock and, every
// tick, posts the movement up to a point a little behind the newest step: the same distance in the
// end, spread evenly over the ticks, at the cost of about [scrollPumpDelay] of extra latency.
type scrollPump struct {
	mu      sync.Mutex
	path    []pathPoint // the fingers' cumulative movement in Mac points, by tablet time
	minLag  int64       // smallest Mac arrival − tablet event time seen in this scroll (µs)
	posted  [2]float64  // movement posted so far
	post    func(dx, dy float64)
	stop    chan struct{}
	done    chan struct{}
	nowUs   func() int64
	delayUs int64
}

type pathPoint struct {
	tUs  int64 // tablet event time
	x, y float64
}

// scrollPumpDelay is how far behind the quickest arrival the pump follows the path. The arrivals
// measured spread over about 8 ms (p5–p95), so a point is nearly always here by then; one that is
// not is covered by going on at the last speed for up to [scrollPumpLookahead], one tablet sample.
const (
	scrollPumpDelay     = 10 * time.Millisecond
	scrollPumpLookahead = 8333 * time.Microsecond
)

func newScrollPump(tabletUs int64, nowUs func() int64, every time.Duration, post func(dx, dy float64)) *scrollPump {
	p := &scrollPump{
		path: []pathPoint{{tUs: tabletUs}}, minLag: nowUs() - tabletUs, post: post,
		stop: make(chan struct{}), done: make(chan struct{}), nowUs: nowUs, delayUs: scrollPumpDelay.Microseconds(),
	}
	go p.run(every)
	return p
}

// add records a step of (dx, dy) points the fingers made at tablet time tabletUs.
func (p *scrollPump) add(tabletUs int64, dx, dy float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if lag := p.nowUs() - tabletUs; lag < p.minLag {
		p.minLag = lag
	}
	last := p.path[len(p.path)-1]
	if tabletUs <= last.tUs { // out of order or same time: merge into the newest point
		tabletUs = last.tUs + 1
	}
	p.path = append(p.path, pathPoint{tUs: tabletUs, x: last.x + dx, y: last.y + dy})
}

func (p *scrollPump) run(every time.Duration) {
	defer close(p.done)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-tick.C:
			p.tick()
		}
	}
}

func (p *scrollPump) tick() {
	p.mu.Lock()
	x, y := p.at(p.nowUs() - p.minLag - p.delayUs)
	dx, dy := x-p.posted[0], y-p.posted[1]
	p.posted = [2]float64{x, y}
	p.mu.Unlock()
	if dx != 0 || dy != 0 {
		p.post(dx, dy)
	}
}

// at interpolates the path at tablet time t. Past the newest point, whose successor is still on
// its way, it goes on at the last step's speed for at most [scrollPumpLookahead]: waiting for
// the successor instead would hold the content still for a tick and then jump. It drops points no
// later tick needs. Called with mu held.
func (p *scrollPump) at(t int64) (float64, float64) {
	for len(p.path) > 2 && p.path[1].tUs <= t {
		p.path = p.path[1:]
	}
	a := p.path[0]
	if t <= a.tUs || len(p.path) == 1 {
		return a.x, a.y
	}
	b := p.path[1]
	if t > b.tUs {
		t = min(t, b.tUs+scrollPumpLookahead.Microseconds())
	}
	f := float64(t-a.tUs) / float64(b.tUs-a.tUs)
	return a.x + (b.x-a.x)*f, a.y + (b.y-a.y)*f
}

// finish stops the clock and returns the movement made but not yet posted.
func (p *scrollPump) finish() (float64, float64) {
	close(p.stop)
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	last := p.path[len(p.path)-1]
	return last.x - p.posted[0], last.y - p.posted[1]
}
