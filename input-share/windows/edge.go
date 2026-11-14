package main

import (
	"math"
	"time"
)

// VirtualScreen describes the full Windows virtual desktop in physical pixels.
type VirtualScreen struct {
	Left   int
	Top    int
	Width  int
	Height int
	DPI    float64 // Primary or active monitor DPI (96.0 = 100%)
}

func (s VirtualScreen) DPIScale() float64 {
	if s.DPI <= 0 {
		return 1.0
	}
	return s.DPI / 96.0
}

// ToNormalized converts physical virtual-screen coordinates into 0-based (0..Width, 0..Height).
func (s VirtualScreen) ToNormalized(x, y int) (float64, float64) {
	return float64(x - s.Left), float64(y - s.Top)
}

// ToVirtual converts 0-based coordinates back into physical virtual-screen coordinates, clamped inside bounds.
func (s VirtualScreen) ToVirtual(nx, ny float64) (int, int) {
	if s.Width <= 1 || s.Height <= 1 {
		return s.Left, s.Top
	}
	cx := math.Max(0, math.Min(float64(s.Width-1), nx))
	cy := math.Max(0, math.Min(float64(s.Height-1), ny))
	return s.Left + int(math.Round(cx)), s.Top + int(math.Round(cy))
}

// OppositeEdge returns the opposite screen edge name.
func OppositeEdge(edge string) string {
	switch edge {
	case "left":
		return "right"
	case "right":
		return "left"
	case "top":
		return "bottom"
	case "bottom":
		return "top"
	default:
		return "left"
	}
}

// EdgePushDetector accumulates outward mouse push at a screen boundary before triggering a handoff.
type EdgePushDetector struct {
	Edge      string // "left", "right", "top", "bottom"
	Threshold float64
	accum     float64
	lastAt    time.Time
}

func NewEdgePushDetector(edge string, threshold float64) *EdgePushDetector {
	if threshold <= 0 {
		threshold = 36.0
	}
	return &EdgePushDetector{
		Edge:      edge,
		Threshold: threshold,
	}
}

func (d *EdgePushDetector) Reset() {
	d.accum = 0
	d.lastAt = time.Time{}
}

// Feed updates the push accumulator against the entire virtual screen.
func (d *EdgePushDetector) Feed(s VirtualScreen, curX, curY int, dx, dy float64, now time.Time) (bool, float64) {
	return d.FeedInBounds(s.Left, s.Top, s.Width, s.Height, curX, curY, dx, dy, now)
}

// FeedInBounds updates the push accumulator within a specific physical bounding box (e.g. one monitor).
func (d *EdgePushDetector) FeedInBounds(left, top, width, height int, curX, curY int, dx, dy float64, now time.Time) (bool, float64) {
	if d.Edge == "" || width <= 2 || height <= 2 {
		return false, 0.5
	}
	if !d.lastAt.IsZero() && now.Sub(d.lastAt) > 300*time.Millisecond {
		d.accum = 0
	}

	const margin = 3
	var atEdge bool
	var outward float64
	var pos float64

	switch d.Edge {
	case "left":
		atEdge = curX <= left+margin && curY >= top && curY < top+height
		outward = -dx
		pos = float64(curY-top) / float64(height)
	case "right":
		atEdge = curX >= left+width-1-margin && curY >= top && curY < top+height
		outward = dx
		pos = float64(curY-top) / float64(height)
	case "top":
		atEdge = curY <= top+margin && curX >= left && curX < left+width
		outward = -dy
		pos = float64(curX-left) / float64(width)
	case "bottom":
		atEdge = curY >= top+height-1-margin && curX >= left && curX < left+width
		outward = dy
		pos = float64(curX-left) / float64(width)
	}

	if !atEdge || outward <= 0 {
		if !atEdge {
			d.accum = 0
		}
		return false, clamp01(pos)
	}

	d.lastAt = now
	d.accum += outward
	if d.accum >= d.Threshold {
		d.accum = 0
		return true, clamp01(pos)
	}
	return false, clamp01(pos)
}

func FindTargetMonitor(monitors []MonitorInfo, targetID string, normX, normY float64) (MonitorInfo, bool) {
	if targetID != "" {
		for _, m := range monitors {
			if m.ID == targetID {
				return m, true
			}
		}
	}
	for _, m := range monitors {
		if normX >= float64(m.X) && normX < float64(m.X+m.Width) &&
			normY >= float64(m.Y) && normY < float64(m.Y+m.Height) {
			return m, true
		}
	}
	for _, m := range monitors {
		if m.Primary {
			return m, true
		}
	}
	if len(monitors) > 0 {
		return monitors[0], true
	}
	return MonitorInfo{}, false
}

