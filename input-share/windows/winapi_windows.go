//go:build windows

package main

import (
	"fmt"
	"log"
	"math"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	procSetWindowPos               = user32.NewProc("SetWindowPos")
	procShowWindow                 = user32.NewProc("ShowWindow")
	procSetLayeredWindowAttributes = user32.NewProc("SetLayeredWindowAttributes")
	procSetCursor                  = user32.NewProc("SetCursor")
	procLoadCursorW                = user32.NewProc("LoadCursorW")
	procPeekMessageW               = user32.NewProc("PeekMessageW")
	user32                         = syscall.NewLazyDLL("user32.dll")
	shcore                         = syscall.NewLazyDLL("shcore.dll")
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	advapi32                       = syscall.NewLazyDLL("advapi32.dll")

	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procGetDpiForSystem               = user32.NewProc("GetDpiForSystem")
	procGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	procEnumDisplayMonitors           = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW               = user32.NewProc("GetMonitorInfoW")
	procGetDpiForMonitor              = shcore.NewProc("GetDpiForMonitor")
	procSendInput                     = user32.NewProc("SendInput")
	procSetCursorPos                  = user32.NewProc("SetCursorPos")
	procGetCursorPos                  = user32.NewProc("GetCursorPos")
	procSetWindowsHookExW             = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx           = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx                = user32.NewProc("CallNextHookEx")
	procGetMessageW                   = user32.NewProc("GetMessageW")
	procTranslateMessage              = user32.NewProc("TranslateMessage")
	procDispatchMessageW              = user32.NewProc("DispatchMessageW")
	procDefWindowProcW                = user32.NewProc("DefWindowProcW")
	procRegisterClassExW              = user32.NewProc("RegisterClassExW")
	procCreateWindowExW               = user32.NewProc("CreateWindowExW")
	procDestroyWindow                 = user32.NewProc("DestroyWindow")
	procRegisterRawInputDevices       = user32.NewProc("RegisterRawInputDevices")
	procGetRawInputData               = user32.NewProc("GetRawInputData")
	procPostThreadMessageW            = user32.NewProc("PostThreadMessageW")
	procGetAsyncKeyState              = user32.NewProc("GetAsyncKeyState")
	procShowCursor                    = user32.NewProc("ShowCursor")

	procGetCurrentThreadId  = kernel32.NewProc("GetCurrentThreadId")
	procGetModuleHandleW    = kernel32.NewProc("GetModuleHandleW")
	procGetCurrentProcess   = kernel32.NewProc("GetCurrentProcess")
	procOpenProcessToken    = advapi32.NewProc("OpenProcessToken")
	procGetTokenInformation = advapi32.NewProc("GetTokenInformation")
)

const (
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79

	inputMouse = 0

	mouseEventfMove        = 0x0001
	mouseEventfLeftDown    = 0x0002
	mouseEventfLeftUp      = 0x0004
	mouseEventfRightDown   = 0x0008
	mouseEventfRightUp     = 0x0010
	mouseEventfMiddleDown  = 0x0020
	mouseEventfMiddleUp    = 0x0040
	mouseEventfXDown       = 0x0080
	mouseEventfXUp         = 0x0100
	mouseEventfWheel       = 0x0800
	mouseEventfHWheel      = 0x1000
	mouseEventfVirtualDesk = 0x4000
	mouseEventfAbsolute    = 0x8000

	xButton1   = 0x0001
	xButton2   = 0x0002
	wheelDelta = 120

	whMouseLL       = 14
	wmQuit          = 0x0012
	wmInput         = 0x00FF
	wmCaptureCursor = 0x8000 + 73

	ridEvInputSink    = 0x00000100
	ridInput          = 0x10000003
	rimTypeMouse      = 0
	mouseMoveAbsolute = 0x0001
	hwndMessage       = ^uintptr(2) // (HWND)-3

	wmMouseMove   = 0x0200
	wmLButtonDown = 0x0201
	wmLButtonUp   = 0x0202
	wmRButtonDown = 0x0204
	wmRButtonUp   = 0x0205
	wmMButtonDown = 0x0207
	wmMButtonUp   = 0x0208
	wmMouseWheel  = 0x020A
	wmXButtonDown = 0x020B
	wmXButtonUp   = 0x020C
	wmMouseHWheel = 0x020E

	llmhfInjected = 0x00000001

	tokenQuery     = 0x0008
	tokenElevation = 20
)

