package main

import (
	"net"
	"testing"
	"time"
)

func TestVirtualScreenCoordinates(t *testing.T) {
	s := VirtualScreen{Left: -1920, Top: 0, Width: 4480, Height: 1440, DPI: 144}
	if got := s.DPIScale(); got != 1.5 {
		t.Fatalf("expected 1.5 DPI scale, got %v", got)
	}
	nx, ny := s.ToNormalized(-1920, 720)
	if nx != 0 || ny != 720 {
		t.Fatalf("unexpected normalized: (%v, %v)", nx, ny)
	}
	vx, vy := s.ToVirtual(0, 720)
	if vx != -1920 || vy != 720 {
		t.Fatalf("unexpected virtual: (%v, %v)", vx, vy)
	}
}

func TestEdgePushDetectorLeft(t *testing.T) {
	s := VirtualScreen{Left: 0, Top: 0, Width: 2560, Height: 1440, DPI: 96}
	d := NewEdgePushDetector("left", 30)
	now := time.Now()

	// Not at edge yet
	if ok, _ := d.Feed(s, 100, 720, -20, 0, now); ok {
		t.Fatal("should not trigger away from edge")
	}
	// At left edge, small push
	if ok, _ := d.Feed(s, 0, 720, -15, 0, now.Add(10*time.Millisecond)); ok {
		t.Fatal("should not trigger below threshold")
	}
	// Second push crosses threshold
	ok, pos := d.Feed(s, 0, 720, -20, 0, now.Add(20*time.Millisecond))
	if !ok {
		t.Fatal("expected trigger after crossing threshold")
	}
	if pos != 0.5 {
		t.Fatalf("expected pos 0.5, got %v", pos)
	}
}

func TestSessionHandshakeAndPointerFlow(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()

	hook := NewMouseHook()
	kbdHook := NewKeyboardHook()
	done := make(chan struct{})
	go func() {
		runSession(serverConn, sessionConfig{
			deviceID:   "test-win",
			deviceName: "Test-PC",
			macEdge:    "left",
			scaleDPI:   true,
		}, hook, kbdHook)
		close(done)
	}()

	lc := NewLineConn(clientConn)
	if err := lc.Send(Message{Type: "hello", Protocol: desktopProtocol}); err != nil {
		t.Fatal(err)
	}
	hello, err := lc.Receive()
	if err != nil || hello.Type != "hello" || !hello.NativeCursor {
		t.Fatalf("unexpected hello response: %+v, err=%v", hello, err)
	}

	if err := lc.Send(Message{Type: "enter", Source: "mac", Epoch: 1, X: 2550, Y: 720}); err != nil {
		t.Fatal(err)
	}
	entered, err := lc.Receive()
	if err != nil || entered.Type != "entered" || entered.Epoch != 1 {
		t.Fatalf("unexpected entered response: %+v, err=%v", entered, err)
	}

	if err := lc.Send(Message{Type: "leave", Source: "mac", Epoch: 1}); err != nil {
		t.Fatal(err)
	}
	_ = lc.Close()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("session did not terminate cleanly")
	}
}

func TestDualMonitorTargetBounds(t *testing.T) {
	mons := []MonitorInfo{
		{ID: "MON27", Name: "모니터 1 (2560x1440 · 주)", X: 0, Y: 0, Width: 2560, Height: 1440, DPI: 96, Primary: true},
		{ID: "MON25", Name: "모니터 2 (1920x1080)", X: 2560, Y: 180, Width: 1920, Height: 1080, DPI: 96, Primary: false},
	}
	mon, ok := FindTargetMonitor(mons, "MON25", 0, 0)
	if !ok || mon.ID != "MON25" {
		t.Fatalf("expected MON25, got %+v", mon)
	}

	d := NewEdgePushDetector("bottom", 30)
	now := time.Now()
	// Pushing bottom edge on 27" monitor must NOT trigger Mac handoff when Mac is under 25" monitor
	if trig, _ := d.FeedInBounds(mon.X, mon.Y, mon.Width, mon.Height, 1000, 1439, 0, 40, now); trig {
		t.Fatal("should not trigger on 27-inch monitor when target is 25-inch monitor")
	}
	// Pushing bottom edge of 25" monitor (X=3520, Y=1259) MUST trigger at normalized X=0.5
	trig, pos := d.FeedInBounds(mon.X, mon.Y, mon.Width, mon.Height, 3520, 1259, 0, 40, now.Add(20*time.Millisecond))
	if !trig {
		t.Fatal("expected trigger on 25-inch monitor bottom edge")
	}
	if pos < 0.49 || pos > 0.51 {
		t.Fatalf("expected normalized pos ~0.5 on 25-inch monitor, got %v", pos)
	}
}

