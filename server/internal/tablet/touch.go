package tablet

import (
	"log"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/luke/android-mac/server/internal/protov2"
)

// Touch posts one finger gesture step as plain mouse and scroll events (protocol 4.6).
// A finger never presses while the pen does: the pen wins and the finger step is dropped.
func (k *Sink) Touch(t protov2.Touch) {
	x, y, ok := k.mapper.Map(t.X, t.Y)
	if t.Action != protov2.TouchScroll || t.Phase == protov2.ScrollBegan || t.Phase == protov2.ScrollMayBegin {
		k.stopGlide() // a touch stops momentum, as on a trackpad
	}
	switch t.Action {
	case protov2.TouchLeftDown:
		if !ok || k.down || k.finger {
			return
		}
		k.finger, k.fingerX, k.fingerY = true, x, y
		k.fingerN = k.clicks.down(k.now(), x, y)
		k.post.Mouse(MouseMove, x, y, 0)
		k.post.Mouse(MouseLeftDown, x, y, k.fingerN)
	case protov2.TouchLeftDrag:
		if !ok || !k.finger {
			return
		}
		k.fingerX, k.fingerY = x, y
		k.post.Mouse(MouseLeftDrag, x, y, k.fingerN)
	case protov2.TouchLeftUp:
		if ok && k.finger {
			k.fingerX, k.fingerY = x, y
		}
		k.releaseFinger()
	case protov2.TouchRightClick:
		if !ok || k.down || k.finger {
			return
		}
		k.post.Mouse(MouseMove, x, y, 0)
		k.post.Mouse(MouseRightDown, x, y, 1)
		k.post.Mouse(MouseRightUp, x, y, 1)
	case protov2.TouchScroll:
		k.scroll(t, x, y, ok)
	case protov2.TouchMagnify:
		k.magnify(t, x, y, ok)
	case protov2.TouchSwipe:
		k.swipe(t)
	case protov2.TouchCancel:
		k.TouchReset()
	}
}

func (k *Sink) scroll(t protov2.Touch, x, y float64, ok bool) {
	if t.Phase == protov2.ScrollMayBegin {
		return
	}
	if t.Phase == protov2.ScrollBegan {
		if !ok || k.down || k.finger {
			return
		}
		k.post.Mouse(MouseMove, x, y, 0) // scroll the view under the fingers
		k.scrolling = true
	}
	if !k.scrolling {
		return
	}
	// Normalised finger movement to points on the Mac display, one to one and in the fingers'
	// direction: the content under them follows like a touch screen. (While a mouse utility still
	// reversed these events the opposite sign did that; see MTScrollTap.)
	dx := float64(t.DX) * k.mapper.Area.Width * k.mapper.Display.Width * scrollGain
	dy := float64(t.DY) * k.mapper.Area.Height * k.mapper.Display.Height * scrollGain
	if !finite(dx) || !finite(dy) {
		dx, dy = 0, 0
	}
	k.scrollStats.step(t, k.now(), math.Hypot(dx, dy))
	if t.Phase == protov2.ScrollEnded {
		// DX/DY are the release velocity; the end itself moves nothing.
		k.finishPump()
		k.post.Scroll(0, 0, t.Phase)
		k.scrolling = false
		k.scrollStats.report(math.Hypot(dx, dy))
		dx, dy = k.chainFlick(dx*flickBoost, dy*flickBoost)
		var gx, gy float64
		for _, s := range glideSteps(dx, dy) {
			gx, gy = gx+s[0], gy+s[1]
		}
		log.Printf("scroll: glide %.0f pt/s for %.0f,%.0f pt", math.Hypot(dx, dy), gx, gy)
		k.startGlide(dx, dy)
		return
	}
	if t.Phase != protov2.ScrollEnded {
		k.scrollStats.add(dx, dy)
	}
	if t.Phase == protov2.ScrollChanged && k.pump != nil {
		k.pump.add(t.EventTimeUs, dx, dy)
		return
	}
	k.post.Scroll(dx, dy, t.Phase)
	if t.Phase == protov2.ScrollBegan && k.glideEvery > 0 { // tests post every step as it comes
		k.pump = newScrollPump(t.EventTimeUs, func() int64 { return k.now().UnixMicro() }, k.glideEvery,
			func(dx, dy float64) { k.post.Scroll(dx, dy, protov2.ScrollChanged) })
	}
}

// finishPump stops re-timing a finger scroll and posts what it still held.
func (k *Sink) finishPump() {
	if k.pump == nil {
		return
	}
	if dx, dy := k.pump.finish(); dx != 0 || dy != 0 {
		k.post.Scroll(dx, dy, protov2.ScrollChanged)
	}
	k.pump = nil
}

