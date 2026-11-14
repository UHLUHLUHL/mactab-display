package tablet

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luke/android-mac/server/internal/protov2"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestMapperArea(t *testing.T) {
	m := Mapper{Display: Rect{X: -1512, Y: 0, Width: 1512, Height: 982}, Area: Area{X: 0.5, Y: 0.25, Width: 0.5, Height: 0.5}}
	x, y, ok := m.Map(0, 0)
	if !ok || !near(x, -756) || !near(y, 245.5) {
		t.Fatalf("top-left: %v %v %v", x, y, ok)
	}
	x, y, _ = m.Map(0.5, 0.5)
	if !near(x, -378) || !near(y, 491) {
		t.Fatalf("centre: %v %v", x, y)
	}
	// Bottom-right edge stays on this display.
	x, y, _ = Mapper{Display: Rect{Width: 100, Height: 50}, Area: FullArea}.Map(1, 1)
	if x >= 100 || y >= 50 || x < 99.9 || y < 49.9 {
		t.Fatalf("edge: %v %v", x, y)
	}
	// Out-of-range input is clamped, NaN is rejected.
	x, _, _ = Mapper{Display: Rect{Width: 100, Height: 50}, Area: FullArea}.Map(-0.5, 0)
	if x != 0 {
		t.Fatalf("clamp: %v", x)
	}
	if _, _, ok := m.Map(float32(math.NaN()), 0); ok {
		t.Fatal("NaN accepted")
	}
}

func TestAreaValid(t *testing.T) {
	for _, c := range []struct {
		a  Area
		ok bool
	}{
		{FullArea, true},
		{Area{0.5, 0.5, 0.5, 0.5}, true},
		{Area{0.6, 0, 0.5, 1}, false},
		{Area{0, 0, 0, 1}, false},
		{Area{-0.1, 0, 0.5, 1}, false},
	} {
		if c.a.Valid() != c.ok {
			t.Errorf("%+v valid=%v", c.a, !c.ok)
		}
	}
}

func TestPressureCurve(t *testing.T) {
	if v := LinearPressure.Apply(0.25, true); !near(v, 0.25) {
		t.Fatalf("linear %v", v)
	}
	if v := (PressureCurve{Gamma: 0.5}).Apply(0.25, true); !near(v, 0.5) {
		t.Fatalf("gamma %v", v)
	}
	if v := LinearPressure.Apply(1.7, true); v != 1 {
		t.Fatalf("clamp %v", v)
	}
	if v := LinearPressure.Apply(0.8, false); v != 0 {
		t.Fatalf("hover %v", v)
	}
	if v := LinearPressure.Apply(float32(math.NaN()), true); v != 1 {
		t.Fatalf("unreported %v", v)
	}
}

func TestTilt(t *testing.T) {
	tx, ty := Tilt(0, 1)
	if !near(tx, 0) || !near(ty, 0) {
		t.Fatalf("upright %v %v", tx, ty)
	}
	tx, ty = Tilt(math.Pi/2, math.Pi/2) // fully toward the right
	if !near(tx, 1) || !near(ty, 0) {
		t.Fatalf("right %v %v", tx, ty)
	}
	tx, ty = Tilt(math.Pi/6, 0) // 30° toward the top
	if !near(tx, 0) || !near(ty, -0.5) {
		t.Fatalf("top %v %v", tx, ty)
	}
	tx, ty = Tilt(float32(math.NaN()), 0)
	if tx != 0 || ty != 0 {
		t.Fatalf("missing %v %v", tx, ty)
	}
}

type postRec struct {
	mu     sync.Mutex // momentum posts from its own goroutine
	got    []string
	clicks []int
}

func (r *postRec) add(e string) { r.mu.Lock(); r.got = append(r.got, e); r.mu.Unlock() }

func (r *postRec) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...)
}

func (r *postRec) Proximity(enter bool, tool byte) {
	r.add(fmt.Sprintf("prox:%v:%d", enter, tool))
}

func (r *postRec) Point(p Point) {
	kind := [...]string{"hover", "down", "drag", "up"}[p.Kind]
	r.add(fmt.Sprintf("%s:%.0f,%.0f:p%.2f:b%d:t%d", kind, p.X, p.Y, p.Pressure, p.Buttons, p.Tool))
	r.clicks = append(r.clicks, p.Clicks)
}

func (r *postRec) Mouse(kind MouseKind, x, y float64, clicks int) {
	name := [...]string{"move", "ldown", "ldrag", "lup", "rdown", "rup"}[kind]
	r.add(fmt.Sprintf("%s:%.0f,%.0f:c%d", name, x, y, clicks))
}

