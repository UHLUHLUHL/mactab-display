package session

import (
	"fmt"
	"sync"
	"time"
)

// uplinkGapThreshold is the silence on one tablet→Mac path that is worth a log
// line. Both paths carry one message a second when the tablet is idle (control
// heartbeat and stats; clock ping), so anything shorter is normal.
const uplinkGapThreshold = 1500 * time.Millisecond

// Uplink paths watched by uplinkWatch.
const (
	pathTCP = iota // control connection lines
	pathUDP        // clock pings
)

// uplinkWatch compares the arrival gaps of the tablet's TCP control lines and
// UDP clock pings. When one path resumes after a long gap it reports both gaps,
// telling a radio stall (both silent) from TCP retransmission backoff (only TCP
// silent). It only observes; no session decision depends on it.
type uplinkWatch struct {
	mu   sync.Mutex
	sid  uint32
	last [2]time.Time     // latest arrival per path
	gap  [2]time.Duration // the gap that ended at last[path]
}

// note records an arrival on path for session sid at now. It returns a log line
// when this arrival ends a gap of at least uplinkGapThreshold, else "".
func (w *uplinkWatch) note(path int, sid uint32, now time.Time) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if sid != w.sid {
		w.sid, w.last, w.gap = sid, [2]time.Time{}, [2]time.Duration{}
	}
	prev := w.last[path]
	w.last[path] = now
	if prev.IsZero() {
		return ""
	}
	gap := now.Sub(prev)
	w.gap[path] = gap
	if gap < uplinkGapThreshold {
		return ""
	}
	other := 1 - path
	og := "none yet"
	if !w.last[other].IsZero() {
		// The other path's silence within this gap: the current one, or the part of
		// its latest gap that overlapped this one, whichever is longer.
		d := now.Sub(w.last[other])
		if w.last[other].After(prev) {
			from := w.last[other].Add(-w.gap[other])
			if from.Before(prev) {
				from = prev
			}
			d = max(d, w.last[other].Sub(from))
		}
		og = fmt.Sprintf("%dms", d.Milliseconds())
	}
	gaps := [2]string{}
	gaps[path] = fmt.Sprintf("%dms", gap.Milliseconds())
	gaps[other] = og
	resumed := [2]string{"tcp", "udp"}[path]
	return fmt.Sprintf("uplink %s resumed: tcp gap=%s udp gap=%s", resumed, gaps[pathTCP], gaps[pathUDP])
}
