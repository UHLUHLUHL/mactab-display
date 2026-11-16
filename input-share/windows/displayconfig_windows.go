//go:build windows

package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Win32 CCD layouts: PATH_INFO=72, MODE_INFO=64. Snapshot bytes preserve every
// driver mode field, including refresh rates; only active flags/origins change.
type ccdSource struct {
	Adapter          [2]uint32
	ID, Mode, Status uint32
}
type ccdTarget struct {
	Adapter                                 [2]uint32
	ID, Mode, Technology, Rotation, Scaling uint32
	Refresh                                 [2]uint32
	Scanline, Available, Status             uint32
}
type ccdPath struct {
	Source ccdSource
	Target ccdTarget
	Flags  uint32
}
type ccdMode struct {
	Kind, ID uint32
	Adapter  [2]uint32
	Data     [48]byte
}
type ccdSnapshot struct {
	Paths      []ccdPath
	Modes      []ccdMode
	SharedPath string
}
type windowsDisplays struct{}

var (
	procGetDisplayConfigBufferSizes = user32.NewProc("GetDisplayConfigBufferSizes")
	procQueryDisplayConfig          = user32.NewProc("QueryDisplayConfig")
	procSetDisplayConfig            = user32.NewProc("SetDisplayConfig")
	procDisplayConfigGetDeviceInfo  = user32.NewProc("DisplayConfigGetDeviceInfo")
	dxva2                           = syscall.NewLazyDLL("Dxva2.dll")
	procGetPhysicalMonitors         = dxva2.NewProc("GetPhysicalMonitorsFromHMONITOR")
	procGetPhysicalMonitorCount     = dxva2.NewProc("GetNumberOfPhysicalMonitorsFromHMONITOR")
	procDestroyPhysicalMonitors     = dxva2.NewProc("DestroyPhysicalMonitors")
	procGetVCP                      = dxva2.NewProc("GetVCPFeatureAndVCPFeatureReply")
	procSetVCP                      = dxva2.NewProc("SetVCPFeature")
	gdi32                           = syscall.NewLazyDLL("gdi32.dll")
	procCreateDC                    = gdi32.NewProc("CreateDCW")
	procDeleteDC                    = gdi32.NewProc("DeleteDC")
	procGetDeviceCaps               = gdi32.NewProc("GetDeviceCaps")
)

