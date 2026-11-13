package tablet

import (
	"math"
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
	// Normalised finger movement to points on the Mac display, a little faster than the fingers.
	// Opposite to the fingers, like a mouse wheel: the user found content following the fingers
	// confusing. Subtracting from zero keeps a still axis at +0.
	dx := 0 - float64(t.DX)*k.mapper.Area.Width*k.mapper.Display.Width*scrollGain
	dy := 0 - float64(t.DY)*k.mapper.Area.Height*k.mapper.Display.Height*scrollGain
	if !finite(dx) || !finite(dy) {
		dx, dy = 0, 0
	}
	if t.Phase == protov2.ScrollEnded {
		// DX/DY are the release velocity; the end itself moves nothing.
		k.post.Scroll(0, 0, t.Phase)
		k.scrolling = false
		k.startGlide(dx, dy)
		return
	}
	k.post.Scroll(dx, dy, t.Phase)
}

// scrollGain scales two finger scrolling and its momentum. The user found 1:1 a little slow.
const scrollGain = 1.25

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

// Momentum after a scroll, measured on this Mac's trackpad: steps of 1/60 s shrank by
// about 5.7% each; here the same decay per 1/120 s.
const (
	glideStep     = time.Second / 120
	glideDecay    = 0.9711 // per glideStep
	glideMinSpeed = 150.0  // points/s at release below which nothing glides
	glideMinStep  = 0.5    // points per step that ends the glide
	glideMaxSteps = 360    // 3 s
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
type glide struct{ stop, done chan struct{} }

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
		}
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