type point struct {
	X int32
	Y int32
}

type mouseInput struct {
	Type        uint32
	_           uint32 // padding for 64-bit alignment of MOUSEINPUT union
	DX          int32
	DY          int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	_           uint32
	DwExtraInfo uintptr
}

type msLLHookStruct struct {
	Pt          point
	MouseData   uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type rectWin struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type monitorInfoExW struct {
	CbSize    uint32
	RcMonitor rectWin
	RcWork    rectWin
	DwFlags   uint32
	SzDevice  [32]uint16
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  uintptr
	LpszClassName uintptr
	HIconSm       uintptr
}

type rawInputDevice struct {
	UsUsagePage uint16
	UsUsage     uint16
	DwFlags     uint32
	HwndTarget  uintptr
}

type rawInputHeader struct {
	DwType  uint32
	DwSize  uint32
	HDevice uintptr
	WParam  uintptr
}

type rawMouse struct {
	UsFlags            uint16
	_                  uint16
	UsButtonFlags      uint16
	UsButtonData       uint16
	UlRawButtons       uint32
	LLastX             int32
	LLastY             int32
	UlExtraInformation uint32
}

type rawInputMouse struct {
	Header rawInputHeader
	Mouse  rawMouse
}

var (
	_ [80]byte = [unsafe.Sizeof(wndClassExW{})]byte{}
	_ [16]byte = [unsafe.Sizeof(rawInputDevice{})]byte{}
	_ [24]byte = [unsafe.Sizeof(rawInputHeader{})]byte{}
	_ [24]byte = [unsafe.Sizeof(rawMouse{})]byte{}
	_ [48]byte = [unsafe.Sizeof(rawInputMouse{})]byte{}
)

var monitorEnumMu sync.Mutex

func InitPlatform() {
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (DPI_AWARENESS_CONTEXT)-4
	neg4 := ^uintptr(3)
	_, _, _ = procSetProcessDpiAwarenessContext.Call(neg4)
}

func IsElevated() bool {
	proc, _, _ := procGetCurrentProcess.Call()
	var token uintptr
	r, _, _ := procOpenProcessToken.Call(proc, tokenQuery, uintptr(unsafe.Pointer(&token)))
	if r == 0 || token == 0 {
		return false
	}
	defer syscall.CloseHandle(syscall.Handle(token))

	var elevation uint32
	var outLen uint32
	r, _, _ = procGetTokenInformation.Call(
		token,
		tokenElevation,
		uintptr(unsafe.Pointer(&elevation)),
		4,
		uintptr(unsafe.Pointer(&outLen)),
	)
	return r != 0 && elevation != 0
}

func GetVirtualScreen() VirtualScreen {
	left, _, _ := procGetSystemMetrics.Call(smXVirtualScreen)
	top, _, _ := procGetSystemMetrics.Call(smYVirtualScreen)
	w, _, _ := procGetSystemMetrics.Call(smCXVirtualScreen)
	h, _, _ := procGetSystemMetrics.Call(smCYVirtualScreen)
	dpi := 96.0
	if d, _, _ := procGetDpiForSystem.Call(); d > 0 {
		dpi = float64(d)
	}
	return VirtualScreen{
		Left:   int(int32(left)),
		Top:    int(int32(top)),
		Width:  int(int32(w)),
		Height: int(int32(h)),
		DPI:    dpi,
	}
}

func GetMonitors() []MonitorInfo {
	vs := GetVirtualScreen()
	var list []MonitorInfo
	type identity struct{ path, model string }
	names := map[string]identity{}
	if topology, err := queryCCD(); err == nil {
		for _, p := range topology.Paths {
			source, model, path := ccdNames(p)
			names[source] = identity{path, model}
		}
	}

	monitorEnumMu.Lock()
	defer monitorEnumMu.Unlock()

	cb := syscall.NewCallback(func(hMon uintptr, hdc uintptr, lprc uintptr, lparam uintptr) uintptr {
		var mi monitorInfoExW
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		r, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
		if r != 0 {
			w := int(mi.RcMonitor.Right - mi.RcMonitor.Left)
			h := int(mi.RcMonitor.Bottom - mi.RcMonitor.Top)
			if w > 0 && h > 0 {
				dev := syscall.UTF16ToString(mi.SzDevice[:])
				if dev == "" {
					dev = fmt.Sprintf("MON_%d_%d", mi.RcMonitor.Left, mi.RcMonitor.Top)
				}
				dpi := vs.DPI
				var dpiX, dpiY uint32
				if err := procGetDpiForMonitor.Find(); err == nil {
					hr, _, _ := procGetDpiForMonitor.Call(hMon, 0, uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY)))
					if hr == 0 && dpiX > 0 {
						dpi = float64(dpiX)
					}
				}
				primary := (mi.DwFlags & 1) != 0
				id, name := dev, fmt.Sprintf("%dx%d", w, h)
				identity := names[dev]
				if identity.path != "" {
					id = identity.path
				}
				if identity.model != "" {
					name = fmt.Sprintf("%s · %dx%d", identity.model, w, h)
				}
				mmW, mmH := monitorMillimetres(dev)
				list = append(list, MonitorInfo{
					ID:         id,
					Name:       name,
					DevicePath: identity.path,
					Model:      identity.model,
					WidthMM:    mmW, HeightMM: mmH,
					X:       int(mi.RcMonitor.Left) - vs.Left,
					Y:       int(mi.RcMonitor.Top) - vs.Top,
					Width:   w,
					Height:  h,
					DPI:     dpi,
					Primary: primary,
				})
			}
		}
		return 1
	})

	_, _, _ = procEnumDisplayMonitors.Call(0, 0, cb, 0)
	if len(list) == 0 && vs.Width > 0 && vs.Height > 0 {
		list = append(list, MonitorInfo{
			ID:      "PRIMARY",
			Name:    fmt.Sprintf("%dx%d", vs.Width, vs.Height),
			X:       0,
			Y:       0,
			Width:   vs.Width,
			Height:  vs.Height,
			DPI:     vs.DPI,
			Primary: true,
		})
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].X != list[j].X {
			return list[i].X < list[j].X
		}
		return list[i].Y < list[j].Y
	})
	for i := range list {
		tag := ""
		if list[i].Primary {
			tag = " · 주"
		}
		list[i].Name = fmt.Sprintf("모니터 %d (%dx%d%s)", i+1, list[i].Width, list[i].Height, tag)
	}
	return list
}

