//go:build windows

package main

import (
	"log"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	inputKeyboard        = 1
	keyEventfExtendedKey = 0x0001
	keyEventfKeyUp       = 0x0002
	mapvkVkToVsc         = 0

	whKeyboardLL  = 13
	llkhfExtended = 0x01
	llkhfInjected = 0x10

	wmKeyDown    = 0x0100
	wmKeyUp      = 0x0101
	wmSysKeyDown = 0x0104
	wmSysKeyUp   = 0x0105
)

type keyboardInput struct {
	Type        uint32
	_           uint32 // alignment padding for 64-bit INPUT union
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	_           uint32
	DwExtraInfo uintptr
	_           [8]byte // union padding to 40 bytes (sizeof INPUT on amd64)
}

var _ [40]byte = [unsafe.Sizeof(keyboardInput{})]byte{}

var procMapVirtualKeyW = user32.NewProc("MapVirtualKeyW")

type vkEntry struct {
	vk       uint16
	extended bool
}

var hidToVK = map[byte]vkEntry{
	// Letters A-Z (0x04..0x1D)
	0x04: {0x41, false}, 0x05: {0x42, false}, 0x06: {0x43, false}, 0x07: {0x44, false},
	0x08: {0x45, false}, 0x09: {0x46, false}, 0x0A: {0x47, false}, 0x0B: {0x48, false},
	0x0C: {0x49, false}, 0x0D: {0x4A, false}, 0x0E: {0x4B, false}, 0x0F: {0x4C, false},
	0x10: {0x4D, false}, 0x11: {0x4E, false}, 0x12: {0x4F, false}, 0x13: {0x50, false},
	0x14: {0x51, false}, 0x15: {0x52, false}, 0x16: {0x53, false}, 0x17: {0x54, false},
	0x18: {0x55, false}, 0x19: {0x56, false}, 0x1A: {0x57, false}, 0x1B: {0x58, false},
	0x1C: {0x59, false}, 0x1D: {0x5A, false},

	// Numbers 1-0 (0x1E..0x27)
	0x1E: {0x31, false}, 0x1F: {0x32, false}, 0x20: {0x33, false}, 0x21: {0x34, false},
	0x22: {0x35, false}, 0x23: {0x36, false}, 0x24: {0x37, false}, 0x25: {0x38, false},
	0x26: {0x39, false}, 0x27: {0x30, false},

	// Control / Punctuation
	0x28: {0x0D, false}, // Enter
	0x29: {0x1B, false}, // Escape
	0x2A: {0x08, false}, // Backspace
	0x2B: {0x09, false}, // Tab
	0x2C: {0x20, false}, // Space
	0x2D: {0xBD, false}, // - _ (VK_OEM_MINUS)
	0x2E: {0xBB, false}, // = + (VK_OEM_PLUS)
	0x2F: {0xDB, false}, // [ { (VK_OEM_4)
	0x30: {0xDD, false}, // ] } (VK_OEM_6)
	0x31: {0xDC, false}, // \ | (VK_OEM_5)
	0x33: {0xBA, false}, // ; : (VK_OEM_1)
	0x34: {0xDE, false}, // ' " (VK_OEM_7)
	0x35: {0xC0, false}, // ` ~ (VK_OEM_3)
	0x36: {0xBC, false}, // , < (VK_OEM_COMMA)
	0x37: {0xBE, false}, // . > (VK_OEM_PERIOD)
	0x38: {0xBF, false}, // / ? (VK_OEM_2)
	0x39: {0x14, false}, // Caps Lock

	// Function keys F1-F12
	0x3A: {0x70, false}, 0x3B: {0x71, false}, 0x3C: {0x72, false}, 0x3D: {0x73, false},
	0x3E: {0x74, false}, 0x3F: {0x75, false}, 0x40: {0x76, false}, 0x41: {0x77, false},
	0x42: {0x78, false}, 0x43: {0x79, false}, 0x44: {0x7A, false}, 0x45: {0x7B, false},

	// Navigation / Editing
	0x46: {0x2C, true},  // Print Screen
	0x47: {0x91, false}, // Scroll Lock
	0x48: {0x13, false}, // Pause
	0x49: {0x2D, true},  // Insert
	0x4A: {0x24, true},  // Home
	0x4B: {0x21, true},  // Page Up
	0x4C: {0x2E, true},  // Delete
	0x4D: {0x23, true},  // End
	0x4E: {0x22, true},  // Page Down
	0x4F: {0x27, true},  // Right Arrow
	0x50: {0x25, true},  // Left Arrow
	0x51: {0x28, true},  // Down Arrow
	0x52: {0x26, true},  // Up Arrow

	// Numpad
	0x53: {0x90, true},  // Num Lock
	0x54: {0x6F, true},  // Numpad /
	0x55: {0x6A, false}, // Numpad *
	0x56: {0x6D, false}, // Numpad -
	0x57: {0x6B, false}, // Numpad +
	0x58: {0x0D, true},  // Numpad Enter
	0x59: {0x61, false}, 0x5A: {0x62, false}, 0x5B: {0x63, false},
	0x5C: {0x64, false}, 0x5D: {0x65, false}, 0x5E: {0x66, false},
	0x5F: {0x67, false}, 0x60: {0x68, false}, 0x61: {0x69, false},
	0x62: {0x60, false}, 0x63: {0x6E, false},

	// F13-F16 & Korean IME keys
	0x68: {0x7C, false}, 0x69: {0x7D, false}, 0x6A: {0x7E, false}, 0x6B: {0x7F, false},
	0x90: {0x15, false}, // LANG1 -> VK_HANGUL (한/영)
	0x91: {0x19, false}, // LANG2 -> VK_HANJA (한자)
}

