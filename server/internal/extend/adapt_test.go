package extend

import (
	"testing"

	"github.com/luke/android-mac/server/internal/video"
)

func testLadder(t *testing.T) []video.Choice {
	l, err := video.Ladder(2960, 1848, []float64{60, 120}, []video.Decoder{{Codec: "hevc", MaxLevel: "6.2"}},
		1<<16, 1<<16, 120, video.CodecAuto, video.PriorityMotion)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

var (
	good = sample{sentFps: 120, sentBps: 50e6, recvFps: 120, arrivalP95Us: 8000}
	bad  = sample{sentFps: 120, sentBps: 50e6, recvFps: 110, deadline: 2, arrivalP95Us: 8000}
)

func TestControllerBacksOffBitrateThenRung(t *testing.T) {
	c := newController(testLadder(t), 0, 1, 0, 0)
	c.bitrate = c.nominal(0)
	for i := 0; i < holdAfterRung; i++ { // the start is not judged
		c.tick(bad)
	}
	nom := c.nominal(0)
	if r, b, _ := c.tick(bad); r != 0 || b != int(float64(nom)*bitrateDown) {
		t.Fatalf("first bad second: rung %d bitrate %d, want rung 0 bitrate %d", r, b, int(float64(nom)*bitrateDown))
	}
	// An isolated bad second followed by clean ones only costs bitrate.
	for i := 0; i < 5; i++ {
		if r, _, _ := c.tick(good); r != 0 {
			t.Fatal("clean seconds changed rung")
		}
	}
	// Sustained congestion steps down within badRungSecs.
	var r int
	for i := 0; i < badRungSecs; i++ {
		r, _, _ = c.tick(bad)
	}
	if r != 1 {
		t.Fatalf("after %d bad seconds rung %d, want 1", badRungSecs, r)
	}
	if c.bitrate != int(float64(c.nominal(1))*rungStartShare) {
		t.Errorf("new rung bitrate %d", c.bitrate)
	}
}

func TestControllerRecoversAndBacksOffFailedRung(t *testing.T) {
	c := newController(testLadder(t), 0, 1, 2, 0)
	clean := func(n int) (r int) {
		for i := 0; i < n; i++ {
			r, _, _ = c.tick(good)
		}
		return r
	}
	// Grace, then bitrate climbs to nominal, then firstUpWaitSecs at nominal moves up.
	secs := 0
	for c.rung == 2 && secs < 200 {
		clean(1)
		secs++
	}
	if c.rung != 1 {
		t.Fatalf("no step up after %d clean seconds", secs)
	}
	if secs > 60 {
		t.Errorf("step up took %d s", secs)
	}
	// Failing right after the step up doubles the wait for that rung.
	clean(holdAfterRung)
	for i := 0; i < badRungSecs; i++ {
		c.tick(bad)
	}
	if c.rung != 2 {
		t.Fatalf("rung %d after failing, want 2", c.rung)
	}
	if c.upWait[1] != 2*firstUpWaitSecs {
		t.Errorf("upWait %d, want %d", c.upWait[1], 2*firstUpWaitSecs)
	}
}

func TestControllerSignals(t *testing.T) {
	c := newController(testLadder(t), 0, 1, 0, 0)
	c.bestArrival = 8000
	cases := []struct {
		s    sample
		want bool
	}{
		{good, false},
		{sample{sentFps: 3, recvFps: 1}, false}, // static screen: counts say nothing
		{sample{sentFps: 120, recvFps: 80}, true},
		{sample{sentFps: 120, recvFps: 120, deferrals: 20}, true},
		{sample{sentFps: 120, recvFps: 120, arrivalP95Us: 60000}, true},
		{sample{sentFps: 120, recvFps: 120, arrivalP95Us: 30000}, false},
	}
	for _, tc := range cases {
		if got := c.congested(tc.s) != ""; got != tc.want {
			t.Errorf("%+v: congested %v, want %v", tc.s, got, tc.want)
		}
	}
}

func TestControllerUserCap(t *testing.T) {
	c := newController(testLadder(t), 12_000_000, 1, 0, 50_000_000)
	if c.bitrate != 12_000_000 || c.nominal(0) != 12_000_000 {
		t.Errorf("cap ignored: bitrate %d nominal %d", c.bitrate, c.nominal(0))
	}
}

func TestNetworkKey(t *testing.T) {
	if k := networkKey([]byte{192, 168, 160, 164}); k != "192.168.160.0/24" {
		t.Errorf("key %s", k)
	}
}

func TestControllerIgnoresStallsItDidNotCause(t *testing.T) {
	c := newController(testLadder(t), 0, 1, 0, 0)
	c.grace = 0
	quiet := bad
	quiet.sentBps = 2e6 // a mostly static screen
	for i := 0; i < 10; i++ {
		if r, b, _ := c.tick(quiet); r != 0 || b != c.nominal(0)*8/10 {
			t.Fatalf("second %d: rung %d bitrate %d", i, r, b)
		}
	}
}
