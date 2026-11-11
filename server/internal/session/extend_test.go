package session

import (
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/luke/android-mac/server/internal/tablet"
	"github.com/luke/android-mac/server/internal/video"
)

type fakeDisplay struct {
	mu        sync.Mutex
	hello     Hello
	activated []uint16
	keyframes int
	closed    bool
}

func (d *fakeDisplay) Config() Config {
	return Config{Mode: "extend", Display: tablet.Rect{X: 1512, Width: 1480, Height: 924}, Area: tablet.FullArea,
		Video: &VideoConfig{Codec: "h264", Profile: "high", Level: "5.2", Width: 1920, Height: 1198, FPS: 120,
			Bitrate: 20000000, Content: tablet.Rect{Width: 1920, Height: 1198}}}
}
func (d *fakeDisplay) Activated(sid uint32, c Config) {
	d.mu.Lock()
	d.activated = append(d.activated, c.ID)
	d.mu.Unlock()
}
func (d *fakeDisplay) KeyframeRequest() { d.mu.Lock(); d.keyframes++; d.mu.Unlock() }
func (d *fakeDisplay) Close()           { d.mu.Lock(); d.closed = true; d.mu.Unlock() }
func (d *fakeDisplay) get() (Hello, []uint16, int, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.hello, append([]uint16(nil), d.activated...), d.keyframes, d.closed
}

// The hello an Android tablet really sends: float refresh rates, decoders
// and the video port (6.2).
const helloExtend = `{"type":"hello","proto":2,"device":"SM-X916B","app":"0.1.0",` +
	`"panel":{"width":2960,"height":1848,"refreshRates":[60.000004,120.00001],"currentRefresh":120.00001},` +
	`"decoders":[{"codec":"h264","maxLevel":"5.2","lowLatency":true},{"codec":"hevc","maxLevel":"5.2","lowLatency":false}],` +
	`"input":{"stylus":true,"pressure":true,"tilt":true,"hover":true,"buttons":1},"videoPort":50123}`

func TestExtendSession(t *testing.T) {
	d := &fakeDisplay{}
	r := newRig(t, func(s *Server) {
		s.Open = func(h Hello, _ net.Addr) (Display, error) {
			d.mu.Lock()
			d.hello = h
			d.mu.Unlock()
			return d, nil
		}
	})
	tb := r.dial(helloExtend)
	m := tb.expectType("session")
	if m["mode"] != "extend" {
		t.Fatalf("mode %v", m["mode"])
	}
	cfg := m["config"].(map[string]any)
	if cfg["codec"] != "h264" || cfg["level"] != "5.2" || cfg["width"].(float64) != 1920 ||
		cfg["height"].(float64) != 1198 || cfg["fps"].(float64) != 120 || cfg["rotation"].(float64) != 0 {
		t.Fatalf("config %v", cfg)
	}
	if _, ok := cfg["area"]; ok {
		t.Fatal("video config must not carry tablet area")
	}
	color := cfg["color"].(map[string]any)
	if color["matrix"] != "bt709" || color["range"] != "limited" {
		t.Fatalf("color %v", color)
	}
	content := cfg["content"].(map[string]any)
	if content["width"].(float64) != 1920 || content["height"].(float64) != 1198 {
		t.Fatalf("content %v", content)
	}
	h, _, _, _ := d.get()
	if h.VideoPort != 50123 || h.Panel.CurrentRefresh < 120 || len(h.Panel.RefreshRates) != 2 ||
		len(h.Decoders) != 2 || h.Decoders[0] != (video.Decoder{Codec: "h264", MaxLevel: "5.2", LowLatency: true}) {
		t.Fatalf("hello %+v", h)
	}

	// A keyframe request before active is ignored: video has not started.
	tb.sendLine(`{"type":"keyframeRequest","configId":1,"lastGoodFrameId":0,"reason":"start"}`)
	tb.sendLine(`{"type":"ready","configId":1,"lastStateSeq":0}`)
	tb.expectType("active")
	tb.sendLine(`{"type":"keyframeRequest","configId":7,"lastGoodFrameId":3,"reason":"loss"}`) // stale config
	tb.sendLine(`{"type":"keyframeRequest","configId":1,"lastGoodFrameId":3,"reason":"loss"}`)
	waitUntil(t, func() bool { _, a, k, _ := d.get(); return len(a) == 1 && a[0] == 1 && k == 1 })
	if _, applied := r.sink.snapshot(); len(applied) != 1 {
		t.Fatalf("pen mapping not applied: %v", applied)
	}

	tb.sendLine(`{"type":"bye","reason":"user"}`)
	waitUntil(t, func() bool { _, _, _, c := d.get(); return c })
}

func TestExtendOpenError(t *testing.T) {
	r := newRig(t, func(s *Server) {
		s.Open = func(Hello, net.Addr) (Display, error) { return nil, errors.New("no CGVirtualDisplay") }
	})
	tb := r.dial(helloExtend)
	if m := tb.expectType("error"); m["code"] != "unsupported_config" {
		t.Fatalf("%v", m)
	}
}

// A replacing connection opens its display only after the old one closed,
// so two virtual monitors never exist at once.
func TestExtendReplaceClosesFirst(t *testing.T) {
	var mu sync.Mutex
	var open, maxOpen int
	var displays []*countingDisplay
	r := newRig(t, func(s *Server) {
		s.Open = func(Hello, net.Addr) (Display, error) {
			mu.Lock()
			defer mu.Unlock()
			open++
			maxOpen = max(maxOpen, open)
			cd := &countingDisplay{fakeDisplay: &fakeDisplay{}, mu: &mu, open: &open}
			displays = append(displays, cd)
			return cd, nil
		}
	})
	a := r.dial(helloExtend)
	a.expectType("session")
	b := r.dial(helloExtend)
	b.expectType("session")
	if m := a.next(); m["type"] != "bye" || m["reason"] != "replaced" {
		t.Fatalf("%v", m)
	}
	mu.Lock()
	defer mu.Unlock()
	if maxOpen != 1 || len(displays) != 2 {
		t.Fatalf("max open %d, displays %d", maxOpen, len(displays))
	}
}

type countingDisplay struct {
	*fakeDisplay
	mu   *sync.Mutex
	open *int
}

func (c *countingDisplay) Close() { c.mu.Lock(); *c.open--; c.mu.Unlock() }

func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
