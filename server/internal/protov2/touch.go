package protov2

import "encoding/binary"

// MsgTouch carries one finger gesture step (spec 4.6). The tablet recognizes gestures
// (tap, drag, two-finger scroll and pinch, two-finger tap, long press, three-or-more-finger
// swipe) and sends what the Mac
// should post; the Mac only maps coordinates and posts mouse, scroll and gesture events.
const MsgTouch byte = 0x03

// TouchSize is the full size of a Touch message.
const TouchSize = InputHeaderSize + 28

// Touch actions.
const (
	TouchLeftDown   byte = 1 // press at (X, Y); Clicks is the click count (2 for a double tap)
	TouchLeftDrag   byte = 2 // move while pressed
	TouchLeftUp     byte = 3 // release at (X, Y)
	TouchRightClick byte = 4 // secondary click at (X, Y)
	TouchScroll     byte = 5 // scroll by (DX, DY) with the pointer at (X, Y); Phase says which part
	TouchCancel     byte = 6 // the gesture ended without its own end: release what is pressed
	TouchMagnify    byte = 7 // pinch: DX is the magnification change since the last step; Phase says which part
	TouchSwipe      byte = 8 // three or more fingers: Clicks is the axis (SwipeHorizontal/Vertical), DX the movement; Phase says which part
)

// Swipe axes (TouchSwipe, in Clicks).
const (
	SwipeHorizontal byte = 1
	SwipeVertical   byte = 2
)

// Scroll phases (TouchScroll).
const (
	ScrollBegan    byte = 1
	ScrollChanged  byte = 2
	ScrollEnded    byte = 3 // for TouchScroll, DX/DY are then the release velocity per second (momentum)
	ScrollMayBegin byte = 4 // TouchScroll only: fingers touched; stops momentum, posts nothing else
)

// Touch is the body of a Touch message. X, Y are normalised to the video area like pen
// samples; DX, DY are finger movement in the same units (content follows the fingers).
type Touch struct {
	Action, Clicks, Phase byte
	EventTimeUs           int64
	X, Y, DX, DY          float32
}

// MarshalTouch encodes a 40-byte Touch message.
func MarshalTouch(sessionID uint32, configID uint16, t Touch) []byte {
	buf := make([]byte, TouchSize)
	putHeader(buf, MsgTouch, TouchSize, sessionID, configID)
	buf[12], buf[13], buf[14] = t.Action, t.Clicks, t.Phase
	binary.BigEndian.PutUint64(buf[16:24], uint64(t.EventTimeUs))
	putF32(buf[24:], t.X)
	putF32(buf[28:], t.Y)
	putF32(buf[32:], t.DX)
	putF32(buf[36:], t.DY)
	return buf
}

func getTouch(buf []byte) Touch {
	return Touch{Action: buf[12], Clicks: buf[13], Phase: buf[14],
		EventTimeUs: int64(binary.BigEndian.Uint64(buf[16:24])),
		X:           getF32(buf[24:]), Y: getF32(buf[28:]), DX: getF32(buf[32:]), DY: getF32(buf[36:])}
}