func GetCursorPos() (int, int, bool) {
	var p point
	r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return int(p.X), int(p.Y), r != 0
}

func SetCursorPos(x, y int) {
	_, _, _ = procSetCursorPos.Call(uintptr(int32(x)), uintptr(int32(y)))
}

func InjectMoveRelative(dx, dy int32) {
	if dx == 0 && dy == 0 {
		return
	}
	in := mouseInput{
		Type:    inputMouse,
		DX:      dx,
		DY:      dy,
		DwFlags: mouseEventfMove,
	}
	_, _, _ = procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func InjectMoveAbsolute(s VirtualScreen, vx, vy int) {
	_, _, _ = procSetCursorPos.Call(uintptr(int32(vx)), uintptr(int32(vy)))
	if s.Width <= 1 || s.Height <= 1 {
		return
	}
	ax := int32(math.Round(float64(vx-s.Left) * 65535.0 / float64(s.Width-1)))
	ay := int32(math.Round(float64(vy-s.Top) * 65535.0 / float64(s.Height-1)))
	in := mouseInput{
		Type:    inputMouse,
		DX:      ax,
		DY:      ay,
		DwFlags: mouseEventfMove | mouseEventfAbsolute | mouseEventfVirtualDesk,
	}
	_, _, _ = procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func InjectButtons(prevMask, newMask int) {
	changed := prevMask ^ newMask
	if changed == 0 {
		return
	}
	var inputs []mouseInput
	addBtn := func(bit int, downFlag, upFlag, mouseData uint32) {
		if changed&(1<<bit) == 0 {
			return
		}
		flag := upFlag
		if newMask&(1<<bit) != 0 {
			flag = downFlag
		}
		inputs = append(inputs, mouseInput{
			Type:      inputMouse,
			MouseData: mouseData,
			DwFlags:   flag,
		})
	}
	addBtn(0, mouseEventfLeftDown, mouseEventfLeftUp, 0)
	addBtn(1, mouseEventfRightDown, mouseEventfRightUp, 0)
	addBtn(2, mouseEventfMiddleDown, mouseEventfMiddleUp, 0)
	addBtn(3, mouseEventfXDown, mouseEventfXUp, xButton1)
	addBtn(4, mouseEventfXDown, mouseEventfXUp, xButton2)

	if len(inputs) > 0 {
		_, _, _ = procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	}
}

func InjectScroll(dx, dy float64) {
	var inputs []mouseInput
	if vy := int32(math.Round(dy * wheelDelta)); vy != 0 {
		inputs = append(inputs, mouseInput{
			Type:      inputMouse,
			MouseData: uint32(vy),
			DwFlags:   mouseEventfWheel,
		})
	}
	if hx := int32(math.Round(-dx * wheelDelta)); hx != 0 {
		inputs = append(inputs, mouseInput{
			Type:      inputMouse,
			MouseData: uint32(hx),
			DwFlags:   mouseEventfHWheel,
		})
	}
	if len(inputs) > 0 {
		_, _, _ = procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	}
}

// MouseHookEvent represents a raw mouse event captured by WH_MOUSE_LL.
type MouseHookEvent struct {
	Kind    string // "move", "button", "wheel", "hwheel"
	X       int
	Y       int
	DX      int
	DY      int
	Button  int  // 0..4
	Down    bool // for button
	Delta   int  // for wheel
	Blocked bool // true if captured while controlling Mac
}

// MouseHook installs WH_MOUSE_LL and Raw Input mouse sink on a dedicated OS-locked thread.
type MouseHook struct {
	capable      atomic.Bool
	observing    atomic.Bool
	stopped      chan struct{}
	capturing    atomic.Bool
	hasRawInput  atomic.Bool
	anchorX      atomic.Int32
	anchorY      atomic.Int32
	lastX        atomic.Int32
	lastY        atomic.Int32
	hasLast      atomic.Bool
	threadID     atomic.Uint32
	hook         uintptr
	events       chan MouseHookEvent
	overflow     atomic.Bool
	allowedMu    sync.RWMutex
	allowedRects []ScreenRect
}

func NewMouseHook() *MouseHook {
	return &MouseHook{
		events:  make(chan MouseHookEvent, 256),
		stopped: make(chan struct{}),
	}
}

func (h *MouseHook) Events() <-chan MouseHookEvent {
	return h.events
}

func (h *MouseHook) SetAllowedRects(rects []ScreenRect) {
	var copied []ScreenRect
	if len(rects) > 0 {
		copied = make([]ScreenRect, len(rects))
		copy(copied, rects)
	}
	h.allowedMu.Lock()
	h.allowedRects = copied
	h.allowedMu.Unlock()

	if len(copied) > 0 && !h.capturing.Load() {
		if x, y, ok := GetCursorPos(); ok {
			if cx, cy, clamped := ClampPointToRects(copied, x, y); clamped {
				SetCursorPos(cx, cy)
				h.lastX.Store(int32(cx))
				h.lastY.Store(int32(cy))
				h.hasLast.Store(true)
			}
		}
	}
}

func (h *MouseHook) getAllowedRects() []ScreenRect {
	h.allowedMu.RLock()
	rects := h.allowedRects
	h.allowedMu.RUnlock()
	return rects
}

func (h *MouseHook) SetCapturing(on bool, anchorX, anchorY int) {
	if on && !h.capable.Load() {
		return
	}
	if on {
		h.anchorX.Store(int32(anchorX))
		h.anchorY.Store(int32(anchorY))
		SetCursorPos(anchorX, anchorY)
		h.capturing.Store(true)
	} else {
		h.capturing.Store(false)
		h.hasLast.Store(false)
	}
	if tid := h.threadID.Load(); tid != 0 {
		value := uintptr(0)
		if on {
			value = 1
		}
		_, _, _ = procPostThreadMessageW.Call(uintptr(tid), wmCaptureCursor, value, 0)
	}
}

func (h *MouseHook) Start() {
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(h.stopped)
		var initial msg
		procPeekMessageW.Call(uintptr(unsafe.Pointer(&initial)), 0, 0, 0, 0)

		tid, _, _ := procGetCurrentThreadId.Call()
		h.threadID.Store(uint32(tid))

		// Create message-only window for Raw Input un-clamped mouse deltas.
		hMod, _, _ := procGetModuleHandleW.Call(0)
		className, _ := syscall.UTF16PtrFromString("MacTabRawMouseSink")
		wndTitle, _ := syscall.UTF16PtrFromString("MacTabRawMouse")
		wndProc := syscall.NewCallback(func(hwnd uintptr, uMsg uint32, wParam uintptr, lParam uintptr) uintptr {
			if uMsg == wmInput {
				h.handleRawInput(lParam)
				_, _, _ = procDefWindowProcW.Call(hwnd, uintptr(uMsg), wParam, lParam)
				return 0
			}
			ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(uMsg), wParam, lParam)
			return ret
		})
		overlayProc := syscall.NewCallback(func(hwnd uintptr, uMsg uint32, wParam, lParam uintptr) uintptr {
			switch uMsg {
			case 0x20:
				procSetCursor.Call(0)
				return 1 // WM_SETCURSOR
			case 0x21:
				return 3 // WM_MOUSEACTIVATE: MA_NOACTIVATE
			case 0x84:
				return 1 // WM_NCHITTEST: HTCLIENT
			}
			value, _, _ := procDefWindowProcW.Call(hwnd, uintptr(uMsg), wParam, lParam)
			return value
		})
		overlayClass, _ := syscall.UTF16PtrFromString("MacTabDesktopInputCapture")
		overlayWC := wndClassExW{CbSize: uint32(unsafe.Sizeof(wndClassExW{})), LpfnWndProc: overlayProc, HInstance: hMod, LpszClassName: uintptr(unsafe.Pointer(overlayClass))}
		procRegisterClassExW.Call(uintptr(unsafe.Pointer(&overlayWC)))
		overlay, _, _ := procCreateWindowExW.Call(0x08080088, uintptr(unsafe.Pointer(overlayClass)), 0, 0x80000000, 0, 0, 1, 1, 0, 0, hMod, 0)
		runtime.KeepAlive(overlayClass)
		if overlay != 0 {
			// Alpha 1 retains pointer hit testing without drawing an opaque panel.
			procSetLayeredWindowAttributes.Call(overlay, 0, 1, 2)
			defer procDestroyWindow.Call(overlay)
		}

		wc := wndClassExW{
			CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			LpfnWndProc:   wndProc,
			HInstance:     hMod,
			LpszClassName: uintptr(unsafe.Pointer(className)),
		}
		_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		hwnd, _, hwndErr := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(className)),
			uintptr(unsafe.Pointer(wndTitle)),
			0, 0, 0, 0, 0,
			hwndMessage, 0, hMod, 0,
		)
		runtime.KeepAlive(className)
		runtime.KeepAlive(wndTitle)
		if hwnd != 0 {
			defer procDestroyWindow.Call(hwnd)
			rid := rawInputDevice{
				UsUsagePage: 0x01,
				UsUsage:     0x02,
				DwFlags:     ridEvInputSink,
				HwndTarget:  hwnd,
			}
			okReg, _, regErr := procRegisterRawInputDevices.Call(
				uintptr(unsafe.Pointer(&rid)),
				1,
				unsafe.Sizeof(rid),
			)
			if okReg != 0 {
				h.hasRawInput.Store(true)
				log.Printf("Raw Input mouse sink registered (un-clamped deltas active)")
			} else {
				log.Printf("RegisterRawInputDevices failed (falling back to WH_MOUSE_LL): %v", regErr)
			}
		} else {
			log.Printf("CreateWindowExW failed for Raw Input sink (falling back to WH_MOUSE_LL): %v", hwndErr)
		}

		cb := syscall.NewCallback(func(nCode int32, wParam uintptr, lParam uintptr) uintptr {
			if nCode >= 0 && lParam != 0 {
				info := (*msLLHookStruct)(unsafe.Pointer(lParam))
				if info.Flags&llmhfInjected == 0 {
					if h.handleHook(uint32(wParam), info) {
						return 1
					}
				}
			}
			ret, _, _ := procCallNextHookEx.Call(h.hook, uintptr(nCode), wParam, lParam)
			return ret
		})

		hk, _, err := procSetWindowsHookExW.Call(whMouseLL, cb, 0, 0)
		if hk == 0 {
			log.Printf("SetWindowsHookExW failed: %v", err)
			return
		}
		h.hook = hk
		h.capable.Store(overlay != 0 && h.hasRawInput.Load())
		defer h.capable.Store(false)
		defer procUnhookWindowsHookEx.Call(hk)

		var m msg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				break
			}
			if m.Message == wmCaptureCursor {
				if m.WParam != 0 && h.capturing.Load() && overlay != 0 {
					screen := GetVirtualScreen()
					ok, _, _ := procSetWindowPos.Call(overlay, ^uintptr(0), uintptr(int32(screen.Left)), uintptr(int32(screen.Top)), uintptr(screen.Width), uintptr(screen.Height), 0x50)
					if ok == 0 {
						h.capturing.Store(false)
					}
					procSetCursor.Call(0)
				} else if overlay != 0 {
					procShowWindow.Call(overlay, 0)
					arrow, _, _ := procLoadCursorW.Call(0, 32512)
					procSetCursor.Call(arrow)
				}
				continue
			}

			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
}