func monitorMillimetres(device string) (int, int) {
	driver, _ := syscall.UTF16PtrFromString("DISPLAY")
	name, _ := syscall.UTF16PtrFromString(device)
	dc, _, _ := procCreateDC.Call(uintptr(unsafe.Pointer(driver)), uintptr(unsafe.Pointer(name)), 0, 0)
	if dc == 0 {
		return 0, 0
	}
	defer procDeleteDC.Call(dc)
	w, _, _ := procGetDeviceCaps.Call(dc, 4)
	h, _, _ := procGetDeviceCaps.Call(dc, 6)
	if w < 100 || w > 3000 || h < 50 || h > 2000 {
		return 0, 0
	}
	return int(w), int(h)
}
func newDisplayBackend() displayBackend { return windowsDisplays{} }
func queryCCD() (ccdSnapshot, error) {
	if unsafe.Sizeof(ccdPath{}) != 72 || unsafe.Sizeof(ccdMode{}) != 64 {
		return ccdSnapshot{}, errors.New("잘못된 Windows 화면 API 구조체 크기")
	}
	for attempt := 0; attempt < 3; attempt++ {
		var np, nm uint32
		code, _, _ := procGetDisplayConfigBufferSizes.Call(2, uintptr(unsafe.Pointer(&np)), uintptr(unsafe.Pointer(&nm)))
		if code != 0 {
			return ccdSnapshot{}, fmt.Errorf("화면 구성 크기 조회 실패: %d", code)
		}
		if np == 0 || np > 128 || nm == 0 || nm > 512 {
			return ccdSnapshot{}, errors.New("활성 화면 구성을 읽을 수 없습니다")
		}
		s := ccdSnapshot{Paths: make([]ccdPath, np), Modes: make([]ccdMode, nm)}
		code, _, _ = procQueryDisplayConfig.Call(2, uintptr(unsafe.Pointer(&np)), uintptr(unsafe.Pointer(&s.Paths[0])), uintptr(unsafe.Pointer(&nm)), uintptr(unsafe.Pointer(&s.Modes[0])), 0)
		if code == 122 {
			continue
		}
		if code != 0 {
			return ccdSnapshot{}, fmt.Errorf("화면 구성 조회 실패: %d", code)
		}
		s.Paths = s.Paths[:np]
		s.Modes = s.Modes[:nm]
		return s, nil
	}
	return ccdSnapshot{}, errors.New("화면 구성이 변경 중입니다")
}
func ccdNames(p ccdPath) (source, model, path string) {
	var src [84]byte
	binary.LittleEndian.PutUint32(src[0:], 1)
	binary.LittleEndian.PutUint32(src[4:], 84)
	binary.LittleEndian.PutUint32(src[8:], p.Source.Adapter[0])
	binary.LittleEndian.PutUint32(src[12:], p.Source.Adapter[1])
	binary.LittleEndian.PutUint32(src[16:], p.Source.ID)
	if code, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&src[0]))); code == 0 {
		source = wideBytes(src[20:])
	}
	var target [420]byte
	binary.LittleEndian.PutUint32(target[0:], 2)
	binary.LittleEndian.PutUint32(target[4:], 420)
	binary.LittleEndian.PutUint32(target[8:], p.Target.Adapter[0])
	binary.LittleEndian.PutUint32(target[12:], p.Target.Adapter[1])
	binary.LittleEndian.PutUint32(target[16:], p.Target.ID)
	if code, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&target[0]))); code == 0 {
		model = wideBytes(target[36:164])
		path = wideBytes(target[164:])
	}
	return
}
func wideBytes(data []byte) string {
	s := make([]uint16, len(data)/2)
	for i := range s {
		s[i] = binary.LittleEndian.Uint16(data[i*2:])
	}
	return syscall.UTF16ToString(s)
}
func applyCCD(s ccdSnapshot) error {
	if len(s.Paths) == 0 || len(s.Modes) == 0 {
		return errors.New("복원할 화면 구성이 없습니다")
	}
	args := []uintptr{uintptr(len(s.Paths)), uintptr(unsafe.Pointer(&s.Paths[0])), uintptr(len(s.Modes)), uintptr(unsafe.Pointer(&s.Modes[0])), 0}
	args[4] = 0x40 | 0x20 | 0x400 // VALIDATE | USE_SUPPLIED | ALLOW_CHANGES
	if code, _, _ := procSetDisplayConfig.Call(args...); code != 0 {
		return fmt.Errorf("화면 구성 검증 실패: %d", code)
	}
	args[4] = 0x80 | 0x20 | 0x400 // APPLY; deliberately not SAVE_TO_DATABASE.
	if code, _, _ := procSetDisplayConfig.Call(args...); code != 0 {
		return fmt.Errorf("화면 구성 적용 실패: %d", code)
	}
	return nil
}
func (windowsDisplays) snapshot() ([]byte, error) {
	s, err := queryCCD()
	if err != nil {
		return nil, err
	}
	return json.Marshal(s)
}
func (windowsDisplays) split(shared string) error {
	s, err := queryCCD()
	if err != nil {
		return err
	}
	found := sharedPathIndex(s, shared)
	if found < 0 {
		return errors.New("공유할 Alienware 화면을 찾을 수 없습니다")
	}
	if len(s.Paths) < 2 {
		return errors.New("LG 화면이 활성화되어 있어야 Alienware를 분리할 수 있습니다")
	}
	s.Paths[found].Flags &^= 1
	var remaining []int
	for i, p := range s.Paths {
		if p.Flags&1 != 0 {
			remaining = append(remaining, i)
		}
	}
	if len(remaining) == 0 {
		return errors.New("Windows 화면을 모두 끌 수 없습니다")
	}
	// Keep the remaining desktop's relative positions, moving its first display to the origin.
	first := s.Paths[remaining[0]].Source.Mode
	if int(first) >= len(s.Modes) {
		return errors.New("주화면 모드가 올바르지 않습니다")
	}
	x := int32(binary.LittleEndian.Uint32(s.Modes[first].Data[12:]))
	y := int32(binary.LittleEndian.Uint32(s.Modes[first].Data[16:]))
	for _, i := range remaining {
		index := s.Paths[i].Source.Mode
		if int(index) >= len(s.Modes) {
			return errors.New("화면 모드가 올바르지 않습니다")
		}
		mode := &s.Modes[index]
		px := int32(binary.LittleEndian.Uint32(mode.Data[12:])) - x
		py := int32(binary.LittleEndian.Uint32(mode.Data[16:])) - y
		binary.LittleEndian.PutUint32(mode.Data[12:], uint32(px))
		binary.LittleEndian.PutUint32(mode.Data[16:], uint32(py))
	}
	if err = applyCCD(s); err != nil {
		return err
	}
	// SetDisplayConfig can report success while the path stays active; confirm.
	if after, err := queryCCD(); err == nil && sharedPathIndex(after, shared) >= 0 {
		return errors.New("Windows가 Dell 화면을 끄지 않았습니다. Windows 디스플레이 설정에서 Dell을 '이 디스플레이 연결 끊기'로 바꾼 뒤 다시 시도하세요")
	}
	return nil
}

