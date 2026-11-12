//go:build darwin

package tablet

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework CoreGraphics -framework ApplicationServices -framework IOKit
#include "tablet_bridge.h"
*/
import "C"

// CGPoster posts tablet events with CoreGraphics at the HID event tap.
// It needs the Accessibility permission.
type CGPoster struct{}

func (CGPoster) Proximity(enter bool, tool byte) {
	C.MTPostProximity(C.bool(enter), C.int(tool))
}

func (CGPoster) Point(p Point) {
	C.MTPostPoint(C.int(p.Kind), C.double(p.X), C.double(p.Y), C.double(p.Pressure),
		C.double(p.TiltX), C.double(p.TiltY), C.uint32_t(p.Buttons), C.int(p.Tool), C.int(max(1, p.Clicks)))
}

func (CGPoster) Mouse(kind MouseKind, x, y float64, clicks int) {
	C.MTPostMouse(C.int(kind), C.double(x), C.double(y), C.int(clicks))
}

func (CGPoster) Scroll(dx, dy float64, phase byte) {
	C.MTPostScroll(C.double(dx), C.double(dy), C.int(phase))
}

func (CGPoster) ScrollMomentum(dx, dy float64, mphase int) {
	C.MTPostScrollMomentum(C.double(dx), C.double(dy), C.int(mphase))
}

func (CGPoster) Magnify(delta float64, phase byte) { C.MTPostMagnify(C.double(delta), C.int(phase)) }

func (CGPoster) DockSwipe(axis int, progress, step, velocity float64, phase byte) {
	C.MTPostDockSwipe(C.int(axis), C.double(progress), C.double(step), C.double(velocity), C.int(phase))
}

// AccessibilityTrusted reports whether this process may post events.
func AccessibilityTrusted() bool { return bool(C.MTAccessibilityTrusted()) }

// MainDisplay returns the CGDirectDisplayID of the main display.
func MainDisplay() uint32 { return uint32(C.MTMainDisplay()) }

// DisplayBounds returns a display's bounds in global points.
func DisplayBounds(id uint32) Rect {
	r := C.MTDisplayBounds(C.uint32_t(id))
	return Rect{X: float64(r.x), Y: float64(r.y), Width: float64(r.width), Height: float64(r.height)}
}

// DisplayRotation returns the display rotation in degrees (0, 90, 180, 270).
func DisplayRotation(id uint32) int { return int(C.MTDisplayRotation(C.uint32_t(id))) }
