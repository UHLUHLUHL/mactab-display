package session

import (
	"testing"
	"time"

	"github.com/luke/android-mac/server/internal/protov2"
)

func TestUplinkWatch(t *testing.T) {
	var w uplinkWatch
	t0 := time.Unix(100, 0)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	// Normal 1 s cadence on both paths: no line.
	for i := 0; i <= 3000; i += 1000 {
		if l := w.note(pathTCP, 7, at(i)); l != "" {
			t.Fatalf("tcp at %d: %q", i, l)
		}
		if l := w.note(pathUDP, 7, at(i+10)); l != "" {
			t.Fatalf("udp at %d: %q", i, l)
		}
	}
	// TCP silent 3000→6200 while pings keep coming: only TCP stalled.
	for i := 4010; i <= 6010; i += 1000 {
		w.note(pathUDP, 7, at(i))
	}
	if l, want := w.note(pathTCP, 7, at(6200)), "uplink tcp resumed: tcp gap=3200ms udp gap=1000ms"; l != want {
		t.Fatalf("got %q want %q", l, want)
	}
	// Both silent (radio): UDP resumes first, then TCP.
	if l, want := w.note(pathUDP, 7, at(9010)), "uplink udp resumed: tcp gap=2810ms udp gap=3000ms"; l != want {
		t.Fatalf("got %q want %q", l, want)
	}
	if l, want := w.note(pathTCP, 7, at(9100)), "uplink tcp resumed: tcp gap=2900ms udp gap=2810ms"; l != want {
		t.Fatalf("got %q want %q", l, want)
	}
	// A new session starts over: its first arrivals are no gap.
	if l := w.note(pathTCP, 8, at(20000)); l != "" {
		t.Fatalf("new session: %q", l)
	}
	if l, want := w.note(pathTCP, 8, at(22000)), "uplink tcp resumed: tcp gap=2000ms udp gap=none yet"; l != want {
		t.Fatalf("got %q want %q", l, want)
	}
}

func TestInputLatencySign(t *testing.T) {
	e := NewEngine(nil, nil)
	e.sid.Store(5)
	// Tablet clock 1_000_000 µs behind the Mac: Mac = tablet + offset.
	e.SetClockOffset(5, 1_000_000)
	m := protov2.Message{Header: protov2.InputHeader{MsgType: protov2.MsgPenSamples, SessionID: 5},
		Samples: []protov2.PenSample{{EventTimeUs: 100}, {EventTimeUs: 2_000}}, RecvUs: 1_006_000}
	e.measure(&m, 1_007_500)
	if e.lat.n != 1 || e.lat.recv[0] != 4_000 || e.lat.post[0] != 5_500 {
		t.Fatalf("n %d recv %d post %d", e.lat.n, e.lat.recv[0], e.lat.post[0])
	}
	// Another session's offset is not used.
	e.SetClockOffset(6, 0)
	e.measure(&m, 1_007_500)
	if e.lat.n != 1 {
		t.Fatal("measured with another session's offset")
	}
	if got := pct([]int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, 95); got != 10 {
		t.Fatalf("p95 %d", got)
	}
	if got := pct([]int64{1, 2, 3, 4}, 50); got != 2 {
		t.Fatalf("p50 %d", got)
	}
}