// sharedPathIndex finds the shared monitor among the active CCD paths.
func sharedPathIndex(s ccdSnapshot, shared string) int {
	for i, p := range s.Paths {
		if p.Flags&1 == 0 {
			continue
		}
		source, model, path := ccdNames(p)
		if shared == path || shared == source || (shared == "AW2525HM" && strings.Contains(model, "AW2525HM")) {
			return i
		}
	}
	return -1
}
func (windowsDisplays) active(shared string) (bool, error) {
	s, err := queryCCD()
	if err != nil {
		return false, err
	}
	return sharedPathIndex(s, shared) >= 0, nil
}
func (windowsDisplays) restore(data []byte) error {
	var saved ccdSnapshot
	if err := json.Unmarshal(data, &saved); err != nil {
		return err
	}
	// Validate against the current driver before using any saved paths after a restart.
	return applyCCD(saved)
}

type physicalMonitor struct {
	Handle      uintptr
	Description [128]uint16
}

func physicalFor(shared string, action func(uintptr) error) error {
	topology, err := queryCCD()
	if err != nil {
		return err
	}
	device := ""
	for _, p := range topology.Paths {
		src, model, path := ccdNames(p)
		if shared == path || shared == src || (shared == "" && strings.Contains(model, "AW2525HM")) || shared == "AW2525HM" && strings.Contains(model, "AW2525HM") {
			device = src
			break
		}
	}
	if device == "" {
		return errors.New("공유 모니터의 DDC/CI 경로를 찾을 수 없습니다")
	}
	var chosen uintptr
	enumerateMonitors(func(h uintptr) bool {
		var info monitorInfoExW
		info.CbSize = uint32(unsafe.Sizeof(info))
		ok, _, _ := procGetMonitorInfoW.Call(h, uintptr(unsafe.Pointer(&info)))
		if ok != 0 && syscall.UTF16ToString(info.SzDevice[:]) == device {
			chosen = h
			return false
		}
		return true
	})
	if chosen == 0 {
		return errors.New("공유 모니터가 현재 Windows에서 활성화되지 않았습니다")
	}
	var count uint32
	ok, _, _ := procGetPhysicalMonitorCount.Call(chosen, uintptr(unsafe.Pointer(&count)))
	if ok == 0 || count == 0 || count > 16 {
		return errors.New("DDC/CI 모니터 조회 실패")
	}
	monitors := make([]physicalMonitor, count)
	ok, _, _ = procGetPhysicalMonitors.Call(chosen, uintptr(count), uintptr(unsafe.Pointer(&monitors[0])))
	if ok == 0 {
		return errors.New("DDC/CI 핸들을 열 수 없습니다")
	}
	defer procDestroyPhysicalMonitors.Call(uintptr(count), uintptr(unsafe.Pointer(&monitors[0])))
	return action(monitors[0].Handle)
}
func (windowsDisplays) input(shared string) (uint32, error) {
	var value uint32
	err := physicalFor(shared, func(h uintptr) error {
		var kind, max uint32
		ok, _, _ := procGetVCP.Call(h, 0x60, uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&value)), uintptr(unsafe.Pointer(&max)))
		if ok == 0 {
			return errors.New("입력 소스 조회를 지원하지 않습니다. 모드를 직접 선택하세요")
		}
		return nil
	})
	return value, err
}
func (windowsDisplays) setInput(shared string, value uint32) error {
	if value != 0x0f && value != 0x11 && value != 0x12 {
		return errors.New("DP, HDMI 1, HDMI 2 입력만 사용할 수 있습니다")
	}
	return physicalFor(shared, func(h uintptr) error {
		ok, _, _ := procSetVCP.Call(h, 0x60, uintptr(value))
		if ok == 0 {
			return errors.New("입력 자동 전환 실패: DDC/CI를 확인하거나 자동 전환을 끄세요")
		}
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		poll := time.NewTicker(100 * time.Millisecond)
		defer poll.Stop()
		for {
			var kind, current, max uint32
			confirmed, _, _ := procGetVCP.Call(h, 0x60, uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&current)), uintptr(unsafe.Pointer(&max)))
			if confirmed != 0 && current == value {
				return nil
			}
			select {
			case <-deadline.C:
				return errors.New("입력 전환 결과를 확인하지 못했습니다. 자동 전환을 끄고 모니터에서 입력을 직접 선택하세요")
			case <-poll.C:
			}
		}
	})
}