var modBitToVK = [8]vkEntry{
	0: {0xA2, false}, // bit 0: Left Ctrl (VK_LCONTROL)
	1: {0xA0, false}, // bit 1: Left Shift (VK_LSHIFT)
	2: {0xA4, false}, // bit 2: Left Alt (VK_LMENU)
	3: {0x5B, true},  // bit 3: Left Win (VK_LWIN)
	4: {0xA3, true},  // bit 4: Right Ctrl
	5: {0xA1, false}, // bit 5: Right Shift
	6: {0xA5, true},  // bit 6: Right Alt
	7: {0x5C, true},  // bit 7: Right Win
}

func makeKeyInput(entry vkEntry, down bool) keyboardInput {
	scan, _, _ := procMapVirtualKeyW.Call(uintptr(entry.vk), mapvkVkToVsc)
	var flags uint32
	if entry.extended {
		flags |= keyEventfExtendedKey
	}
	if !down {
		flags |= keyEventfKeyUp
	}
	return keyboardInput{
		Type:    inputKeyboard,
		WVk:     entry.vk,
		WScan:   uint16(scan),
		DwFlags: flags,
	}
}

func InjectKeyboardReport(prev, next [8]byte) {
	var inputs []keyboardInput

	// 1. Modifier transitions
	prevMod, nextMod := prev[0], next[0]
	for bit := 0; bit < 8; bit++ {
		mask := byte(1 << bit)
		was := prevMod&mask != 0
		now := nextMod&mask != 0
		if was == now {
			continue
		}
		if modBitToVK[bit].vk != 0 {
			inputs = append(inputs, makeKeyInput(modBitToVK[bit], now))
		}
	}

	// 2. Released keys (in prev[2..7] but not in next[2..7])
	for i := 2; i < 8; i++ {
		code := prev[i]
		if code <= 1 {
			continue
		}
		if !containsKey(next[2:], code) {
			if entry, ok := hidToVK[code]; ok {
				inputs = append(inputs, makeKeyInput(entry, false))
			}
		}
	}

	// 3. Newly pressed keys (in next[2..7] but not in prev[2..7])
	for i := 2; i < 8; i++ {
		code := next[i]
		if code <= 1 {
			continue
		}
		if !containsKey(prev[2:], code) {
			if entry, ok := hidToVK[code]; ok {
				inputs = append(inputs, makeKeyInput(entry, true))
			}
		}
	}

	if len(inputs) > 0 {
		sent, _, err := procSendInput.Call(
			uintptr(len(inputs)),
			uintptr(unsafe.Pointer(&inputs[0])),
			unsafe.Sizeof(inputs[0]),
		)
		if int(sent) != len(inputs) {
			logKeyboardInjectFailure(int(sent), len(inputs), err)
		}
	}
}

var lastKeyboardInjectLog atomic.Int64

// logKeyboardInjectFailure records why Mac keystrokes did not reach Windows.
// SendInput is blocked silently by UIPI when the focused window runs as
// administrator (error 5) and by the secure desktop (lock screen, UAC).
// Key codes are never logged. At most one line every 10 seconds.
func logKeyboardInjectFailure(sent, want int, err error) {
	now := time.Now().UnixNano()
	last := lastKeyboardInjectLog.Load()
	if now-last < int64(10*time.Second) || !lastKeyboardInjectLog.CompareAndSwap(last, now) {
		return
	}
	log.Printf("keyboard inject: SendInput delivered %d/%d events (%v); the focused Windows app may run as administrator", sent, want, err)
}

func containsKey(slice []byte, target byte) bool {
	for _, b := range slice {
		if b == target {
			return true
		}
	}
	return false
}

var (
	vkToHID       = map[vkEntry]byte{}
	vkToHIDAnyExt = map[uint16]byte{}
)

