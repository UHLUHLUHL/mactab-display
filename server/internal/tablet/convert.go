// Package tablet turns processed pen actions (package pen) into macOS
// tablet events. Conversion math lives here in plain Go so it can be
// tested without posting events; the CoreGraphics calls are in poster.go.
package tablet

import "math"

// Rect is a rectangle in macOS global display coordinates (points,
// origin at the top-left of the main display, y grows downward).
type Rect struct {
	X, Y, Width, Height float64
}

// Area is the part of the target display that the tablet input rectangle
// maps onto, in 0..1 units of the target (protocol v2 6.3 `area`).
type Area struct {
	X, Y, Width, Height float64
}

// FullArea maps the input rectangle onto the whole display.
var FullArea = Area{0, 0, 1, 1}

// Valid reports whether the area lies inside the unit square and has a
// positive size.
func (a Area) Valid() bool {
	const eps = 1e-5
	return a.Width > 0 && a.Height > 0 && a.X >= 0 && a.Y >= 0 &&
		a.X+a.Width <= 1+eps && a.Y+a.Height <= 1+eps
}

// Mapper converts normalised pen coordinates to global display points.
// The tablet already sends coordinates in the Mac display's orientation
// (protocol v2 6.3), so no rotation is applied here.
type Mapper struct {
	Display Rect
	Area    Area
}

// Map returns the global point for normalised (x, y). ok is false for
// non-finite input, which the caller must not inject.
func (m Mapper) Map(x, y float32) (px, py float64, ok bool) {
	fx, fy := float64(x), float64(y)
	if !finite(fx) || !finite(fy) {
		return 0, 0, false
	}
	fx, fy = clamp(fx, 0, 1), clamp(fy, 0, 1)
	px = m.Display.X + (m.Area.X+fx*m.Area.Width)*m.Display.Width
	py = m.Display.Y + (m.Area.Y+fy*m.Area.Height)*m.Display.Height
	// Keep the last row/column on this display: a point exactly on the
	// right or bottom edge belongs to the neighbouring display.
	const edge = 1e-3
	px = clamp(px, m.Display.X, m.Display.X+m.Display.Width-edge)
	py = clamp(py, m.Display.Y, m.Display.Y+m.Display.Height-edge)
	return px, py, true
}

// PressureCurve maps tablet pressure (0..1, before any curve) to the
// pressure that is injected. Gamma 1 is linear (design doc 9: linear by
// default, user curve optional). Gamma < 1 makes light strokes heavier.
type PressureCurve struct {
	Gamma float64
}

// LinearPressure is the default curve.
var LinearPressure = PressureCurve{Gamma: 1}

// Apply converts one sample's pressure. A contact sample whose pressure is
// not reported (NaN) is treated as full pressure so the stroke is still
// drawn; hover is always 0.
func (c PressureCurve) Apply(p float32, contact bool) float64 {
	if !contact {
		return 0
	}
	v := float64(p)
	if math.IsNaN(v) {
		return 1
	}
	v = clamp(v, 0, 1)
	if c.Gamma > 0 && c.Gamma != 1 {
		v = math.Pow(v, c.Gamma)
	}
	return v
}

// Tilt converts Android AXIS_TILT (radians from perpendicular, 0..π/2)
// and AXIS_ORIENTATION (radians; 0 = toward the top of the screen,
// +π/2 = right, −π/2 = left) into CoreGraphics tilt fields, each in
// −1..1 (x positive = right, y positive = down). The direction convention
// has to be confirmed on the device and in Krita. Missing values (NaN)
// give no tilt rather than a made-up one.
func Tilt(tilt, orientation float32) (tx, ty float64) {
	t, o := float64(tilt), float64(orientation)
	if !finite(t) || !finite(o) {
		return 0, 0
	}
	m := math.Sin(clamp(t, 0, math.Pi/2))
	return m * math.Sin(o), -m * math.Cos(o)
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