// scrollTiming logs, once per finger scroll, how evenly its steps came: their spacing on the
// tablet's clock (when the fingers moved) and on arrival here, and their size. A step that arrives
// late lands on the next frame of the app with another one, which shows as a jerk.
type scrollTiming struct {
	lastTab        int64
	lastMac        time.Time
	tab, mac, size []float64
	dx, dy         float64 // the fingers' whole movement, points
}

func (s *scrollTiming) step(t protov2.Touch, now time.Time, size float64) {
	if t.Phase == protov2.ScrollBegan {
		s.tab, s.mac, s.size = s.tab[:0], s.mac[:0], s.size[:0]
		s.dx, s.dy = 0, 0
	} else if t.Phase == protov2.ScrollChanged && !s.lastMac.IsZero() {
		s.tab = append(s.tab, float64(t.EventTimeUs-s.lastTab)/1000)
		s.mac = append(s.mac, float64(now.Sub(s.lastMac).Microseconds())/1000)
		s.size = append(s.size, size)
	}
	s.lastTab, s.lastMac = t.EventTimeUs, now
}

// add counts a step of the fingers in points.
func (s *scrollTiming) add(dx, dy float64) { s.dx += dx; s.dy += dy }

func (s *scrollTiming) report(releaseSpeed float64) {
	if len(s.mac) < 5 {
		return
	}
	q := func(v []float64) string {
		w := slices.Clone(v)
		slices.Sort(w)
		at := func(p float64) float64 { return w[int(p*float64(len(w)-1))] }
		return fmtQ(at(0.05), at(0.5), at(0.95), w[len(w)-1])
	}
	log.Printf("scroll: %d steps, tablet gap ms p5/p50/p95/max %s, arrival gap %s, step pt %s, dragged %.0f,%.0f pt, release %.0f pt/s",
		len(s.mac), q(s.tab), q(s.mac), q(s.size), s.dx, s.dy, releaseSpeed)
}

func fmtQ(a, b, c, d float64) string {
	return fmtF(a) + "/" + fmtF(b) + "/" + fmtF(c) + "/" + fmtF(d)
}

func fmtF(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }

// scrollGain scales two finger scrolling and its momentum: 1 keeps the content under the fingers.
const scrollGain = 1.0

// magnify posts a pinch step. Like scrolling it goes to the view under the pointer.
func (k *Sink) magnify(t protov2.Touch, x, y float64, ok bool) {
	if t.Phase == protov2.ScrollBegan {
		if !ok || k.down || k.finger {
			return
		}
		k.post.Mouse(MouseMove, x, y, 0)
		k.magnifying = true
	}
	if !k.magnifying {
		return
	}
	d := float64(t.DX)
	if !finite(d) {
		d = 0
	}
	k.post.Magnify(d, t.Phase)
	if t.Phase == protov2.ScrollEnded {
		k.magnifying = false
	}
}

// swipeGain turns finger movement (a fraction of the video area) into dock swipe progress.
// A trackpad swipe that changed spaces reached 0.36–0.42 with an exit speed of 4.5–7.3/s.
const swipeGain = 1.5

// swipe posts a dock swipe step: spaces left and right, Mission Control and App Exposé
// up and down. Progress is positive for fingers moving right or up, which the user found
// matches the Mac's trackpad on the tablet.
func (k *Sink) swipe(t protov2.Touch) {
	if t.Phase == protov2.ScrollBegan {
		if k.down || k.finger || (t.Clicks != protov2.SwipeHorizontal && t.Clicks != protov2.SwipeVertical) {
			return
		}
		k.swiping, k.swipeAxis, k.swipeProgress = true, int(t.Clicks), 0
	}
	if !k.swiping {
		return
	}
	d := float64(t.DX) * swipeGain
	if k.swipeAxis == int(protov2.SwipeVertical) {
		d = -d // DX grows downward
	}
	if !finite(d) {
		d = 0
	}
	if t.Phase == protov2.ScrollEnded {
		k.post.DockSwipe(k.swipeAxis, k.swipeProgress, 0, d, t.Phase)
		k.swiping = false
		return
	}
	k.swipeProgress += d
	k.post.DockSwipe(k.swipeAxis, k.swipeProgress, d, 0, t.Phase)
}

// Momentum after a scroll, as on an iPad: UIScrollView's normal deceleration keeps 0.998 of the
// speed per millisecond, 0.998^(1000/120) = 0.9835 per 1/120 s step, so a release at v points/s
// glides about v/2 points. (This Mac's trackpad stops sooner, 0.9711 per step: about v/3.5.)
const (
	glideStep     = time.Second / 120
	glideDecay    = 0.9835 // per glideStep
	glideMinSpeed = 150.0  // points/s at release below which nothing glides
	glideMinStep  = 0.5    // points per step that ends the glide
	glideMaxSteps = 480    // 4 s
)

