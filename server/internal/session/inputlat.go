package session

import (
	"log"
	"slices"
	"sync/atomic"

	"github.com/luke/android-mac/server/internal/protov2"
)

// clockOffset is the tablet's latest clock offset for one session. The tablet
// computes it as ((t2−t1)+(t3−t4))/2 with t1, t4 on its uptime clock and t2, t3
// on the Mac clock (ServeInputUDP), so Mac time = tablet time + offset.
type clockOffset struct {
	sid      atomic.Uint32
	offsetUs atomic.Int64
}

// SetClockOffset stores the clock offset the tablet of session sid reported in stats.
// Safe from any goroutine.
func (e *Engine) SetClockOffset(sid uint32, offsetUs int64) {
	if e == nil {
		return
	}
	e.clock.sid.Store(0) // readers see either no offset or a complete one
	e.clock.offsetUs.Store(offsetUs)
	e.clock.sid.Store(sid)
}

// latencyWindow collects input latencies on the engine goroutine and logs their
// percentiles about once a second. The buffers are fixed: no allocation per sample.
type latencyWindow struct {
	recv, post [1024]int64 // µs: tablet event → Mac read, → after Handle (CGEventPost)
	n          int
	dropped    int
	startUs    int64
}

const latencyWindowUs = 1_000_000

// add records one message; it flushes the previous window first when a second has passed.
func (w *latencyWindow) add(recvUs, postUs, nowUs int64) {
	if w.n > 0 && nowUs-w.startUs >= latencyWindowUs {
		w.flush(nowUs)
	}
	if w.n == 0 && w.dropped == 0 {
		w.startUs = nowUs
	}
	if w.n == len(w.recv) {
		w.dropped++
		return
	}
	w.recv[w.n], w.post[w.n] = recvUs, postUs
	w.n++
}

func (w *latencyWindow) flush(nowUs int64) {
	r, p := w.recv[:w.n], w.post[:w.n]
	slices.Sort(r)
	slices.Sort(p)
	log.Printf("input latency (%d msgs over %d ms): tablet event→Mac read p50 %.1f p95 %.1f max %.1f ms; →after post p50 %.1f p95 %.1f max %.1f ms",
		w.n+w.dropped, (nowUs-w.startUs)/1000,
		ms(pct(r, 50)), ms(pct(r, 95)), ms(r[len(r)-1]), ms(pct(p, 50)), ms(pct(p, 95)), ms(p[len(p)-1]))
	w.n, w.dropped = 0, 0
}

// pct is the nearest-rank percentile of sorted, non-empty v.
func pct(v []int64, p int) int64 {
	i := (len(v)*p+99)/100 - 1
	return v[max(0, min(i, len(v)-1))]
}

func ms(us int64) float64 { return float64(us) / 1000 }

// eventTimeUs returns the tablet event time of the newest pen sample in m, or
// false for messages that carry none.
func eventTimeUs(m *protov2.Message) (int64, bool) {
	switch m.Header.MsgType {
	case protov2.MsgPenSamples:
		if len(m.Samples) == 0 {
			return 0, false
		}
		return m.Samples[len(m.Samples)-1].EventTimeUs, true
	case protov2.MsgPenState:
		return m.Sample.EventTimeUs, true
	}
	return 0, false
}

// measure records the latency of pen message m of the current session, read at
// m.RecvUs and handled (posted) by postUs on the Mac clock. Values outside
// −50 ms…10 s mean a stale or unsynced clock offset and are skipped.
func (e *Engine) measure(m *protov2.Message, postUs int64) {
	sid := e.sid.Load()
	if m.RecvUs == 0 || sid == 0 || m.Header.SessionID != sid || e.clock.sid.Load() != sid {
		return
	}
	ev, ok := eventTimeUs(m)
	if !ok {
		return
	}
	macEv := ev + e.clock.offsetUs.Load()
	recv, post := m.RecvUs-macEv, postUs-macEv
	if recv < -50_000 || post > 10_000_000 {
		return
	}
	e.lat.add(recv, post, postUs)
}