func (r *postRec) Scroll(dx, dy float64, phase byte) {
	r.add(fmt.Sprintf("scroll:%.0f,%.0f:ph%d", dx, dy, phase))
}

func (r *postRec) ScrollMomentum(dx, dy float64, mphase int) {
	r.add(fmt.Sprintf("momentum:%.1f,%.1f:m%d", dx, dy, mphase))
}

func (r *postRec) Magnify(delta float64, phase byte) {
	r.add(fmt.Sprintf("magnify:%.2f:ph%d", delta, phase))
}

func (r *postRec) DockSwipe(axis int, progress, step, velocity float64, phase byte) {
	r.add(fmt.Sprintf("swipe:a%d:p%.2f:s%.2f:v%.1f:ph%d", axis, progress, step, velocity, phase))
}

func ps(x, y, pressure float32, contact bool, tool, buttons byte) protov2.PenSample {
	s := protov2.PenSample{X: x, Y: y, Pressure: pressure, ToolType: tool, Buttons: buttons,
		Tilt: float32(math.NaN()), Orientation: float32(math.NaN())}
	if contact {
		s.Flags = protov2.SampleContact
	}
	return s
}

func TestSinkStroke(t *testing.T) {
	r := &postRec{}
	k := NewSink(r, Mapper{Display: Rect{Width: 1000, Height: 500}, Area: FullArea}, LinearPressure)
	pen := protov2.ToolPen
	k.ProximityIn(ps(0.1, 0.1, 0, false, pen, 0))
	k.Move(ps(0.2, 0.2, 0, false, pen, 0))
	k.Down(ps(0.2, 0.2, 0.5, true, pen, 0))
	k.Move(ps(0.3, 0.2, 0.75, true, pen, 0))
	k.Up(ps(0.3, 0.2, 0, false, pen, 0))
	k.Up(ps(0.3, 0.2, 0, false, pen, 0)) // second up is a no-op
	k.ProximityOut(ps(0.3, 0.2, 0, false, pen, 0))
	want := []string{
		"prox:true:1",
		"hover:100,50:p0.00:b0:t1",
		"hover:200,100:p0.00:b0:t1",
		"down:200,100:p0.50:b1:t1",
		"drag:300,100:p0.75:b1:t1",
		"up:300,100:p0.00:b0:t1",
		"prox:false:1",
	}
	if !reflect.DeepEqual(r.got, want) {
		t.Fatalf("got  %v\nwant %v", r.got, want)
	}
}

func TestSinkEraserAndButtons(t *testing.T) {
	r := &postRec{}
	k := NewSink(r, Mapper{Display: Rect{Width: 100, Height: 100}, Area: FullArea}, LinearPressure)
	k.ProximityIn(ps(0.5, 0.5, 0, false, protov2.ToolPen, 0))
	k.Buttons(ps(0.5, 0.5, 0, false, protov2.ToolPen, 1))               // side button pressed
	k.Down(ps(0.5, 0.5, 1, true, protov2.ToolEraser, 0))                // flipped to the eraser
	k.Cancel(ps(0.5, 0.5, 1, true, protov2.ToolEraser, 0))              // cancel lifts like up
	k.Move(ps(float32(math.NaN()), 0, 0, false, protov2.ToolEraser, 0)) // NaN keeps last position
	want := []string{
		"prox:true:1",
		"hover:50,50:p0.00:b0:t1",
		"hover:50,50:p0.00:b2:t1",
		"prox:false:1",
		"prox:true:2",
		"down:50,50:p1.00:b1:t2",
		"up:50,50:p0.00:b0:t2",
		"hover:50,50:p0.00:b0:t2",
	}
	if !reflect.DeepEqual(r.got, want) {
		t.Fatalf("got  %v\nwant %v", r.got, want)
	}
}

func touchSink() (*Sink, *postRec, *time.Time) {
	rec := &postRec{}
	k := NewSink(rec, Mapper{Display: Rect{X: 100, Y: 0, Width: 1000, Height: 500}, Area: FullArea}, PressureCurve{Gamma: 1})
	now := time.Unix(100, 0)
	k.now = func() time.Time { return now }
	k.glideEvery = 0 // momentum posts all its steps at once
	return k, rec, &now
}

