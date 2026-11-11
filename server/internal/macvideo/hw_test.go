//go:build darwin

package macvideo

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// TestHardware creates a real virtual display (it appears in System
// Settings → Displays for a few seconds) and, if Screen Recording is
// already allowed, captures and encodes it. Run with MACTAB_HW=1.
func TestHardware(t *testing.T) {
	if os.Getenv("MACTAB_HW") != "1" {
		t.Skip("set MACTAB_HW=1 to create a virtual display")
	}
	d, err := NewDisplay(1480, 924, 120, 239)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	i := d.Info
	t.Logf("display %d at (%.0f,%.0f) %.0fx%.0f pt, mode %dx%d px @ %.3f Hz", i.ID, i.X, i.Y, i.WidthPt, i.HeightPt, i.PixelsWide, i.PixelsHigh, i.Refresh)
	if i.WidthPt != 1480 || i.HeightPt != 924 {
		t.Errorf("bounds %vx%v, want 1480x924", i.WidthPt, i.HeightPt)
	}
	if i.PixelsWide != 2960 || i.PixelsHigh != 1848 {
		t.Errorf("pixels %dx%d, want 2960x1848 (HiDPI)", i.PixelsWide, i.PixelsHigh)
	}
	if i.Refresh < 119.5 {
		t.Errorf("refresh %.3f, want 120", i.Refresh)
	}
	if !ScreenCaptureAllowed(false) {
		t.Skip("Screen Recording not allowed; capture not tested")
	}
	for _, c := range []struct {
		name string
		cfg  PipelineConfig
		// first NAL type of a keyframe: H.264 SPS 7, HEVC VPS 32
		firstNAL func(b byte) bool
	}{
		{"h264", PipelineConfig{Width: 1920, Height: 1198, FPS: 120, Bitrate: 20_000_000, ShowCursor: true},
			func(b byte) bool { return b&0x1f == 7 }},
		{"hevc-native", PipelineConfig{Width: 2960, Height: 1848, FPS: 120, Bitrate: 40_000_000, ShowCursor: true, HEVC: true},
			func(b byte) bool { return (b>>1)&0x3f == 32 }},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := &countSink{}
			p, err := Start(i.ID, c.cfg, s)
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Second)
			p.RequestKeyframe() // static screen: must re-encode the last capture
			time.Sleep(time.Second)
			t.Logf("stages %+v", p.Stats())
			p.Stop()
			s.mu.Lock()
			defer s.mu.Unlock()
			t.Logf("frames %d, keyframes %d, first %d bytes", s.frames, s.keys, len(s.first))
			if s.frames == 0 {
				t.Fatal("no frames")
			}
			if !s.firstKey || !bytes.HasPrefix(s.first, []byte{0, 0, 0, 1}) || len(s.first) < 5 || !c.firstNAL(s.first[4]) {
				t.Fatalf("first frame keyframe=%v starts % x, want parameter sets", s.firstKey, s.first[:min(8, len(s.first))])
			}
			if s.keys < 2 {
				t.Errorf("keyframe request on a static screen gave %d keyframes, want 2", s.keys)
			}
		})
	}
}

type countSink struct {
	mu           sync.Mutex
	frames, keys int
	first        []byte
	firstKey     bool
}

func (s *countSink) ShouldEncode() bool { return true }
func (s *countSink) Frame(b []byte, key bool, us int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.frames == 0 {
		s.first, s.firstKey = b, key
	}
	s.frames++
	if key {
		s.keys++
	}
}

// TestCaptureRate measures how many of the display's refreshes reach the
// encoder while a load program animates the screen. Diagnostic, not a check.
//
//	MACTAB_RATE=1 MACTAB_ANIM=/path/animate [MACTAB_SIZE=2220x1386] [MACTAB_HZ=120]
//	[MACTAB_SCREEN=virtual|main] [MACTAB_ANIM_MODE=ca|draw] go test -run TestCaptureRate -v
//
// The load program takes: seconds, mode, and "main" to animate the main
// display instead of the 1480×924 pt virtual one.
func TestCaptureRate(t *testing.T) {
	if os.Getenv("MACTAB_RATE") != "1" || os.Getenv("MACTAB_ANIM") == "" {
		t.Skip("set MACTAB_RATE=1 and MACTAB_ANIM")
	}
	w, h, hz := 2220, 1386, 120
	if s := os.Getenv("MACTAB_SIZE"); s != "" {
		fmt.Sscanf(s, "%dx%d", &w, &h)
	}
	if s := os.Getenv("MACTAB_HZ"); s != "" {
		fmt.Sscanf(s, "%d", &hz)
	}
	mode := os.Getenv("MACTAB_ANIM_MODE")
	if mode == "" {
		mode = "ca"
	}
	var id uint32
	animArgs := []string{"8", mode}
	if os.Getenv("MACTAB_SCREEN") == "main" {
		id = mainDisplayID()
		animArgs = append(animArgs, "main")
	} else {
		d, err := NewDisplay(1480, 924, float64(hz), 239)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		id = d.Info.ID
		t.Logf("virtual display %d: %dx%d px @ %.2f Hz", id, d.Info.PixelsWide, d.Info.PixelsHigh, d.Info.Refresh)
	}
	anim := exec.Command(os.Getenv("MACTAB_ANIM"), animArgs...)
	anim.Stderr = os.Stderr
	if err := anim.Start(); err != nil {
		t.Fatal(err)
	}
	defer anim.Wait()
	time.Sleep(1500 * time.Millisecond)
	p, err := Start(id, PipelineConfig{Width: w, Height: h, FPS: hz, Bitrate: 30_000_000, ShowCursor: true, HEVC: os.Getenv("MACTAB_CODEC") != "h264"}, &countSink{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	time.Sleep(time.Second)
	last := p.Stats()
	for i := 0; i < 4; i++ {
		time.Sleep(time.Second)
		s := p.Stats()
		enc := s.Encoded - last.Encoded
		avg := 0.0
		if enc > 0 {
			avg = float64(s.EncodeUsSum-last.EncodeUsSum) / float64(enc) / 1000
		}
		t.Logf("%dx%d@%d: outputs %d, new %d, idle %d, refreshes skipped %d, encodes %d, capture→encoded %.1f ms avg %.1f max",
			w, h, hz, s.Callbacks-last.Callbacks, s.Complete-last.Complete, s.Idle-last.Idle,
			s.SkippedRefreshes-last.SkippedRefreshes, s.Encodes-last.Encodes, avg, float64(s.EncodeUsMax)/1000)
		last = s
	}
}
