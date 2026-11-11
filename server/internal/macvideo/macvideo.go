//go:build darwin

// Package macvideo wraps the native extend-monitor pipeline: a HiDPI
// CGVirtualDisplay at the requested refresh rate, ScreenCaptureKit
// capture scaled to the transmit size, and a VideoToolbox low-latency
// H.264 encoder that hands whole access units to Go.
package macvideo

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -mmacosx-version-min=14.0
#cgo LDFLAGS: -framework CoreGraphics -framework ScreenCaptureKit -framework VideoToolbox -framework CoreMedia -framework CoreVideo -framework Foundation
#include <stdlib.h>
#include <CoreGraphics/CoreGraphics.h>
#include "macvideo_bridge.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime/cgo"
	"sync"
	"unsafe"
)

// DisplayInfo is what macOS actually applied (design doc 6, step 1).
type DisplayInfo struct {
	ID                     uint32
	X, Y                   float64 // origin in global points
	WidthPt, HeightPt      float64
	PixelsWide, PixelsHigh int
	Refresh                float64
}

func infoFrom(c *C.MVDisplayInfo) DisplayInfo {
	return DisplayInfo{
		ID: uint32(c.displayID), X: float64(c.x), Y: float64(c.y), WidthPt: float64(c.widthPt), HeightPt: float64(c.heightPt),
		PixelsWide: int(c.pixelsWide), PixelsHigh: int(c.pixelsHigh), Refresh: float64(c.refresh),
	}
}

// Display is a virtual monitor. It disappears from macOS on Close.
type Display struct {
	ptr  unsafe.Pointer
	once sync.Once
	Info DisplayInfo
}

// NewDisplay creates a HiDPI virtual display of widthPt×heightPt points
// (twice that in pixels) at refresh Hz. ppi (pixels per inch of the 2×
// backing) sets the physical size macOS reports; 0 means 220.
func NewDisplay(widthPt, heightPt int, refresh float64, ppi float64) (*Display, error) {
	if ppi <= 0 {
		ppi = 220
	}
	mmW := float64(widthPt*2) / ppi * 25.4
	mmH := float64(heightPt*2) / ppi * 25.4
	var info C.MVDisplayInfo
	p := C.MVCreateDisplay(C.int(widthPt), C.int(heightPt), C.double(refresh), C.double(mmW), C.double(mmH), &info)
	if p == nil {
		return nil, errors.New(C.GoString(&info.err[0]))
	}
	return &Display{ptr: p, Info: infoFrom(&info)}, nil
}

// Refresh reads the current bounds and mode again.
func (d *Display) Refresh() DisplayInfo {
	var info C.MVDisplayInfo
	C.MVDisplayInfoNow(C.uint32_t(d.Info.ID), &info)
	d.Info = infoFrom(&info)
	return d.Info
}

// SetMode changes the display to widthPt×heightPt points (2× pixels) at refresh Hz,
// e.g. portrait, keeping its display ID.
func (d *Display) SetMode(widthPt, heightPt int, refresh float64) error {
	var info C.MVDisplayInfo
	if C.MVSetDisplayMode(d.ptr, C.int(widthPt), C.int(heightPt), C.double(refresh), &info) == 0 {
		return errors.New(C.GoString(&info.err[0]))
	}
	d.Info = infoFrom(&info)
	return nil
}

// Close removes the virtual display.
func (d *Display) Close() {
	d.once.Do(func() { C.MVDestroyDisplay(d.ptr) })
}

// ScreenCaptureAllowed reports Screen Recording permission; with request
// it shows the system prompt the first time.
func ScreenCaptureAllowed(request bool) bool {
	r := 0
	if request {
		r = 1
	}
	return C.MVScreenCaptureAllowed(C.int(r)) != 0
}

