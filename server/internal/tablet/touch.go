package tablet

import "github.com/luke/android-mac/server/internal/protov2"

// Touch posts one finger gesture step as plain mouse and scroll events (protocol 4.6).
// A finger never presses while the pen does: the pen wins and the finger step is dropped.
func (k *Sink) Touch(t protov2.Touch) {
	x, y, ok := k.mapper.Map(t.X, t.Y)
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
	case protov2.TouchCancel:
		k.TouchReset()
	}
}

func (k *Sink) scroll(t protov2.Touch, x, y float64, ok bool) {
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
	// Normalised finger movement to points on the Mac display.
	dx := float64(t.DX) * k.mapper.Area.Width * k.mapper.Display.Width
	dy := float64(t.DY) * k.mapper.Area.Height * k.mapper.Display.Height
	if !finite(dx) || !finite(dy) {
		dx, dy = 0, 0
	}
	k.post.Scroll(dx, dy, t.Phase)
	if t.Phase == protov2.ScrollEnded {
		k.scrolling = false
	}
}

func (k *Sink) releaseFinger() {
	if !k.finger {
		return
	}
	k.post.Mouse(MouseLeftUp, k.fingerX, k.fingerY, k.fingerN)
	k.finger = false
}

// TouchReset releases a finger press and ends a scroll (InputReset, session end).
func (k *Sink) TouchReset() {
	k.releaseFinger()
	if k.scrolling {
		k.post.Scroll(0, 0, protov2.ScrollEnded)
		k.scrolling = false
	}
}
