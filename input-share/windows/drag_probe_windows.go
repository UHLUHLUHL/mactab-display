//go:build windows

package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// A local OLE feasibility probe, not the production cross-machine drag feature.
// It never changes clipboard contents, displays, or input-sharing settings.
var probeOle = syscall.NewLazyDLL("ole32.dll")
var probeShell = syscall.NewLazyDLL("shell32.dll")

type probeGUID struct {
	A    uint32
	B, C uint16
	D    [8]byte
}

var probeIUnknown = probeGUID{0, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
var probeDropTarget = probeGUID{0x00000122, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
var probeDropSource = probeGUID{0x00000121, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
var probeDataObject = probeGUID{0x0000010e, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}

type probeCOM struct {
	table *[7]uintptr
	refs  atomic.Int32
}
type probeFormat struct {
	format uint16
	_      [6]byte
	target uintptr
	aspect uint32
	index  int32
	medium uint32
	_      uint32
}
type probeMedium struct {
	kind            uint32
	_               uint32
	handle, release uintptr
}
type nativeProbeState struct {
	fixtureRoot                      string
	hwnd, check                      uintptr
	paths                            []string
	accepted, escapeInjected, copied bool
	phase                            probeHandoffPhase
	sourceThread                     uintptr
	cancelUntil                      time.Time
	queryCalls, feedbackCalls        uint64
	target, source                   probeCOM
}

type probeGUIThreadInfo struct {
	size, flags                                   uint32
	active, focus, capture, menu, moveSize, caret uintptr
	caretRect                                     rectWin
}

func probeThreadCapture(thread uintptr) (uintptr, bool) {
	info := probeGUIThreadInfo{}
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, _ := user32.NewProc("GetGUIThreadInfo").Call(thread, uintptr(unsafe.Pointer(&info)))
	return info.capture, ok != 0
}

func probeKeyDown(key uintptr) bool {
	down, _, _ := procGetAsyncKeyState.Call(key)
	return down&0x8000 != 0
}

func (s *nativeProbeState) escape(down bool) bool {
	input := makeKeyInput(vkEntry{0x1b, false}, down)
	n, _, _ := procSendInput.Call(1, uintptr(unsafe.Pointer(&input)), unsafe.Sizeof(input))
	if n == 1 {
		s.escapeInjected = down
	}
	return n == 1
}

func (s *nativeProbeState) stopHandoff() {
	user32.NewProc("KillTimer").Call(s.hwnd, 201)
	if s.escapeInjected {
		s.escape(false)
	}
	s.phase = probeIdle
	user32.NewProc("SendMessageW").Call(s.check, 0x00f1, 0, 0)
}

func (s *nativeProbeState) beginHandoff() {
	s.copied = false
	capture, ok := probeThreadCapture(0)
	if !ok || capture == 0 || probeKeyDown(0x1b) {
		probeText(s.hwnd, "G0 r3 B stopped: source mouse capture unavailable or Escape already held")
		s.stopHandoff()
		return
	}
	s.sourceThread, _, _ = user32.NewProc("GetWindowThreadProcessId").Call(capture, 0)
	if s.sourceThread == 0 {
		probeText(s.hwnd, "G0 r3 B stopped: source thread unavailable")
		s.stopHandoff()
		return
	}
	s.phase = probeWaitingForCancel
	s.cancelUntil = time.Now().Add(2 * time.Second)
	timer, _, _ := user32.NewProc("SetTimer").Call(s.hwnd, 201, 16, 0)
	if timer == 0 || !s.escape(true) {
		probeText(s.hwnd, "G0 r3 B stopped: native source cancellation could not be requested")
		s.stopHandoff()
		return
	}
	probeText(s.hwnd, "G0 r3 B: cancelling Explorer source; KEEP mouse button held")
}

func (s *nativeProbeState) pollHandoff() {
	capture, known := probeThreadCapture(s.sourceThread)
	switch s.phase.advance(known && capture == 0, probeKeyDown(1), probeKeyDown(0x1b), time.Now().After(s.cancelUntil)) {
	case probeReleaseEscape:
		if !s.escape(false) {
			probeText(s.hwnd, "G0 r3 B failed: could not release cancellation key")
			s.stopHandoff()
		}
	case probeResume:
		user32.NewProc("KillTimer").Call(s.hwnd, 201)
		user32.NewProc("PostMessageW").Call(s.hwnd, 0x8001, 0, 0)
	case probeButtonReleased:
		probeText(s.hwnd, "G0 r3 B stopped: mouse button released before native resume")
		s.stopHandoff()
	case probeCancelTimeout:
		probeText(s.hwnd, "G0 r3 B failed: Explorer source cancellation was not confirmed")
		s.stopHandoff()
	}
}

func probeCOMCall(object uintptr, index int, args ...uintptr) uintptr {
	table := *(*uintptr)(unsafe.Pointer(object))
	fn := *(*uintptr)(unsafe.Pointer(table + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	params := append([]uintptr{object}, args...)
	n, _, _ := syscall.SyscallN(fn, params...)
	return n
}
func probeText(hwnd uintptr, text string) {
	p, _ := syscall.UTF16PtrFromString(text)
	user32.NewProc("SetWindowTextW").Call(hwnd, uintptr(unsafe.Pointer(p)))
	status, _, _ := user32.NewProc("GetDlgItem").Call(hwnd, 103)
	if status != 0 {
		user32.NewProc("SetWindowTextW").Call(status, uintptr(unsafe.Pointer(p)))
	}
	log.Print(text)
}
func (s *nativeProbeState) capture(object uintptr) bool {
	if s.phase == probeDragging {
		return false // Never re-capture and cancel our own resumed OLE drag.
	}
	format := probeFormat{format: 15, aspect: 1, index: -1, medium: 1}
	var medium probeMedium
	if int32(probeCOMCall(object, 3, uintptr(unsafe.Pointer(&format)), uintptr(unsafe.Pointer(&medium)))) < 0 || medium.kind != 1 {
		return false
	}
	defer probeOle.NewProc("ReleaseStgMedium").Call(uintptr(unsafe.Pointer(&medium)))
	count, _, _ := clipDragQuery.Call(medium.handle, 0xffffffff, 0, 0)
	if count == 0 || count > 256 {
		return false
	}
	paths := make([]string, 0, count)
	for i := uintptr(0); i < count; i++ {
		n, _, _ := clipDragQuery.Call(medium.handle, i, 0, 0)
		if n == 0 || n > 32767 {
			return false
		}
		b := make([]uint16, n+1)
		clipDragQuery.Call(medium.handle, i, uintptr(unsafe.Pointer(&b[0])), n+1)
		path := syscall.UTF16ToString(b)
		fi, err := os.Lstat(path)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || (!fi.IsDir() && !fi.Mode().IsRegular()) {
			return false
		}
		paths = append(paths, path)
	}
	s.paths = paths
	probeText(s.hwnd, fmt.Sprintf("G0-A: captured %d file roots; source image NOT verified", count))
	checked, _, _ := user32.NewProc("SendMessageW").Call(s.check, 0x00f0, 0, 0)
	if checked == 1 && s.phase == probeIdle {
		s.beginHandoff()
	}
	return true
}
func (s *nativeProbeState) resume() {
	if s.phase != probeDragging {
		return
	}
	defer s.stopHandoff()
	if !probeKeyDown(1) || probeKeyDown(0x1b) {
		probeText(s.hwnd, "G0 r3 B stopped: held-button gesture no longer valid")
		return
	}
	capture, known := probeThreadCapture(s.sourceThread)
	if !known || capture != 0 {
		probeText(s.hwnd, "G0 r3 B stopped: Explorer still owns mouse capture")
		return
	}
	user32.NewProc("SetForegroundWindow").Call(s.hwnd)
	foreground, _, _ := user32.NewProc("GetForegroundWindow").Call()
	if foreground != s.hwnd {
		probeText(s.hwnd, "G0 r3 B stopped: Windows refused foreground ownership")
		return
	}
	object, err := probeShellFiles(s.paths)
	if err != nil {
		probeText(s.hwnd, "G0 r3 B failed: "+err.Error())
		return
	}
	defer probeCOMCall(object, 2)
	s.queryCalls, s.feedbackCalls = 0, 0
	probeText(s.hwnd, "G0 r3 B: native drag active; release ONCE in destination (COPY only)")
	var effect uint32
	result, _, _ := probeOle.NewProc("DoDragDrop").Call(object, uintptr(unsafe.Pointer(&s.source)), 1, uintptr(unsafe.Pointer(&effect)))
	s.copied = uint32(result) == 0x40100 && effect&1 != 0
	probeText(s.hwnd, fmt.Sprintf("G0 r3 B ended: copy=%v hr=0x%x Q=%d F=%d; cross-OS NOT verified", effect&1 != 0, uint32(result), s.queryCalls, s.feedbackCalls))
}

// Use the Shell's real selected-item data object, rather than an empty Shell
// object with a manually patched file list. Explorer supplies these formats.
func probeShellFiles(paths []string) (uintptr, error) {
	if len(paths) == 0 {
		return 0, fmt.Errorf("empty selection")
	}
	parent := filepath.Dir(paths[0])
	parse := func(path string) (uintptr, error) {
		wide, err := syscall.UTF16PtrFromString(path)
		if err != nil {
			return 0, fmt.Errorf("invalid selected path")
		}
		var pidl uintptr
		hr, _, _ := probeShell.NewProc("SHParseDisplayName").Call(uintptr(unsafe.Pointer(wide)), 0, uintptr(unsafe.Pointer(&pidl)), 0, 0)
		if int32(hr) < 0 || pidl == 0 {
			return 0, fmt.Errorf("Shell item parse hr=0x%x", uint32(hr))
		}
		return pidl, nil
	}
	folder, err := parse(parent)
	if err != nil {
		return 0, err
	}
	defer probeOle.NewProc("CoTaskMemFree").Call(folder)
	children := make([]uintptr, 0, len(paths))
	for _, path := range paths {
		if filepath.Dir(path) != parent {
			return 0, fmt.Errorf("local probe requires one Explorer folder")
		}
		pidl, err := parse(path)
		if err != nil {
			return 0, err
		}
		defer probeOle.NewProc("CoTaskMemFree").Call(pidl)
		child, _, _ := probeShell.NewProc("ILFindLastID").Call(pidl)
		if child == 0 {
			return 0, fmt.Errorf("Shell child item unavailable")
		}
		children = append(children, child)
	}
	var object uintptr
	hr, _, _ := probeShell.NewProc("SHCreateDataObject").Call(folder, uintptr(len(children)), uintptr(unsafe.Pointer(&children[0])), 0,
		uintptr(unsafe.Pointer(&probeDataObject)), uintptr(unsafe.Pointer(&object)))
	if int32(hr) < 0 || object == 0 {
		return 0, fmt.Errorf("Shell data object hr=0x%x", uint32(hr))
	}
	format := probeFormat{format: 15, aspect: 1, index: -1, medium: 1}
	if hr := probeCOMCall(object, 5, uintptr(unsafe.Pointer(&format))); int32(hr) < 0 {
		probeCOMCall(object, 2)
		return 0, fmt.Errorf("Shell file format hr=0x%x", uint32(hr))
	}
	return object, nil
}
func runNativeDragProbe(fixtureRoot string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	InitPlatform()
	result, _, _ := probeOle.NewProc("OleInitialize").Call(0)
	if int32(result) < 0 {
		return fmt.Errorf("OleInitialize HRESULT 0x%x", result)
	}
	defer probeOle.NewProc("OleUninitialize").Call()
	if fixtureRoot == "" {
		var err error
		fixtureRoot, err = os.MkdirTemp("", "MacTab-G0-")
		if err != nil {
			return fmt.Errorf("fixture directory unavailable")
		}
	}
	for _, name := range []string{"source", "destination"} {
		if err := os.MkdirAll(filepath.Join(fixtureRoot, name), 0700); err != nil {
			return fmt.Errorf("fixture directory unavailable")
		}
	}
	file, err := os.OpenFile(filepath.Join(fixtureRoot, "source", "input-share-g0.txt"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		_, _ = file.WriteString("Input Share G0 fixture\r\n")
		file.Close()
	} else if !os.IsExist(err) {
		return fmt.Errorf("fixture file unavailable")
	}
	s := &nativeProbeState{fixtureRoot: fixtureRoot}
	defer s.stopHandoff()
	query := func(iid probeGUID, object *probeCOM) uintptr {
		return syscall.NewCallback(func(this, riid, out uintptr) uintptr {
			if riid == 0 || out == 0 {
				return 0x80004003
			}
			requested := *(*probeGUID)(unsafe.Pointer(riid))
			if requested != probeIUnknown && requested != iid {
				*(*uintptr)(unsafe.Pointer(out)) = 0
				return 0x80004002
			}
			object.refs.Add(1)
			*(*uintptr)(unsafe.Pointer(out)) = this
			return 0
		})
	}
	add := syscall.NewCallback(func(this uintptr) uintptr { return uintptr((*probeCOM)(unsafe.Pointer(this)).refs.Add(1)) })
	release := syscall.NewCallback(func(this uintptr) uintptr { return uintptr((*probeCOM)(unsafe.Pointer(this)).refs.Add(-1)) })
	s.target.refs.Store(1)
	s.source.refs.Store(1)
	s.target.table = &[7]uintptr{query(probeDropTarget, &s.target), add, release,
		syscall.NewCallback(func(this, object, keys, point, effect uintptr) uintptr {
			if effect == 0 {
				return 0x80004003
			}
			s.accepted = *(*uint32)(unsafe.Pointer(effect))&1 != 0 && s.capture(object)
			if s.accepted {
				*(*uint32)(unsafe.Pointer(effect)) = 1
			} else {
				*(*uint32)(unsafe.Pointer(effect)) = 0
			}
			return 0
		}),
		syscall.NewCallback(func(this, keys, point, effect uintptr) uintptr {
			if effect != 0 {
				if s.accepted {
					*(*uint32)(unsafe.Pointer(effect)) = 1
				} else {
					*(*uint32)(unsafe.Pointer(effect)) = 0
				}
			}
			return 0
		}),
		syscall.NewCallback(func(this uintptr) uintptr {
			s.accepted = false
			return 0
		}),
		syscall.NewCallback(func(this, object, keys, point, effect uintptr) uintptr {
			if effect != 0 {
				*(*uint32)(unsafe.Pointer(effect)) = 0
			}
			return 0
		}),
	}
	s.source.table = &[7]uintptr{query(probeDropSource, &s.source), add, release,
		syscall.NewCallback(func(this, escape, keys uintptr) uintptr {
			s.queryCalls++
			if escape != 0 {
				return 0x40101
			}
			if !probeKeyDown(1) {
				return 0x40100
			}
			return 0
		}),
		syscall.NewCallback(func(this, effect uintptr) uintptr { s.feedbackCalls++; return 0x40102 }), 0, 0,
	}
	class, _ := syscall.UTF16PtrFromString("MacTabNativeDragProbe")
	callback := syscall.NewCallback(func(hwnd uintptr, message uint32, w, l uintptr) uintptr {
		switch message {
		case 0x0010:
			s.stopHandoff()
			procDestroyWindow.Call(hwnd)
			return 0
		case 0x0002:
			user32.NewProc("PostQuitMessage").Call(0)
			return 0
		case 0x0111:
			if w&0xffff == 102 {
				s.openFixtures()
				procSetWindowPos.Call(hwnd, ^uintptr(0), 0, 0, 0, 0, 0x43)
			} else if w&0xffff == 104 {
				s.verifyFixtures()
			}
			return 0
		case 0x0113:
			if w == 201 {
				s.pollHandoff()
			}
			return 0
		case 0x8001:
			s.resume()
			return 0
		}
		n, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), w, l)
		return n
	})
	module, _, _ := procGetModuleHandleW.Call(0)
	wc := wndClassExW{CbSize: uint32(unsafe.Sizeof(wndClassExW{})), LpfnWndProc: callback, HInstance: module, LpszClassName: uintptr(unsafe.Pointer(class)), HbrBackground: 6}
	if n, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); n == 0 {
		return fmt.Errorf("RegisterClassExW failed")
	}
	title, _ := syscall.UTF16PtrFromString("Input Share G0 - drag small Explorer files here")
	cx, cy, _ := GetCursorPos()
	x, y := probeWindowPosition(GetVirtualScreen(), GetMonitors(), cx, cy)
	log.Printf("G0 monitor placement: x=%d y=%d", x, y)
	s.hwnd, _, _ = procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), 0x00cf0000|0x10000000, uintptr(x), uintptr(y), probeWindowWidth, probeWindowHeight, 0, 0, module, 0)
	if s.hwnd == 0 {
		return fmt.Errorf("CreateWindowExW failed")
	}
	buttonClass, _ := syscall.UTF16PtrFromString("BUTTON")
	staticClass, _ := syscall.UTF16PtrFromString("STATIC")
	createLabel := func(text string, style, top, height, id uintptr) uintptr {
		label, _ := syscall.UTF16PtrFromString(text)
		hwnd, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(staticClass)), uintptr(unsafe.Pointer(label)), style, 20, top, 650, height, s.hwnd, id, module, 0)
		return hwnd
	}
	createLabel("G0 r3 · Windows 내부 드래그 검사\r\nsource의 파일을 아래 상자로 가져오세요.", 0x50000000, 10, 45, 0)
	dropArea := createLabel("▼ 여기에 파일을 끌어오세요 ▼\r\n\r\n이어받기 검사: 버튼을 누른 채 이 상자를 거쳐 destination으로 이동", 0x50001001, 65, 100, 0)
	label, _ := syscall.UTF16PtrFromString("버튼을 누른 채 드래그 이어받기 검사 (복사만)")
	s.check, _, _ = procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(buttonClass)), uintptr(unsafe.Pointer(label)), 0x50000003, 20, 180, 650, 35, s.hwnd, 101, module, 0)
	openLabel, _ := syscall.UTF16PtrFromString("이 검증의 source / destination 폴더 열기")
	procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(buttonClass)), uintptr(unsafe.Pointer(openLabel)), 0x50000000, 20, 225, 410, 35, s.hwnd, 102, module, 0)
	verifyLabel, _ := syscall.UTF16PtrFromString("복사 결과 확인")
	procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(buttonClass)), uintptr(unsafe.Pointer(verifyLabel)), 0x50000000, 450, 225, 220, 35, s.hwnd, 104, module, 0)
	createLabel("", 0x50000000, 275, 70, 103)
	createLabel("로컬 검사만 수행합니다. Mac↔Windows 인계·드래그 이미지 검증은 별도입니다.", 0x50000000, 350, 35, 0)
	result, _, _ = probeOle.NewProc("RegisterDragDrop").Call(s.hwnd, uintptr(unsafe.Pointer(&s.target)))
	if int32(result) < 0 {
		procDestroyWindow.Call(s.hwnd)
		return fmt.Errorf("RegisterDragDrop HRESULT 0x%x", result)
	}
	defer probeOle.NewProc("RevokeDragDrop").Call(s.hwnd)
	if dropArea == 0 {
		return fmt.Errorf("drop area creation failed")
	}
	result, _, _ = probeOle.NewProc("RegisterDragDrop").Call(dropArea, uintptr(unsafe.Pointer(&s.target)))
	if int32(result) < 0 {
		return fmt.Errorf("drop area RegisterDragDrop HRESULT 0x%x", result)
	}
	defer probeOle.NewProc("RevokeDragDrop").Call(dropArea)
	probeText(s.hwnd, "G0 r3: ready; no clipboard/network/display changes")
	procShowWindow.Call(s.hwnd, 5)
	procSetWindowPos.Call(s.hwnd, ^uintptr(0), uintptr(x), uintptr(y), probeWindowWidth, probeWindowHeight, 0x40)
	user32.NewProc("SetForegroundWindow").Call(s.hwnd)
	s.openFixtures()
	var message msg
	for {
		n, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(n) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&message)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&message)))
	}
	runtime.KeepAlive(s)
	return nil
}

func (s *nativeProbeState) openFixtures() {
	for _, name := range []string{"source", "destination"} {
		_ = exec.Command("explorer.exe", filepath.Join(s.fixtureRoot, name)).Start()
	}
}

func (s *nativeProbeState) verifyFixtures() {
	matches := func(folder string) bool {
		path := filepath.Join(s.fixtureRoot, folder, "input-share-g0.txt")
		info, err := os.Stat(path)
		if err != nil || info.Size() != int64(len("Input Share G0 fixture\r\n")) {
			return false
		}
		data, err := os.ReadFile(path)
		return err == nil && string(data) == "Input Share G0 fixture\r\n"
	}
	original, copyVerified := matches("source"), matches("destination")
	probeText(s.hwnd, fmt.Sprintf("G0 r3 local: nativeCopy=%v original=%v destination=%v; cross-OS/image NOT verified", s.copied, original, copyVerified))
}