func (h *MouseHook) handleRawInput(lParam uintptr) {
	if !h.observing.Load() {
		return
	}
	var buf [128]byte
	sz := uint32(len(buf))
	r, _, _ := procGetRawInputData.Call(
		lParam,
		ridInput,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&sz)),
		unsafe.Sizeof(rawInputHeader{}),
	)
	if int32(r) < int32(unsafe.Sizeof(rawInputMouse{})) {
		return
	}
	raw := (*rawInputMouse)(unsafe.Pointer(&buf[0]))
	if raw.Header.DwType != rimTypeMouse || (raw.Mouse.UsFlags&mouseMoveAbsolute) != 0 {
		return
	}
	dx, dy := int(raw.Mouse.LLastX), int(raw.Mouse.LLastY)
	if dx == 0 && dy == 0 {
		return
	}
	capturing := h.capturing.Load()
	cx, cy, ok := GetCursorPos()
	if !ok {
		cx = int(h.lastX.Load())
		cy = int(h.lastY.Load())
	}
	if !capturing {
		if rects := h.getAllowedRects(); len(rects) > 0 {
			if nx, ny, clamped := ClampPointToRects(rects, cx, cy); clamped {
				cx, cy = nx, ny
			}
		}
	}
	h.push(MouseHookEvent{
		Kind:    "move",
		X:       cx,
		Y:       cy,
		DX:      dx,
		DY:      dy,
		Blocked: capturing,
	})
}

