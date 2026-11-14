package tablet

import (
	"math"
	"time"

	"github.com/luke/android-mac/server/internal/protov2"
)

// PointKind is the kind of tablet pointer event to post.
type PointKind int

const (
	PointHover PointKind = iota // mouse moved, pen not touching
	PointDown                   // left mouse down
	PointDrag                   // left mouse dragged
	PointUp                     // left mouse up
)

// Point is one tablet pointer event in global display points.
type Point struct {
	Kind         PointKind
	X, Y         float64
	Pressure     float64 // 0..1, after the curve
	TiltX, TiltY float64 // −1..1
	Buttons      uint32  // tablet button mask: bit0 tip, bit1 lower, bit2 upper
	Tool         byte    // protov2.ToolPen or protov2.ToolEraser
	Clicks       int     // click count of a down/drag/up: 2 for the second tap of a double click
}

// MouseKind is a plain (finger) mouse event.
type MouseKind int

const (
	MouseMove MouseKind = iota
	MouseLeftDown
	MouseLeftDrag
	MouseLeftUp
	MouseRightDown
	MouseRightUp
)

// Poster posts tablet events to the OS. The CoreGraphics implementation
// is CGPoster; tests use a recorder.
type Poster interface {
	Proximity(enter bool, tool byte)
	Point(p Point)
	Mouse(kind MouseKind, x, y float64, clicks int)
	// Scroll posts a continuous (trackpad-like) scroll in points; phase is protov2.Scroll*.
	Scroll(dx, dy float64, phase byte)
	// ScrollMomentum posts momentum after the fingers lift; mphase 1 began, 2 continued, 3 ended.
	ScrollMomentum(dx, dy float64, mphase int)
	// Magnify posts a pinch step (magnification change); phase is protov2.Scroll* 1..3.
	Magnify(delta float64, phase byte)
	// DockSwipe posts a dock swipe step; axis is protov2.Swipe*, phase protov2.Scroll* 1..3.
	DockSwipe(axis int, progress, step, velocity float64, phase byte)
}

// Double clicks: macOS counts clicks from the posted click state, so the sink has to.
// The interval is the system default (NSEvent.doubleClickInterval, 0.5 s); the distance
// allows for a pen or finger landing a little apart the second time.
const (
	multiClickTime     = 500 * time.Millisecond
	multiClickDistance = 8.0 // points
)

type clickCounter struct {
	at     time.Time
	x, y   float64
	clicks int
}

func (c *clickCounter) down(now time.Time, x, y float64) int {
	if c.clicks > 0 && now.Sub(c.at) <= multiClickTime && math.Hypot(x-c.x, y-c.y) <= multiClickDistance {
		c.clicks++
	} else {
		c.clicks = 1
	}
	c.at, c.x, c.y = now, x, y
	return c.clicks
}

// Sink implements pen.Sink by converting samples and posting tablet
// events. Like pen.Processor it is not safe for concurrent use.
type Sink struct {
	post   Poster
	mapper Mapper
	curve  PressureCurve

	tool    byte // tool in proximity, 0 = none
	down    bool
	buttons byte // protov2 button bits of the last state
	x, y    float64
	havePos bool
	clicks  clickCounter
	now     func() time.Time

	finger      bool // a finger holds the left button
	fingerX     float64
	fingerY     float64
	fingerN     int  // click count of the finger press
	scrolling   bool // a finger scroll began and has not ended
	scrollStats scrollTiming
	pump        *scrollPump // re-times the scroll's steps while it lasts

	magnifying    bool // a pinch began and has not ended
	swiping       bool // a dock swipe began and has not ended
	swipeAxis     int
	swipeProgress float64
	glide         *glide        // momentum still being posted
	carry         flickCarry    // speed of the glide a touch stopped, for the next flick
	glideEvery    time.Duration // momentum step interval; 0 posts all steps at once (tests)
}

// NewSink returns a sink that maps input onto mapper.Display.
func NewSink(post Poster, mapper Mapper, curve PressureCurve) *Sink {
	return &Sink{post: post, mapper: mapper, curve: curve, now: time.Now, glideEvery: glideStep}
}

// SetMapper changes the target display or area, e.g. after configure.
// The caller applies it only while no stroke is down (protocol v2 6.3).
func (k *Sink) SetMapper(m Mapper) { k.mapper = m }

// SetCurve changes the pressure curve.
func (k *Sink) SetCurve(c PressureCurve) { k.curve = c }

func (k *Sink) ProximityIn(s protov2.PenSample) {
	k.enter(s.ToolType)
	k.buttons = s.Buttons
	k.point(PointHover, s)
}

func (k *Sink) ProximityOut(s protov2.PenSample) {
	if k.down {
		k.point(PointUp, s)
	}
	if k.tool != 0 {
		k.post.Proximity(false, k.tool)
		k.tool = 0
	}
	k.buttons = 0
}

func (k *Sink) Down(s protov2.PenSample) {
	k.enter(s.ToolType)
	k.buttons = s.Buttons
	k.down = true
	k.point(PointDown, s)
}

func (k *Sink) Move(s protov2.PenSample) {
	switch {
	case k.down && s.Contact():
		k.point(PointDrag, s)
	case !k.down && !s.Contact():
		k.enter(s.ToolType)
		k.point(PointHover, s)
	}
	// Contact while up, or hover while down, cannot be expressed as one
	// event; the processor does not emit either.
}

func (k *Sink) Up(s protov2.PenSample) { k.release(s) }

// Cancel lifts the pen at s. CoreGraphics has no cancel event, so this is
// an up; the processor passes the last accepted position.
func (k *Sink) Cancel(s protov2.PenSample) { k.release(s) }

func (k *Sink) Buttons(s protov2.PenSample) {
	k.buttons = s.Buttons
	if k.tool == 0 {
		return
	}
	if k.down {
		k.point(PointDrag, s)
	} else {
		k.point(PointHover, s)
	}
}

func (k *Sink) release(s protov2.PenSample) {
	if !k.down {
		return
	}
	k.point(PointUp, s)
	k.down = false
}

// enter puts tool in proximity, leaving first if another tool was in
// proximity (S Pen flipped to its eraser end, for example).
func (k *Sink) enter(tool byte) {
	if tool != protov2.ToolEraser {
		tool = protov2.ToolPen
	}
	if k.tool == tool {
		return
	}
	if k.tool != 0 {
		k.post.Proximity(false, k.tool)
	}
	k.post.Proximity(true, tool)
	k.tool = tool
}

func (k *Sink) point(kind PointKind, s protov2.PenSample) {
	if x, y, ok := k.mapper.Map(s.X, s.Y); ok {
		k.x, k.y, k.havePos = x, y, true
	} else if !k.havePos {
		return // nothing sensible to post yet
	}
	contact := kind == PointDown || kind == PointDrag
	p := Point{Kind: kind, X: k.x, Y: k.y, Tool: k.tool, Clicks: k.clicks.clicks}
	if kind == PointDown {
		p.Clicks = k.clicks.down(k.now(), k.x, k.y)
	}
	if p.Tool == 0 {
		p.Tool = protov2.ToolPen
	}
	if contact {
		p.Pressure = k.curve.Apply(s.Pressure, true)
		p.Buttons |= 1
	}
	p.TiltX, p.TiltY = Tilt(s.Tilt, s.Orientation)
	if k.buttons&1 != 0 {
		p.Buttons |= 1 << 1
	}
	if k.buttons&2 != 0 {
		p.Buttons |= 1 << 2
	}
	k.post.Point(p)
}