func TestMatchBridgeDualMonitor(t *testing.T) {
	mons := []MonitorInfo{
		{ID: "MON27", Name: "모니터 1 (2560x1440 · 주)", X: 0, Y: 0, Width: 2560, Height: 1440, DPI: 120, Primary: true},
		{ID: "MON25", Name: "모니터 2 (1920x1080)", X: 2560, Y: 180, Width: 1920, Height: 1080, DPI: 96, Primary: false},
	}
	bridges := []EdgeBridge{
		{
			MonitorID: "MON25",
			WinEdge:   "bottom",
			WinMin:    0.1,
			WinMax:    0.9,
			MacEdge:   "top",
			MacMin:    0.0,
			MacMax:    1.0,
		},
	}

	// Bottom edge on MON27 should NOT match a bridge attached only to MON25
	if _, _, ok := MatchBridge(mons, bridges, 1280, 1440, "bottom"); ok {
		t.Fatal("expected no bridge match on MON27 bottom edge")
	}

	// Far-left 5% of MON25 bottom edge (outside WinMin=0.1) should NOT match
	if _, _, ok := MatchBridge(mons, bridges, 2560+1920*0.05, 1260, "bottom"); ok {
		t.Fatal("expected no bridge match outside WinMin..WinMax segment")
	}

	// Center of MON25 bottom edge (frac=0.5) should match and map halfway along MacMin..MacMax (~0.5)
	br, macPos, ok := MatchBridge(mons, bridges, 2560+1920*0.5, 1260, "bottom")
	if !ok || br.MonitorID != "MON25" || br.MacEdge != "top" {
		t.Fatalf("unexpected matched bridge: ok=%v bridge=%+v", ok, br)
	}
	if macPos < 0.49 || macPos > 0.51 {
		t.Fatalf("expected mapped macPos ~0.5, got %v", macPos)
	}
}

func TestResolveReturnCursorPos(t *testing.T) {
	s := VirtualScreen{Left: 0, Top: 0, Width: 4480, Height: 1440}
	mons := []MonitorInfo{
		{ID: "MON27", Name: "MON1", X: 0, Y: 0, Width: 2560, Height: 1440, Primary: true},
		{ID: "MON25", Name: "MON2", X: 2560, Y: 180, Width: 1920, Height: 1080},
	}
	bridges := []EdgeBridge{
		{
			MonitorID: "MON25",
			WinEdge:   "bottom",
			WinMin:    0.1,
			WinMax:    0.9,
			MacEdge:   "top",
			MacMin:    0.0,
			MacMax:    1.0,
		},
	}
	vx, vy, ok := resolveReturnCursorPos(s, mons, bridges, "left", "", "top", 0.5)
	if !ok {
		t.Fatal("expected resolved cursor position")
	}
	// Midpoint of MON25 bottom edge (x = 2560 + 1919*0.5 = 3520, y = 180 + 1079 - 6 = 1253)
	if vx < 3510 || vx > 3530 {
		t.Fatalf("expected vx near 3520 inside MON25, got %d", vx)
	}
	if vy != 1253 {
		t.Fatalf("expected vy=1253 (6px above MON25 bottom edge), got %d", vy)
	}
}

func TestAllowedScreenRectsAndClamping(t *testing.T) {
	s := VirtualScreen{Left: 0, Top: 0, Width: 4480, Height: 1440}
	mons := []MonitorInfo{
		{ID: "MON27", Name: "MON1", X: 0, Y: 0, Width: 2560, Height: 1440, Primary: true},
		{ID: "MON25", Name: "MON2", X: 2560, Y: 180, Width: 1920, Height: 1080},
	}

	// Empty ignored list returns nil (no restriction)
	if rects := AllowedScreenRects(s, mons, nil); rects != nil {
		t.Fatalf("expected nil allowed rects when nothing ignored, got %+v", rects)
	}

	// Ignore MON25 (Mac is displayed on MON25 in clamshell)
	rects := AllowedScreenRects(s, mons, []string{"MON25"})
	if len(rects) != 1 || rects[0].Right != 2560 || rects[0].Bottom != 1440 {
		t.Fatalf("unexpected allowed rects: %+v", rects)
	}

	// Cursor inside MON27 stays untouched
	if cx, cy, clamped := ClampPointToRects(rects, 1280, 720); clamped || cx != 1280 || cy != 720 {
		t.Fatalf("expected inside MON27 unclamped, got (%d,%d) clamped=%v", cx, cy, clamped)
	}

	// Cursor attempting to cross into ghost MON25 is clamped onto MON27's right wall (x=2559)
	if cx, cy, clamped := ClampPointToRects(rects, 2600, 600); !clamped || cx != 2559 || cy != 600 {
		t.Fatalf("expected clamp to (2559,600), got (%d,%d) clamped=%v", cx, cy, clamped)
	}

	// Ignoring all monitors falls back safely to unrestricted (nil)
	if safe := AllowedScreenRects(s, mons, []string{"MON27", "MON25"}); safe != nil {
		t.Fatalf("expected safe nil fallback if all monitors ignored, got %+v", safe)
	}
}
