// Package pen applies the protocol v2 pen input rules (spec 4.5) and turns
// network messages into an ordered stream of tablet actions.
//
// The processor holds no OS state; a Sink performs the actual event
// injection. Time is passed in explicitly so the rules are testable.
package pen

import (
	"sort"
	"time"

	"github.com/luke/android-mac/server/internal/protov2"
)

// DownWait is how long contact samples may wait for their down event
// before the stroke is started implicitly (spec 4.5, tunable).
const DownWait = 8 * time.Millisecond

// Sink receives tablet actions in the order they must be injected.
type Sink interface {
	ProximityIn(s protov2.PenSample)
	ProximityOut(s protov2.PenSample)
	Down(s protov2.PenSample)
	Move(s protov2.PenSample) // contact or hover, see s.Contact()
	Up(s protov2.PenSample)
	Cancel(s protov2.PenSample)
	Buttons(s protov2.PenSample)
}

type pendingSample struct {
	sample  protov2.PenSample
	arrived time.Time
}

// Processor implements spec 4.5. It is not safe for concurrent use.
type Processor struct {
	sink Sink

	sessionID uint32
	configID  uint16

	lastSampleSeq uint32
	haveSampleSeq bool
	lastStateSeq  uint32

	inProximity  bool
	active       bool   // a stroke is down
	activeStroke uint32 // valid when active
	lastEnded    uint32 // highest stroke ID that ended (up/cancel)
	last         protov2.PenSample

	pendingStroke uint32
	pending       []pendingSample
}

// New returns a processor bound to a session and its first config.
func New(sink Sink, sessionID uint32, configID uint16) *Processor {
	return &Processor{sink: sink, sessionID: sessionID, configID: configID}
}

// LastStateSeq is the highest PenState stateSeq processed. The control
// layer compares it with ready.lastStateSeq (spec 6.1).
func (p *Processor) LastStateSeq() uint32 { return p.lastStateSeq }

// StrokeActive reports whether a stroke is down. configure must not be
// sent while it is true (spec 6.3).
func (p *Processor) StrokeActive() bool { return p.active }

// SetConfig switches to a new configId after the switch handshake.
func (p *Processor) SetConfig(configID uint16) { p.configID = configID }

// ConfigID is the active config, 0 before the first activation.
func (p *Processor) ConfigID() uint16 { return p.configID }

// Handle processes one decoded input message.
func (p *Processor) Handle(m protov2.Message, now time.Time) {
	if m.Header.SessionID != p.sessionID {
		return
	}
	switch m.Header.MsgType {
	case protov2.MsgPenSamples:
		if m.Header.ConfigID != p.configID {
			return
		}
		for _, s := range m.Samples {
			p.handleSample(s, now)
		}
	case protov2.MsgPenState:
		p.handleState(m)
	case protov2.MsgInputReset:
		p.ReleaseAll()
	}
}

// Tick starts strokes whose down event has not arrived within DownWait.
// Call it periodically (a few ms) and before handling each message.
func (p *Processor) Tick(now time.Time) {
	if len(p.pending) == 0 || now.Sub(p.pending[0].arrived) < DownWait {
		return
	}
	first := p.pending[0].sample
	if p.active {
		// The previous stroke's up is still in flight; close it first.
		p.sink.Cancel(p.last)
		p.endStroke(p.activeStroke)
	}
	p.startStroke(first)
	p.flushPending(first.SampleSeq)
}

// PendingDeadline reports when Tick must next run to start a stroke whose
// down has not arrived. ok is false when nothing is waiting.
func (p *Processor) PendingDeadline() (t time.Time, ok bool) {
	if len(p.pending) == 0 {
		return time.Time{}, false
	}
	return p.pending[0].arrived.Add(DownWait), true
}

// ReleaseAll lifts the pen and leaves proximity. Used for InputReset,
// heartbeat timeout and the 1 s ready/active timeout (spec 4.5, 6.1).
func (p *Processor) ReleaseAll() {
	p.pending = nil
	if p.active {
		p.sink.Cancel(p.last)
		p.endStroke(p.activeStroke)
	}
	if p.inProximity {
		p.sink.ProximityOut(p.last)
		p.inProximity = false
	}
}