func TestFingerTapsCountClicks(t *testing.T) {
	k, rec, now := touchSink()
	tap := func(x float32) {
		k.Touch(protov2.Touch{Action: protov2.TouchLeftDown, X: x, Y: 0.5})
		k.Touch(protov2.Touch{Action: protov2.TouchLeftUp, X: x, Y: 0.5})
	}
	tap(0.5)
	*now = now.Add(200 * time.Millisecond)
	tap(0.502) // 2 pt away: same place
	*now = now.Add(2 * time.Second)
	tap(0.5)
	want := []string{"move:600,250:c0", "ldown:600,250:c1", "lup:600,250:c1",
		"move:602,250:c0", "ldown:602,250:c2", "lup:602,250:c2",
		"move:600,250:c0", "ldown:600,250:c1", "lup:600,250:c1"}
	if !reflect.DeepEqual(rec.got, want) {
		t.Errorf("got %v\nwant %v", rec.got, want)
	}
}

func TestFingerDragScrollAndReset(t *testing.T) {
	k, rec, _ := touchSink()
	k.Touch(protov2.Touch{Action: protov2.TouchLeftDown, X: 0.1, Y: 0.1, Clicks: 1})
	k.Touch(protov2.Touch{Action: protov2.TouchLeftDrag, X: 0.2, Y: 0.1})
	k.TouchReset() // connection lost mid-drag: the button must not stay down
	k.Touch(protov2.Touch{Action: protov2.TouchScroll, Phase: protov2.ScrollBegan, X: 0.5, Y: 0.5, DX: 0, DY: 0.02})
	k.Touch(protov2.Touch{Action: protov2.TouchScroll, Phase: protov2.ScrollChanged, X: 0.5, Y: 0.5, DX: 0.01, DY: 0})
	k.Touch(protov2.Touch{Action: protov2.TouchScroll, Phase: protov2.ScrollEnded, X: 0.5, Y: 0.5})
	k.Touch(protov2.Touch{Action: protov2.TouchRightClick, X: 0.5, Y: 0.5})
	want := []string{"move:200,50:c0", "ldown:200,50:c1", "ldrag:300,50:c1", "lup:300,50:c1",
		"move:600,250:c0", "scroll:0,10:ph1", "scroll:10,0:ph2", "scroll:0,0:ph3",
		"move:600,250:c0", "rdown:600,250:c1", "rup:600,250:c1"}
	if !reflect.DeepEqual(rec.got, want) {
		t.Errorf("got %v\nwant %v", rec.got, want)
	}
}

func TestPenDoubleTapCountsClicks(t *testing.T) {
	k, rec, now := touchSink()
	s := protov2.PenSample{X: 0.5, Y: 0.5, Pressure: 0.5, ToolType: protov2.ToolPen, Flags: protov2.SampleContact}
	k.Down(s)
	k.Up(s)
	*now = now.Add(300 * time.Millisecond)
	k.Down(s)
	k.Up(s)
	// prox, down, up, down, up: the second down and up carry click count 2.
	if got := rec.clicks; !reflect.DeepEqual(got, []int{1, 1, 2, 2}) {
		t.Errorf("clicks %v", got)
	}
}

func TestFingerYieldsToPen(t *testing.T) {
	k, rec, _ := touchSink()
	k.Down(protov2.PenSample{X: 0.5, Y: 0.5, ToolType: protov2.ToolPen, Flags: protov2.SampleContact})
	n := len(rec.got)
	k.Touch(protov2.Touch{Action: protov2.TouchLeftDown, X: 0.1, Y: 0.1})
	k.Touch(protov2.Touch{Action: protov2.TouchScroll, Phase: protov2.ScrollBegan, X: 0.1, Y: 0.1, DY: 0.1})
	if len(rec.got) != n {
		t.Errorf("finger posted while pen down: %v", rec.got[n:])
	}
}

