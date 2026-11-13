package video

import (
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Sender paces frames out over UDP (protocol v2 3.3): the packets of a
// frame follow their planned send offsets, and the next frame starts
// only after the previous one has been sent.
type Sender struct {
	conn net.Conn
	pk   Packetizer

	mu        sync.Mutex
	busyUntil time.Time // when the queued frames are expected to be sent
	queue     chan job
	done      chan struct{}
	closeOnce sync.Once

	// Sent and Errors count datagrams and Frames the frames whose datagrams
	// have all been handed to the socket; read them only for logging.
	Sent, Errors, Frames atomic.Uint64
}

type job struct {
	pkts    [][]byte
	offsets []uint32
}

// NewSender sends to conn (a connected UDP socket) for session sid.
func NewSender(conn net.Conn, sid uint32, rateBps int64) *Sender {
	s := &Sender{
		conn:  conn,
		pk:    Packetizer{SessionID: sid, RateBps: rateBps},
		queue: make(chan job, 8),
		done:  make(chan struct{}),
	}
	go s.run()
	return s
}

// Enqueue assigns the next frameId to f and queues it. Encoded frames are
// never dropped here: a gap in frameId makes the tablet wait for an IDR,
// so overload must be handled before encoding (see Backlog).
func (s *Sender) Enqueue(f Frame) {
	s.mu.Lock()
	pkts, offsets := s.pk.Packets(f)
	now := time.Now()
	if s.busyUntil.Before(now) {
		s.busyUntil = now
	}
	last := time.Duration(offsets[len(offsets)-1]) * time.Microsecond
	s.busyUntil = s.busyUntil.Add(last + 50*time.Microsecond)
	s.mu.Unlock()
	select {
	case s.queue <- job{pkts, offsets}:
	case <-s.done:
	}
}

// Backlog is how long the queued frames still need to leave. The capture
// side skips frames before encoding while it exceeds a frame interval
// (design doc 6, buffer policy).
func (s *Sender) Backlog() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := time.Until(s.busyUntil); d > 0 {
		return d
	}
	return 0
}

// Close stops sending; queued frames are dropped.
func (s *Sender) Close() {
	s.closeOnce.Do(func() { close(s.done) })
}

func (s *Sender) run() {
	for {
		select {
		case j := <-s.queue:
			start := time.Now()
			for i, p := range j.pkts {
				waitUntil(start.Add(time.Duration(j.offsets[i]) * time.Microsecond))
				if _, err := s.conn.Write(p); err != nil {
					s.Errors.Add(1) // e.g. ENOBUFS: the datagram is lost on the Mac
				} else {
					s.Sent.Add(1)
				}
			}
			s.Frames.Add(1)
		case <-s.done:
			return
		}
	}
}

// waitUntil sleeps for long waits and spins for the last stretch, since
// timer wakeups are too coarse for sub-millisecond packet spacing.
func waitUntil(t time.Time) {
	for {
		d := time.Until(t)
		if d <= 0 {
			return
		}
		if d > time.Millisecond {
			time.Sleep(d - 500*time.Microsecond)
			continue
		}
		for time.Now().Before(t) {
		}
		return
	}
}
