//go:build !windows

package main

import "sync/atomic"

const wheelDelta = 120

func InitPlatform()    {}
func IsElevated() bool { return false }

func GetVirtualScreen() VirtualScreen {
	return VirtualScreen{Left: 0, Top: 0, Width: 2560, Height: 1440, DPI: 96}
}

func GetMonitors() []MonitorInfo {
	return []MonitorInfo{
		{ID: "MON1", Name: "모니터 1 (2560x1440 · 주)", X: 0, Y: 0, Width: 2560, Height: 1440, DPI: 96, Primary: true},
	}
}

func GetCursorPos() (int, int, bool)               { return 0, 0, false }
func SetCursorPos(x, y int)                        {}
func InjectMoveRelative(dx, dy int32)              {}
func InjectMoveAbsolute(s VirtualScreen, x, y int) {}
func InjectButtons(prevMask, newMask int)          {}
func InjectScroll(dx, dy float64)                  {}
func InjectKeyboardReport(prev, next [8]byte)      {}
func InjectKeyRepeat(byte)                         {}

type MouseHookEvent struct {
	Kind    string
	X, Y    int
	DX, DY  int
	Button  int
	Down    bool
	Delta   int
	Blocked bool
}

type MouseHook struct {
	observing atomic.Bool
	events    chan MouseHookEvent
	capturing atomic.Bool
	overflow  atomic.Bool
}

func NewMouseHook() *MouseHook                                  { return &MouseHook{events: make(chan MouseHookEvent, 256)} }
func (h *MouseHook) Events() <-chan MouseHookEvent              { return h.events }
func (h *MouseHook) SetCapturing(on bool, anchorX, anchorY int) { h.capturing.Store(on) }
func (h *MouseHook) Overflowed() bool                           { return h.overflow.Swap(false) }
func PhysicalInputHeld() bool                                   { return false }
func (h *MouseHook) SetAllowedRects(rects []ScreenRect)         {}
func (h *MouseHook) Start()                                     {}
func (h *MouseHook) Stop()                                      {}

type KeyboardHookEvent struct {
	Report          [8]byte
	EmergencyReturn bool
	RepeatUsage     byte
}

type KeyboardHook struct {
	events           chan KeyboardHookEvent
	capturing        atomic.Bool
	overflow         atomic.Bool
	emergency        chan struct{}
	EmergencyRelease func()
	RestoreDisplays  func()
	PreparePaste     func(uint64) bool
	CancelExchange   func() bool
}

func NewKeyboardHook() *KeyboardHook {
	return &KeyboardHook{events: make(chan KeyboardHookEvent, 128), emergency: make(chan struct{}, 1)}
}
func (k *KeyboardHook) Events() <-chan KeyboardHookEvent { return k.events }
func (k *KeyboardHook) SetCapturing(on bool)             { k.capturing.Store(on) }
func (k *KeyboardHook) EmergencyEvents() <-chan struct{} { return k.emergency }
func (k *KeyboardHook) Overflowed() bool                 { return k.overflow.Swap(false) }
func (k *KeyboardHook) HasPressed() bool                 { return false }
func (k *KeyboardHook) Start()                           {}
func (k *KeyboardHook) Stop()                            {}

func (h *MouseHook) Capturing() bool    { return h.capturing.Load() }
func (k *KeyboardHook) Capturing() bool { return k.capturing.Load() }