func (h *MouseHook) Stop() {
	if tid := h.threadID.Load(); tid != 0 {
		procPostThreadMessageW.Call(uintptr(tid), wmQuit, 0, 0)
		select {
		case <-h.stopped:
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (h *MouseHook) handleHook(wParam uint32, info *msLLHookStruct) bool {
	if !h.observing.Load() {
		return false
	}
	capturing := h.capturing.Load()
	x, y := int(info.Pt.X), int(info.Pt.Y)

	switch wParam {
	case wmMouseMove:
		if capturing {
			if !h.hasRawInput.Load() {
				ax, ay := int(h.anchorX.Load()), int(h.anchorY.Load())
				dx, dy := x-ax, y-ay
				if dx != 0 || dy != 0 {
					h.push(MouseHookEvent{Kind: "move", X: x, Y: y, DX: dx, DY: dy, Blocked: true})
				}
			}
			return true
		}
		if rects := h.getAllowedRects(); len(rects) > 0 {
			if cx, cy, clamped := ClampPointToRects(rects, x, y); clamped {
				curX, curY, okCur := GetCursorPos()
				if !okCur || curX != cx || curY != cy {
					SetCursorPos(cx, cy)
				}
				if !h.hasRawInput.Load() {
					dx, dy := 0, 0
					if h.hasLast.Load() {
						dx = x - int(h.lastX.Load())
						dy = y - int(h.lastY.Load())
					}
					if dx != 0 || dy != 0 {
						h.push(MouseHookEvent{Kind: "move", X: cx, Y: cy, DX: dx, DY: dy, Blocked: false})
					}
				}
				h.lastX.Store(int32(cx))
				h.lastY.Store(int32(cy))
				h.hasLast.Store(true)
				return true
			}
		}
		dx, dy := 0, 0
		if h.hasLast.Swap(true) {
			dx = x - int(h.lastX.Load())
			dy = y - int(h.lastY.Load())
		}
		h.lastX.Store(int32(x))
		h.lastY.Store(int32(y))
		if !h.hasRawInput.Load() && (dx != 0 || dy != 0) {
			h.push(MouseHookEvent{Kind: "move", X: x, Y: y, DX: dx, DY: dy, Blocked: false})
		}
		return false

	case wmLButtonDown, wmLButtonUp:
		if capturing {
			h.push(MouseHookEvent{Kind: "button", Button: 0, Down: wParam == wmLButtonDown, Blocked: true})
			return true
		}
	case wmRButtonDown, wmRButtonUp:
		if capturing {
			h.push(MouseHookEvent{Kind: "button", Button: 1, Down: wParam == wmRButtonDown, Blocked: true})
			return true
		}
	case wmMButtonDown, wmMButtonUp:
		if capturing {
			h.push(MouseHookEvent{Kind: "button", Button: 2, Down: wParam == wmMButtonDown, Blocked: true})
			return true
		}
	case wmXButtonDown, wmXButtonUp:
		if capturing {
			xb := int((info.MouseData >> 16) & 0xFFFF)
			btn := 3
			if xb == xButton2 {
				btn = 4
			}
			h.push(MouseHookEvent{Kind: "button", Button: btn, Down: wParam == wmXButtonDown, Blocked: true})
			return true
		}
	case wmMouseWheel:
		if capturing {
			delta := int(int16((info.MouseData >> 16) & 0xFFFF))
			h.push(MouseHookEvent{Kind: "wheel", Delta: delta, Blocked: true})
			return true
		}
	case wmMouseHWheel:
		if capturing {
			delta := int(int16((info.MouseData >> 16) & 0xFFFF))
			h.push(MouseHookEvent{Kind: "hwheel", Delta: delta, Blocked: true})
			return true
		}
	}
	return false
}

func (h *MouseHook) push(ev MouseHookEvent) {
	select {
	case h.events <- ev:
	default:
		h.overflow.Store(true)
	}
}

func (h *MouseHook) Overflowed() bool { return h.overflow.Swap(false) }
func PhysicalInputHeld() bool {
	for _, key := range []uintptr{1, 2, 4, 5, 6} {
		v, _, _ := procGetAsyncKeyState.Call(key)
		if v&0x8000 != 0 {
			return true
		}
	}
	return false
}

func (h *MouseHook) Capturing() bool { return h.capturing.Load() }
