package pen

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/luke/android-mac/server/internal/protov2"
)

const sess = 17

type recorder struct{ got []string }

func (r *recorder) add(kind string, s protov2.PenSample) {
	r.got = append(r.got, fmt.Sprintf("%s:%d/%d", kind, s.StrokeID, s.SampleSeq))
}
func (r *recorder) ProximityIn(s protov2.PenSample)  { r.add("in", s) }
func (r *recorder) ProximityOut(s protov2.PenSample) { r.add("out", s) }
func (r *recorder) Down(s protov2.PenSample)         { r.add("down", s) }
func (r *recorder) Move(s protov2.PenSample) {
	if s.Contact() {
		r.add("move", s)
	} else {
		r.add("hover", s)
	}
}
func (r *recorder) Up(s protov2.PenSample)      { r.add("up", s) }
func (r *recorder) Cancel(s protov2.PenSample)  { r.add("cancel", s) }
func (r *recorder) Buttons(s protov2.PenSample) { r.add("buttons", s) }

func sample(stroke, seq uint32, contact bool) protov2.PenSample {
	s := protov2.PenSample{StrokeID: stroke, SampleSeq: seq, ToolType: protov2.ToolPen, X: 0.5, Y: 0.5}
	if contact {
		s.Flags = protov2.SampleContact
	}
	return s
}

func state(cfg uint16, event byte, stateSeq uint32, s protov2.PenSample) protov2.Message {
	return protov2.Message{
		Header:   protov2.InputHeader{MsgType: protov2.MsgPenState, SessionID: sess, ConfigID: cfg},
		Event:    event,
		StateSeq: stateSeq,
		Sample:   s,
	}
}

func samples(cfg uint16, ss ...protov2.PenSample) protov2.Message {
	return protov2.Message{
		Header:  protov2.InputHeader{MsgType: protov2.MsgPenSamples, SessionID: sess, ConfigID: cfg},
		Samples: ss,
	}
}

var t0 = time.Unix(1000, 0)