func TestFingerScrollGlidesAndTouchStopsIt(t *testing.T) {
	k, rec, _ := touchSink()
	k.Touch(protov2.Touch{Action: protov2.TouchScroll, Phase: protov2.ScrollBegan, X: 0.5, Y: 0.5, DY: 0.02})
	// Release at 2 heights of the area per second: 1000 points/s on this 500-point display.
	k.Touch(protov2.Touch{Action: protov2.TouchScroll, Phase: protov2.ScrollEnded, X: 0.5, Y: 0.5, DY: 2})
	got := rec.got
	if len(got) < 10 || got[2] != "scroll:0,0:ph3" || got[3] != "momentum:0.0,10.4:m1" ||
		got[len(got)-1] != "momentum:0.0,0.0:m3" {
		t.Fatalf("glide %v", got)
	}
	// Steps shrink and end below half a point.
	steps := glideSteps(0, 1000)
	if last := steps[len(steps)-1][1]; last < glideMinStep || last*glideDecay >= glideMinStep {
		t.Errorf("last step %v", last)
	}
	if glideSteps(0, 100) != nil {
		t.Errorf("a slow release glides")
	}

	// With a running glide, a new touch ends it before anything else.
	k.glideEvery = time.Hour
	k.Touch(protov2.Touch{Action: protov2.TouchScroll, Phase: protov2.ScrollBegan, X: 0.5, Y: 0.5})
	k.Touch(protov2.Touch{Action: protov2.TouchScroll, Phase: protov2.ScrollEnded, X: 0.5, Y: 0.5, DY: 2})
	n := len(rec.snapshot())
	k.Touch(protov2.Touch{Action: protov2.TouchScroll, Phase: protov2.ScrollMayBegin, X: 0.5, Y: 0.5})
	// The first step may or may not have gone out; the glide has ended and posts nothing more.
	all := rec.snapshot()
	got = all[n:]
	if len(got) == 2 && got[0] == "momentum:0.0,10.4:m1" {
		got = got[1:]
	}
	if !reflect.DeepEqual(got, []string{"momentum:0.0,0.0:m3"}) {
		t.Errorf("after touch %v", got)
	}
}

func TestFingerPinchAndSwipe(t *testing.T) {
	k, rec, _ := touchSink()
	k.Touch(protov2.Touch{Action: protov2.TouchMagnify, Phase: protov2.ScrollBegan, X: 0.5, Y: 0.5, DX: 0.1})
	k.Touch(protov2.Touch{Action: protov2.TouchMagnify, Phase: protov2.ScrollChanged, X: 0.5, Y: 0.5, DX: -0.05})
	k.Touch(protov2.Touch{Action: protov2.TouchMagnify, Phase: protov2.ScrollEnded, X: 0.5, Y: 0.5})
	k.Touch(protov2.Touch{Action: protov2.TouchSwipe, Clicks: protov2.SwipeHorizontal, Phase: protov2.ScrollBegan, DX: -0.1})
	k.Touch(protov2.Touch{Action: protov2.TouchSwipe, Clicks: protov2.SwipeHorizontal, Phase: protov2.ScrollChanged, DX: -0.1})
	k.Touch(protov2.Touch{Action: protov2.TouchSwipe, Clicks: protov2.SwipeHorizontal, Phase: protov2.ScrollEnded, DX: -3})
	k.Touch(protov2.Touch{Action: protov2.TouchSwipe, Clicks: protov2.SwipeVertical, Phase: protov2.ScrollBegan, DX: -0.2})
	k.TouchReset() // connection lost mid-swipe: the swipe ends where it is
	want := []string{"move:600,250:c0", "magnify:0.10:ph1", "magnify:-0.05:ph2", "magnify:0.00:ph3",
		"swipe:a1:p-0.15:s-0.15:v0.0:ph1", "swipe:a1:p-0.30:s-0.15:v0.0:ph2", "swipe:a1:p-0.30:s0.00:v-4.5:ph3",
		"swipe:a2:p0.30:s0.30:v0.0:ph1", "swipe:a2:p0.30:s0.00:v0.0:ph3"}
	if !reflect.DeepEqual(rec.got, want) {
		t.Errorf("got %v\nwant %v", rec.got, want)
	}
}

func TestFlickDuringGlideAddsItsSpeed(t *testing.T) {
	k, rec, _ := touchSink()
	k.glideEvery = time.Hour // the first step goes out at once, the rest wait
	flick := func() {
		k.Touch(protov2.Touch{Action: protov2.TouchScroll, Phase: protov2.ScrollMayBegin, X: 0.5, Y: 0.5})
		k.Touch(protov2.Touch{Action: protov2.TouchScroll, Phase: protov2.ScrollBegan, X: 0.5, Y: 0.5})
		k.Touch(protov2.Touch{Action: protov2.TouchScroll, Phase: protov2.ScrollEnded, X: 0.5, Y: 0.5, DY: 2})
	}
	seen := 0
	firstStep := func() string { // the glide posts its first step on its own goroutine
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			got := rec.snapshot()
			for i := len(got) - 1; i >= seen; i-- {
				if strings.HasSuffix(got[i], ":m1") {
					seen = i + 1
					return got[i]
				}
			}
		}
		return ""
	}
	flick()
	if s := firstStep(); s != "momentum:0.0,10.4:m1" {
		t.Fatalf("first flick %q", s)
	}
	flick() // 1250 points/s of its own (boosted) plus the glide's 1250
	if s := firstStep(); s != "momentum:0.0,20.8:m1" {
		t.Fatalf("second flick %q", s)
	}
	k.TouchReset()
}