// Sink receives the pipeline output. Both methods are called from native
// threads; Frame must copy nothing (data is already a Go copy) and return
// quickly.
type Sink interface {
	// ShouldEncode is asked before each encode; false defers the newest
	// screen (it is replaced by a newer one or retried in ~2 ms).
	ShouldEncode() bool
	// Frame is one Annex-B access unit; keyframes start with the parameter
	// sets (H.264 SPS/PPS, HEVC VPS/SPS/PPS).
	Frame(data []byte, keyframe bool, captureUs int64)
}

// PipelineConfig sets the transmit stream.
type PipelineConfig struct {
	Width, Height, FPS int
	Bitrate            int
	ShowCursor         bool
	HEVC               bool // HEVC Main instead of H.264 High
}

// Pipeline is a running capture → encode chain for one display.
type Pipeline struct {
	ptr    unsafe.Pointer
	handle cgo.Handle
	once   sync.Once
}

// Start begins capturing displayID. The first encoded frame is an IDR.
// It can block for a few seconds while a new display becomes capturable.
func Start(displayID uint32, cfg PipelineConfig, sink Sink) (*Pipeline, error) {
	h := cgo.NewHandle(sink)
	ccfg := C.MVPipelineConfig{width: C.int(cfg.Width), height: C.int(cfg.Height), fps: C.int(cfg.FPS), bitrate: C.int(cfg.Bitrate)}
	if cfg.ShowCursor {
		ccfg.showCursor = 1
	}
	if cfg.HEVC {
		ccfg.hevc = 1
	}
	var errBuf [512]C.char
	p := C.MVStartPipeline(C.uint32_t(displayID), ccfg, C.uintptr_t(h), &errBuf[0], C.int(len(errBuf)))
	if p == nil {
		h.Delete()
		return nil, fmt.Errorf("capture: %s", C.GoString(&errBuf[0]))
	}
	return &Pipeline{ptr: p, handle: h}, nil
}

// RequestKeyframe makes the next frame an IDR, re-encoding the last
// screen when nothing on the display changes.
func (p *Pipeline) RequestKeyframe() { C.MVRequestKeyframe(p.ptr) }

// SetBitrate changes the average bitrate without restarting the encoder.
func (p *Pipeline) SetBitrate(bps int) { C.MVSetBitrate(p.ptr, C.int(bps)) }

// mainDisplayID is the built-in or primary display, for diagnostics.
func mainDisplayID() uint32 { return uint32(C.CGMainDisplayID()) }

// Stats counts each pipeline stage, for logs and diagnosis.
type Stats struct {
	Callbacks, Complete, Encodes, Encoded, EncodeErrors uint64
	LastStatus                                          int64  // SCFrameStatus, -1 none
	EncodeUsSum                                         uint64 // capture display time → encoded, summed
	EncodeUsMax                                         uint64 // largest since the previous Stats call
	Idle                                                uint64 // outputs with no new screen
	SkippedRefreshes                                    uint64 // refreshes between consecutive new screens
}

// Stats reads the stage counters.
func (p *Pipeline) Stats() Stats {
	var c C.MVStats
	C.MVPipelineStats(p.ptr, &c)
	return Stats{uint64(c.callbacks), uint64(c.complete), uint64(c.encodes), uint64(c.encoded), uint64(c.encodeErrors), int64(c.lastStatus),
		uint64(c.encodeUsSum), uint64(c.encodeUsMax), uint64(c.idle), uint64(c.skippedRefreshes)}
}

// Stop ends capture; no Sink call happens after it returns.
func (p *Pipeline) Stop() {
	p.once.Do(func() {
		C.MVStopPipeline(p.ptr)
		p.handle.Delete()
	})
}

//export goMVShouldEncode
func goMVShouldEncode(h C.uintptr_t) C.int {
	if cgo.Handle(h).Value().(Sink).ShouldEncode() {
		return 1
	}
	return 0
}

//export goMVFrame
func goMVFrame(h C.uintptr_t, data *C.uint8_t, n C.int, key C.int, captureUs C.int64_t) {
	b := C.GoBytes(unsafe.Pointer(data), n)
	cgo.Handle(h).Value().(Sink).Frame(b, key != 0, int64(captureUs))
}