// MatchBridge checks if normalized cursor (nx, ny) pushing along winEdge intersects any active EdgeBridge.
// Returns (matchedBridge, mappedMacPosition0to1, ok).
func MatchBridge(monitors []MonitorInfo, bridges []EdgeBridge, nx, ny float64, winEdge string) (EdgeBridge, float64, bool) {
	if len(bridges) == 0 {
		return EdgeBridge{}, 0.5, false
	}
	for _, b := range bridges {
		if b.WinEdge != winEdge {
			continue
		}
		var mon *MonitorInfo
		for i := range monitors {
			if monitors[i].ID == b.MonitorID {
				mon = &monitors[i]
				break
			}
		}
		if mon == nil {
			continue
		}
		if nx < float64(mon.X)-4 || nx > float64(mon.X+mon.Width)+4 ||
			ny < float64(mon.Y)-4 || ny > float64(mon.Y+mon.Height)+4 {
			continue
		}
		var frac float64
		if winEdge == "left" || winEdge == "right" {
			frac = clamp01((ny - float64(mon.Y)) / math.Max(1.0, float64(mon.Height)))
		} else {
			frac = clamp01((nx - float64(mon.X)) / math.Max(1.0, float64(mon.Width)))
		}
		if frac < b.WinMin-0.02 || frac > b.WinMax+0.02 {
			continue
		}
		span := b.WinMax - b.WinMin
		t := 0.5
		if span > 0.001 {
			t = clamp01((frac - b.WinMin) / span)
		}
		macPos := clamp01(b.MacMin + t*(b.MacMax-b.MacMin))
		return b, macPos, true
	}
	return EdgeBridge{}, 0.5, false
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// ScreenRect represents an inclusive-exclusive virtual-screen bounding box [Left, Right) x [Top, Bottom).
type ScreenRect struct {
	Left   int
	Top    int
	Right  int
	Bottom int
}

// AllowedScreenRects returns virtual-screen bounding boxes for monitors not listed in ignored.
// If every monitor were excluded, it safely falls back to returning all monitors.
func AllowedScreenRects(vs VirtualScreen, mons []MonitorInfo, ignored []string) []ScreenRect {
	if len(mons) == 0 || len(ignored) == 0 {
		return nil
	}
	ignoredSet := make(map[string]struct{}, len(ignored))
	for _, id := range ignored {
		if id != "" {
			ignoredSet[id] = struct{}{}
		}
	}
	var allowed []ScreenRect
	for _, m := range mons {
		if _, skip := ignoredSet[m.ID]; skip {
			continue
		}
		if m.Width <= 0 || m.Height <= 0 {
			continue
		}
		left := vs.Left + m.X
		top := vs.Top + m.Y
		allowed = append(allowed, ScreenRect{
			Left:   left,
			Top:    top,
			Right:  left + m.Width,
			Bottom: top + m.Height,
		})
	}
	// Never trap the cursor if all monitors are ignored.
	if len(allowed) == 0 || len(allowed) == len(mons) {
		return nil
	}
	return allowed
}

func PointInRects(rects []ScreenRect, x, y int) bool {
	if len(rects) == 0 {
		return true
	}
	for _, r := range rects {
		if x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom {
			return true
		}
	}
	return false
}

// ClampPointToRects clamps (x, y) onto the nearest point inside rects when outside all allowed monitors.
func ClampPointToRects(rects []ScreenRect, x, y int) (int, int, bool) {
	if len(rects) == 0 || PointInRects(rects, x, y) {
		return x, y, false
	}
	bestX, bestY := x, y
	bestDistSq := math.MaxFloat64
	for _, r := range rects {
		if r.Right <= r.Left || r.Bottom <= r.Top {
			continue
		}
		cx := x
		if cx < r.Left {
			cx = r.Left
		} else if cx >= r.Right {
			cx = r.Right - 1
		}
		cy := y
		if cy < r.Top {
			cy = r.Top
		} else if cy >= r.Bottom {
			cy = r.Bottom - 1
		}
		dx := float64(cx - x)
		dy := float64(cy - y)
		d2 := dx*dx + dy*dy
		if d2 < bestDistSq {
			bestDistSq = d2
			bestX = cx
			bestY = cy
		}
	}
	return bestX, bestY, true
}