func init() {
	for hid, entry := range hidToVK {
		vkToHID[entry] = hid
		if _, exists := vkToHIDAnyExt[entry.vk]; !exists || !entry.extended {
			vkToHIDAnyExt[entry.vk] = hid
		}
	}
	// Fallback non-numpad extended/non-extended aliases
	vkToHIDAnyExt[0x2D] = 0x49 // Insert
	vkToHIDAnyExt[0x24] = 0x4A // Home
	vkToHIDAnyExt[0x21] = 0x4B // Page Up
	vkToHIDAnyExt[0x2E] = 0x4C // Delete
	vkToHIDAnyExt[0x23] = 0x4D // End
	vkToHIDAnyExt[0x22] = 0x4E // Page Down
	vkToHIDAnyExt[0x27] = 0x4F // Right
	vkToHIDAnyExt[0x25] = 0x50 // Left
	vkToHIDAnyExt[0x28] = 0x51 // Down
	vkToHIDAnyExt[0x26] = 0x52 // Up
	vkToHIDAnyExt[0x6C] = 0x58 // Separator -> Keypad Enter
}

func vkToModBit(vk uint16, ext bool) (uint8, bool) {
	switch vk {
	case 0xA2: // VK_LCONTROL
		return 0, true
	case 0x11: // generic VK_CONTROL
		if ext {
			return 4, true
		}
		return 0, true
	case 0xA0, 0x10: // VK_LSHIFT / generic VK_SHIFT
		return 1, true
	case 0xA4: // VK_LMENU
		return 2, true
	case 0x12: // generic VK_MENU
		if ext {
			return 6, true
		}
		return 2, true
	case 0x5B: // VK_LWIN
		return 3, true
	case 0xA3: // VK_RCONTROL
		return 4, true
	case 0xA1: // VK_RSHIFT
		return 5, true
	case 0xA5: // VK_RMENU
		return 6, true
	case 0x5C: // VK_RWIN
		return 7, true
	}
	return 0, false
}

func lookupHIDForVK(vk uint16, ext bool) (byte, bool) {
	if hid, ok := vkToHID[vkEntry{vk: vk, extended: ext}]; ok {
		return hid, true
	}
	hid, ok := vkToHIDAnyExt[vk]
	return hid, ok
}

type kbdLLHookStruct struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type KeyboardHookEvent struct {
	Report          [8]byte
	EmergencyReturn bool
	RepeatUsage     byte
}

// KeyboardHook captures WH_KEYBOARD_LL on Windows when forwarding input to Mac.
type KeyboardHook struct {
	available        atomic.Bool
	capturing        atomic.Bool
	threadID         atomic.Uint32
	hook             uintptr
	events           chan KeyboardHookEvent
	overflow         atomic.Bool
	emergency        chan struct{}
	EmergencyRelease func()
	RestoreDisplays  func()
	PreparePaste     func(uint64) bool
	CancelExchange   func() bool
	pasteHeld        bool
	restoreBusy      atomic.Bool

	mu          sync.Mutex
	mods        byte
	keys        []byte
	restoreHeld bool
}

func NewKeyboardHook() *KeyboardHook {
	return &KeyboardHook{
		events:    make(chan KeyboardHookEvent, 128),
		emergency: make(chan struct{}, 1),
	}
}

func (k *KeyboardHook) Events() <-chan KeyboardHookEvent {
	return k.events
}

func (k *KeyboardHook) SetCapturing(on bool) {
	if on && !k.available.Load() {
		return
	}
	k.mu.Lock()
	if on {
		k.mods = 0
		k.keys = nil
	}
	k.mu.Unlock()
	k.capturing.Store(on)
}

func (k *KeyboardHook) Start() {
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		tid, _, _ := procGetCurrentThreadId.Call()
		k.threadID.Store(uint32(tid))

		cb := syscall.NewCallback(func(nCode int32, wParam uintptr, lParam uintptr) uintptr {
			if nCode >= 0 && lParam != 0 {
				info := (*kbdLLHookStruct)(unsafe.Pointer(lParam))
				if info.Flags&llkhfInjected == 0 {
					if k.handleHook(uint32(wParam), info) {
						return 1
					}
				}
			}
			ret, _, _ := procCallNextHookEx.Call(k.hook, uintptr(nCode), wParam, lParam)
			return ret
		})

		hk, _, err := procSetWindowsHookExW.Call(whKeyboardLL, cb, 0, 0)
		if hk == 0 {
			log.Printf("SetWindowsHookExW (WH_KEYBOARD_LL) failed: %v", err)
			return
		}
		k.hook = hk
		k.available.Store(true)
		defer k.available.Store(false)
		defer procUnhookWindowsHookEx.Call(hk)

		var m msg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				break
			}
		}
	}()
}

func (k *KeyboardHook) Stop() {
	if tid := k.threadID.Load(); tid != 0 {
		_, _, _ = procPostThreadMessageW.Call(uintptr(tid), wmQuit, 0, 0)
	}
}