func at(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

func check(t *testing.T, r *recorder, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	got := r.got
	if got == nil {
		got = []string{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("actions:\n got %v\nwant %v", got, want)
	}
}

func TestNormalStroke(t *testing.T) {
	r := &recorder{}
	p := New(r, sess, 1)
	p.Handle(state(1, protov2.PenProximityIn, 1, sample(0, 1, false)), at(0))
	p.Handle(samples(1, sample(0, 2, false)), at(1))
	p.Handle(state(1, protov2.PenDown, 2, sample(1, 3, true)), at(2))
	p.Handle(samples(1, sample(1, 4, true), sample(1, 5, true)), at(3))
	p.Handle(state(1, protov2.PenUp, 3, sample(1, 6, false)), at(4))
	p.Handle(state(1, protov2.PenProximityOut, 4, sample(1, 7, false)), at(5))
	check(t, r, "in:0/1", "hover:0/2", "down:1/3", "move:1/4", "move:1/5", "up:1/6", "out:1/7")
	if p.StrokeActive() || p.LastStateSeq() != 4 {
		t.Fatalf("active=%v lastStateSeq=%d", p.StrokeActive(), p.LastStateSeq())
	}
}

// Codex review: a UDP hover sample (sampleSeq 102) arriving before the TCP
// up (sample 101) must not make the up get dropped.
func TestUpNotDroppedBySampleSeq(t *testing.T) {
	r := &recorder{}
	p := New(r, sess, 1)
	p.Handle(state(1, protov2.PenProximityIn, 1, sample(0, 90, false)), at(0))
	p.Handle(state(1, protov2.PenDown, 2, sample(1, 99, true)), at(1))
	p.Handle(samples(1, sample(1, 100, true)), at(2))
	p.Handle(samples(1, sample(1, 102, false)), at(3)) // hover raced ahead of the up
	p.Handle(state(1, protov2.PenUp, 3, sample(1, 101, false)), at(4))
	check(t, r, "in:0/90", "down:1/99", "move:1/100", "up:1/101")
	if p.StrokeActive() {
		t.Fatal("pen left pressed")
	}
}

func TestLateMoveAfterUpIgnored(t *testing.T) {
	r := &recorder{}
	p := New(r, sess, 1)
	p.Handle(state(1, protov2.PenDown, 1, sample(1, 10, true)), at(0))
	p.Handle(state(1, protov2.PenUp, 2, sample(1, 11, false)), at(1))
	p.Handle(samples(1, sample(1, 12, true)), at(2))
	p.Tick(at(20))
	check(t, r, "in:1/10", "down:1/10", "up:1/11")
}

func TestContactBeforeDownWaitsForDown(t *testing.T) {
	r := &recorder{}
	p := New(r, sess, 1)
	p.Handle(state(1, protov2.PenProximityIn, 1, sample(0, 1, false)), at(0))
	p.Handle(samples(1, sample(1, 3, true), sample(1, 4, true)), at(1))
	p.Tick(at(5))
	check(t, r, "in:0/1")
	p.Handle(state(1, protov2.PenDown, 2, sample(1, 2, true)), at(6))
	check(t, r, "in:0/1", "down:1/2", "move:1/3", "move:1/4")
}

func TestImplicitDownAfterWait(t *testing.T) {
	r := &recorder{}
	p := New(r, sess, 1)
	p.Handle(samples(1, sample(1, 3, true), sample(1, 4, true)), at(0))
	p.Tick(at(7))
	check(t, r)
	p.Tick(at(8))
	check(t, r, "in:1/3", "down:1/3", "move:1/4")
	p.Handle(state(1, protov2.PenDown, 1, sample(1, 2, true)), at(9)) // late duplicate
	p.Handle(samples(1, sample(1, 5, true)), at(10))
	check(t, r, "in:1/3", "down:1/3", "move:1/4", "move:1/5")
}

func TestImplicitDownClosesPreviousStroke(t *testing.T) {
	r := &recorder{}
	p := New(r, sess, 1)
	p.Handle(state(1, protov2.PenDown, 1, sample(1, 1, true)), at(0))
	p.Handle(samples(1, sample(2, 5, true)), at(1)) // stroke 2 before stroke 1's up
	p.Tick(at(9))
	check(t, r, "in:1/1", "down:1/1", "cancel:1/1", "down:2/5")
	p.Handle(state(1, protov2.PenUp, 2, sample(1, 2, false)), at(10)) // late up for stroke 1
	check(t, r, "in:1/1", "down:1/1", "cancel:1/1", "down:2/5")
	if !p.StrokeActive() {
		t.Fatal("stroke 2 should still be down")
	}
}

func TestStaleConfigReleaseStillApplied(t *testing.T) {
	r := &recorder{}
	p := New(r, sess, 1)
	p.Handle(state(1, protov2.PenDown, 1, sample(1, 1, true)), at(0))
	p.SetConfig(2)
	up := sample(1, 2, false)
	up.X = 0.9
	p.Handle(state(1, protov2.PenUp, 2, up), at(1))
	// Released with the last known position (sample 1), not the stale one.
	check(t, r, "in:1/1", "down:1/1", "up:1/1")
	if p.StrokeActive() {
		t.Fatal("pen left pressed")
	}
}

func TestStaleConfigDownAndSamplesDropped(t *testing.T) {
	r := &recorder{}
	p := New(r, sess, 2)
	p.Handle(state(1, protov2.PenDown, 1, sample(1, 1, true)), at(0))
	p.Handle(samples(1, sample(1, 2, true)), at(1))
	p.Tick(at(20))
	check(t, r)
}

func TestDuplicateStateSeqDropped(t *testing.T) {
	r := &recorder{}
	p := New(r, sess, 1)
	p.Handle(state(1, protov2.PenDown, 5, sample(1, 1, true)), at(0))
	p.Handle(state(1, protov2.PenUp, 5, sample(1, 2, false)), at(1))
	check(t, r, "in:1/1", "down:1/1")
}

func TestOtherSessionIgnored(t *testing.T) {
	r := &recorder{}
	p := New(r, sess+1, 1)
	p.Handle(state(1, protov2.PenDown, 1, sample(1, 1, true)), at(0))
	check(t, r)
}

func TestInputResetReleasesEverything(t *testing.T) {
	r := &recorder{}
	p := New(r, sess, 1)
	p.Handle(state(1, protov2.PenDown, 1, sample(1, 1, true)), at(0))
	p.Handle(protov2.Message{Header: protov2.InputHeader{MsgType: protov2.MsgInputReset, SessionID: sess, ConfigID: 1}}, at(1))
	check(t, r, "in:1/1", "down:1/1", "cancel:1/1", "out:1/1")
	if p.StrokeActive() {
		t.Fatal("pen left pressed")
	}
}

func TestUpForUnstartedStrokeDiscardsPending(t *testing.T) {
	r := &recorder{}
	p := New(r, sess, 1)
	p.Handle(samples(1, sample(1, 2, true)), at(0))
	p.Handle(state(1, protov2.PenUp, 1, sample(1, 3, false)), at(1))
	p.Tick(at(20))
	check(t, r)
}