func (p *Processor) handleSample(s protov2.PenSample, now time.Time) {
	if p.haveSampleSeq && s.SampleSeq <= p.lastSampleSeq {
		return // duplicate or late redundant copy
	}
	if !s.Contact() {
		// Hover: ignore while a stroke is down (its up is still in
		// flight) or before proximity in.
		if p.active || !p.inProximity {
			p.markSample(s)
			return
		}
		p.markSample(s)
		p.last = s
		p.sink.Move(s)
		return
	}
	if s.StrokeID <= p.lastEnded {
		p.markSample(s)
		return // late move after up must not start a new stroke
	}
	if p.active && s.StrokeID == p.activeStroke {
		p.markSample(s)
		p.last = s
		p.sink.Move(s)
		return
	}
	// Contact for a stroke whose down has not been processed yet.
	if len(p.pending) > 0 && p.pendingStroke != s.StrokeID {
		if s.StrokeID < p.pendingStroke {
			p.markSample(s)
			return
		}
		p.pending = nil // a newer stroke supersedes an unstarted one
	}
	p.pendingStroke = s.StrokeID
	p.pending = append(p.pending, pendingSample{sample: s, arrived: now})
	p.markSample(s)
}

func (p *Processor) markSample(s protov2.PenSample) {
	p.lastSampleSeq = s.SampleSeq
	p.haveSampleSeq = true
}

func (p *Processor) handleState(m protov2.Message) {
	if m.StateSeq <= p.lastStateSeq {
		return
	}
	p.lastStateSeq = m.StateSeq
	s := m.Sample
	stale := m.Header.ConfigID != p.configID

	switch m.Event {
	case protov2.PenUp, protov2.PenCancel:
		p.endEvent(m.Event, s, stale)
	case protov2.PenProximityOut:
		if p.active {
			p.sink.Cancel(p.last)
			p.endStroke(p.activeStroke)
		}
		if p.inProximity {
			if !stale {
				p.last = s
			}
			p.sink.ProximityOut(p.last)
			p.inProximity = false
		}
	case protov2.PenDown:
		if stale || s.StrokeID <= p.lastEnded {
			return
		}
		if p.active {
			if s.StrokeID == p.activeStroke {
				return // stroke was already started implicitly
			}
			p.sink.Cancel(p.last) // missing up for the previous stroke
			p.endStroke(p.activeStroke)
		}
		p.startStroke(s)
		p.flushPending(0)
	case protov2.PenProximityIn:
		if stale || p.inProximity {
			return
		}
		p.inProximity = true
		p.last = s
		p.sink.ProximityIn(s)
	case protov2.PenButtonChange:
		if stale {
			return
		}
		p.last = s
		p.sink.Buttons(s)
	}
}

// endEvent applies up/cancel. A stale event releases without using its
// coordinates (spec 4.5).
func (p *Processor) endEvent(event byte, s protov2.PenSample, stale bool) {
	if s.StrokeID <= p.lastEnded {
		return
	}
	if p.active && s.StrokeID == p.activeStroke {
		if !stale {
			p.last = s
		}
		if event == protov2.PenUp {
			p.sink.Up(p.last)
		} else {
			p.sink.Cancel(p.last)
		}
		p.endStroke(s.StrokeID)
		return
	}
	// The stroke never started (its samples may still be pending).
	if len(p.pending) > 0 && p.pendingStroke == s.StrokeID {
		p.pending = nil
	}
	p.lastEnded = s.StrokeID
}

func (p *Processor) startStroke(s protov2.PenSample) {
	if !p.inProximity {
		p.inProximity = true
		p.sink.ProximityIn(s)
	}
	p.active = true
	p.activeStroke = s.StrokeID
	p.last = s
	p.sink.Down(s)
}

func (p *Processor) endStroke(id uint32) {
	p.active = false
	if id > p.lastEnded {
		p.lastEnded = id
	}
}

// flushPending replays buffered contact samples of the active stroke as
// moves, skipping sampleSeq <= after (already used for an implicit down).
func (p *Processor) flushPending(after uint32) {
	if len(p.pending) == 0 {
		return
	}
	buf := p.pending
	p.pending = nil
	if p.pendingStroke != p.activeStroke {
		return
	}
	sort.Slice(buf, func(i, j int) bool { return buf[i].sample.SampleSeq < buf[j].sample.SampleSeq })
	for _, ps := range buf {
		if ps.sample.SampleSeq <= after {
			continue
		}
		p.last = ps.sample
		p.sink.Move(ps.sample)
	}
}