func (k *KeyboardHook) handleHook(wParam uint32, info *kbdLLHookStruct) bool {
	down := wParam == wmKeyDown || wParam == wmSysKeyDown
	up := wParam == wmKeyUp || wParam == wmSysKeyUp
	if !down && !up {
		return false
	}

	vk := uint16(info.VkCode)
	ext := (info.Flags & llkhfExtended) != 0

	k.mu.Lock()
	defer k.mu.Unlock()

	capturing := k.capturing.Load()
	if vk == 0x7b && up {
		k.restoreHeld = false
	}
	if down && vk == 0x7b && k.mods&0x11 != 0 && k.mods&0x44 != 0 && k.mods&0x22 != 0 {
		if k.restoreHeld {
			return true
		}
		k.restoreHeld = true
		if k.EmergencyRelease != nil {
			k.EmergencyRelease()
		}
		k.capturing.Store(false)
		select {
		case k.emergency <- struct{}{}:
		default:
		}
		if k.RestoreDisplays != nil && k.restoreBusy.CompareAndSwap(false, true) {
			go func() { defer k.restoreBusy.Store(false); k.RestoreDisplays() }()
		}
		return true
	}

	// Emergency return: Ctrl + Alt + Escape
	escapeShortcut := down && vk == 0x1b && k.mods&0x11 != 0 && k.mods&0x44 != 0
	cancellingExchange := false
	if escapeShortcut && k.CancelExchange != nil {
		cancellingExchange = k.CancelExchange()
	}
	if escapeShortcut && (capturing || cancellingExchange) {
		k.mods = 0
		k.keys = nil
		k.capturing.Store(false)
		if k.EmergencyRelease != nil {
			k.EmergencyRelease()
		}
		select {
		case k.emergency <- struct{}{}:
		default:
		}
		return true
	}
	if vk == 0x56 && k.pasteHeld {
		if up {
			k.pasteHeld = false
		}
		return true
	}
	if !capturing && down && vk == 0x56 && k.mods&0x11 != 0 && k.mods&0xee == 0 && k.PreparePaste != nil && k.PreparePaste(exchangePasteTarget()) {
		k.pasteHeld = true
		return true
	}

	if modBit, isMod := vkToModBit(vk, ext); isMod {
		if down {
			k.mods |= 1 << modBit
		} else {
			k.mods &^= 1 << modBit
		}
		if capturing {
			k.push(KeyboardHookEvent{Report: k.buildReportLocked()})
		}
		return capturing
	}

	if hid, ok := lookupHIDForVK(vk, ext); ok {
		if hid == 0x90 || hid == 0x91 {
			k.removeKeyLocked(hid)
			if down && capturing {
				pressed, released, ok := languagePulse(k.buildReportLocked(), hid)
				if ok {
					k.push(KeyboardHookEvent{Report: pressed})
					k.push(KeyboardHookEvent{Report: released})
				}
			}
			return capturing
		}
		repeating := down && containsKey(k.keys, hid)
		if down {
			if !containsKey(k.keys, hid) && len(k.keys) < 6 {
				k.keys = append(k.keys, hid)
			}
		} else {
			k.removeKeyLocked(hid)
		}
		if capturing {
			usage := byte(0)
			if repeating {
				usage = hid
			}
			k.push(KeyboardHookEvent{Report: k.buildReportLocked(), RepeatUsage: usage})
		}
	}
	// Swallow all keyboard events while controlling Mac so Windows apps/Start menu never receive them.
	return capturing
}

func (k *KeyboardHook) removeKeyLocked(hid byte) {
	for i := 0; i < len(k.keys); i++ {
		if k.keys[i] == hid {
			k.keys = append(k.keys[:i], k.keys[i+1:]...)
			i--
		}
	}
}

func (k *KeyboardHook) buildReportLocked() [8]byte {
	var rep [8]byte
	rep[0] = k.mods
	sorted := make([]byte, len(k.keys))
	copy(sorted, k.keys)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	for i := 0; i < len(sorted) && i < 6; i++ {
		rep[2+i] = sorted[i]
	}
	return rep
}

func (k *KeyboardHook) push(ev KeyboardHookEvent) {
	select {
	case k.events <- ev:
	default:
		k.overflow.Store(true)
	}
}

func (k *KeyboardHook) EmergencyEvents() <-chan struct{} { return k.emergency }
func (k *KeyboardHook) Overflowed() bool                 { return k.overflow.Swap(false) }
func (k *KeyboardHook) HasPressed() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.mods != 0 || len(k.keys) > 0
}
func InjectKeyRepeat(usage byte) {
	entry, ok := hidToVK[usage]
	if !ok {
		return
	}
	in := makeKeyInput(entry, true)
	_, _, _ = procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func (k *KeyboardHook) Capturing() bool { return k.capturing.Load() }