// glideSteps returns the momentum steps in points after a release at (vx, vy) points/s.
func glideSteps(vx, vy float64) [][2]float64 {
	if !finite(vx) || !finite(vy) || math.Hypot(vx, vy) < glideMinSpeed {
		return nil
	}
	dx, dy := vx*glideStep.Seconds(), vy*glideStep.Seconds()
	var out [][2]float64
	for i := 0; i < glideMaxSteps && math.Hypot(dx, dy) >= glideMinStep; i++ {
		out = append(out, [2]float64{dx, dy})
		dx, dy = dx*glideDecay, dy*glideDecay
	}
	return out
}

// glide posts momentum steps until they run out or stop is closed.
type glide struct {
	stop, done chan struct{}
	last       [2]float64 // the step posted last, points
	finished   bool       // ran out rather than stopped
}

// Successive flicks speed up as on an iPad: a flick made while the content still glides the same
// way adds the glide's speed at the touch to its own. The user found every flick going the same
// distance unlike the iPad (2026-11-14).
const (
	// flickBoost scales the release speed a glide starts with. At 1 the glide began at the fingers'
	// own speed and the user wanted a little more push at the start (2026-11-14).
	flickBoost       = 1.25
	flickChainWindow = time.Second // touch of the stopped glide to the next release
	glideMaxSpeed    = 15000.0     // points/s
)

// chainFlick returns the release velocity (vx, vy) plus what a glide stopped by this scroll's
// touch still had, when that was recent and in the same direction.
func (k *Sink) chainFlick(vx, vy float64) (float64, float64) {
	c := k.carry
	k.carry = flickCarry{}
	if c.at.IsZero() || k.now().Sub(c.at) > flickChainWindow || math.Hypot(vx, vy) < glideMinSpeed ||
		vx*c.vx+vy*c.vy <= 0 {
		return vx, vy
	}
	vx, vy = vx+c.vx, vy+c.vy
	if s := math.Hypot(vx, vy); s > glideMaxSpeed {
		vx, vy = vx*glideMaxSpeed/s, vy*glideMaxSpeed/s
	}
	return vx, vy
}

// flickCarry is the speed of a glide when a touch stopped it.
type flickCarry struct {
	vx, vy float64 // points/s
	at     time.Time
}

func (k *Sink) startGlide(vx, vy float64) {
	k.stopGlide()
	steps := glideSteps(vx, vy)
	if len(steps) == 0 {
		return
	}
	g := &glide{stop: make(chan struct{}), done: make(chan struct{})}
	k.glide = g
	run := func() {
		defer close(g.done)
		var tick *time.Ticker
		if k.glideEvery > 0 {
			tick = time.NewTicker(k.glideEvery)
			defer tick.Stop()
		}
		for i, s := range steps {
			if i > 0 && tick != nil {
				select {
				case <-tick.C:
				case <-g.stop:
					k.post.ScrollMomentum(0, 0, 3)
					return
				}
			}
			phase := 2
			if i == 0 {
				phase = 1
			}
			k.post.ScrollMomentum(s[0], s[1], phase)
			g.last = s
		}
		g.finished = true
		k.post.ScrollMomentum(0, 0, 3)
	}
	if k.glideEvery > 0 {
		go run()
	} else {
		run() // tests
	}
}

func (k *Sink) stopGlide() {
	if g := k.glide; g != nil {
		select {
		case <-g.stop:
		default:
			close(g.stop)
		}
		<-g.done
		k.glide = nil
		if !g.finished { // the glide's goroutine has ended: its fields are settled
			step := glideStep.Seconds()
			k.carry = flickCarry{vx: g.last[0] / step, vy: g.last[1] / step, at: k.now()}
		}
	}
}

func (k *Sink) releaseFinger() {
	if !k.finger {
		return
	}
	k.post.Mouse(MouseLeftUp, k.fingerX, k.fingerY, k.fingerN)
	k.finger = false
}

// TouchReset releases a finger press and ends a scroll, pinch or swipe and any momentum
// (InputReset, session end).
func (k *Sink) TouchReset() {
	k.stopGlide()
	k.releaseFinger()
	if k.scrolling {
		k.finishPump()
		k.post.Scroll(0, 0, protov2.ScrollEnded)
		k.scrolling = false
	}
	if k.magnifying {
		k.post.Magnify(0, protov2.ScrollEnded)
		k.magnifying = false
	}
	if k.swiping {
		k.post.DockSwipe(k.swipeAxis, k.swipeProgress, 0, 0, protov2.ScrollEnded)
		k.swiping = false
	}
}
