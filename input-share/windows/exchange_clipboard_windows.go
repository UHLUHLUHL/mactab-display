//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	clipOpen         = user32.NewProc("OpenClipboard")
	clipClose        = user32.NewProc("CloseClipboard")
	clipEmpty        = user32.NewProc("EmptyClipboard")
	clipGet          = user32.NewProc("GetClipboardData")
	clipSet          = user32.NewProc("SetClipboardData")
	clipSequence     = user32.NewProc("GetClipboardSequenceNumber")
	clipRegister     = user32.NewProc("RegisterClipboardFormatW")
	clipAvailable    = user32.NewProc("IsClipboardFormatAvailable")
	clipForeground   = user32.NewProc("GetForegroundWindow")
	clipGlobalSize   = kernel32.NewProc("GlobalSize")
	clipGlobalLock   = kernel32.NewProc("GlobalLock")
	clipGlobalUnlock = kernel32.NewProc("GlobalUnlock")
	clipGlobalAlloc  = kernel32.NewProc("GlobalAlloc")
	clipGlobalFree   = kernel32.NewProc("GlobalFree")
	clipDragQuery    = syscall.NewLazyDLL("shell32.dll").NewProc("DragQueryFileW")
)

type nativeExchangeClipboard struct {
	mu    sync.Mutex
	last  uint64
	cache string
}

func newNativeClipboard() exchangeClipboard {
	root, _ := os.UserCacheDir()
	return &nativeExchangeClipboard{cache: filepath.Join(root, "MacTabDesktopExchange", "clipboard")}
}
func (c *nativeExchangeClipboard) generation() uint64 {
	n, _, _ := clipSequence.Call()
	return uint64(n)
}
func clipFormat(s string) uintptr {
	p, _ := syscall.UTF16PtrFromString(s)
	n, _, _ := clipRegister.Call(uintptr(unsafe.Pointer(p)))
	return n
}
func clipHas(format uintptr) bool { n, _, _ := clipAvailable.Call(format); return n != 0 }
func clipBytes(format uintptr, limit int) ([]byte, error) {
	h, _, _ := clipGet.Call(format)
	if h == 0 {
		return nil, errors.New("clipboard_unavailable")
	}
	size, _, _ := clipGlobalSize.Call(h)
	if size > uintptr(limit) {
		return nil, errors.New("clipboard_limit")
	}
	p, _, _ := clipGlobalLock.Call(h)
	if p == 0 {
		return nil, errors.New("clipboard_unavailable")
	}
	defer clipGlobalUnlock.Call(h)
	return append([]byte(nil), unsafe.Slice((*byte)(unsafe.Pointer(p)), int(size))...), nil
}
func (c *nativeExchangeClipboard) read() (localClipboard, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	generation := c.generation()
	if generation == c.last {
		return localClipboard{}, false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if n, _, _ := clipOpen.Call(0); n == 0 {
		return localClipboard{}, false
	}
	defer clipClose.Call()
	c.last = generation
	result := localClipboard{Generation: generation, Kind: "unsupported"}
	// Respect applications that explicitly mark data as private.
	if clipHas(clipFormat("ExcludeClipboardContentFromMonitorProcessing")) || clipHas(clipFormat("Clipboard Viewer Ignore")) {
		return result, true
	}
	var data []byte
	var err error
	switch {
	case clipHas(15):
		h, _, _ := clipGet.Call(15)
		count, _, _ := clipDragQuery.Call(h, 0xffffffff, 0, 0)
		if count == 0 || count > 256 {
			return result, true
		}
		for i := uintptr(0); i < count; i++ {
			n, _, _ := clipDragQuery.Call(h, i, 0, 0)
			if n == 0 || n > 32767 {
				return result, true
			}
			b := make([]uint16, n+1)
			clipDragQuery.Call(h, i, uintptr(unsafe.Pointer(&b[0])), n+1)
			result.Paths = append(result.Paths, syscall.UTF16ToString(b))
		}
		result.Kind = "files"
		return result, true
	case clipHas(clipFormat("FileGroupDescriptorW")) || clipHas(clipFormat("FileGroupDescriptor")):
		return result, true
	case clipHas(clipFormat("PNG")):
		data, err = clipBytes(clipFormat("PNG"), clipboardImageLimit)
		result.Kind = "image"
		if err == nil {
			err = validateExchangePNG(data)
		}
	case clipHas(17) || clipHas(8):
		format := uintptr(17)
		if !clipHas(format) {
			format = 8
		}
		var dib []byte
		dib, err = clipBytes(format, 128*1024*1024)
		if err == nil {
			data, err = exchangeDIBToPNG(dib)
		}
		result.Kind = "image"
	case clipHas(13):
		var raw []byte
		raw, err = clipBytes(13, clipboardTextLimit*2+2)
		if err == nil {
			u := make([]uint16, 0, len(raw)/2)
			for i := 0; i+1 < len(raw); i += 2 {
				v := binary.LittleEndian.Uint16(raw[i:])
				if v == 0 {
					break
				}
				u = append(u, v)
			}
			data = []byte(string(utf16.Decode(u)))
			if len(data) > clipboardTextLimit {
				err = errors.New("clipboard_limit")
			}
		}
		result.Kind = "text"
	default:
		return result, true
	}
	if err != nil {
		result.Kind = "unsupported"
		return result, true
	}
	if os.MkdirAll(c.cache, 0700) != nil {
		result.Kind = "unsupported"
		return result, true
	}
	result.ContentPath = filepath.Join(c.cache, exchangeID())
	if os.WriteFile(result.ContentPath, data, 0600) != nil {
		result.Kind = "unsupported"
	}
	return result, true
}
func clipPut(format uintptr, data []byte) error {
	h, _, _ := clipGlobalAlloc.Call(0x42, uintptr(len(data)))
	if h == 0 {
		return errors.New("clipboard_memory")
	}
	p, _, _ := clipGlobalLock.Call(h)
	if p == 0 {
		clipGlobalFree.Call(h)
		return errors.New("clipboard_memory")
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(p)), len(data)), data)
	clipGlobalUnlock.Call(h)
	if n, _, _ := clipSet.Call(format, h); n == 0 {
		clipGlobalFree.Call(h)
		return errors.New("clipboard_publish_failed")
	}
	return nil
}
func (c *nativeExchangeClipboard) apply(r readyClipboard) (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.Kind == "replay" {
		if c.generation() == r.ExpectedGeneration {
			exchangeReplayPaste(r.PasteTarget)
		}
		return c.generation(), nil
	}
	var formats []struct {
		format uintptr
		data   []byte
	}
	if r.Kind == "files" {
		var names []uint16
		for _, p := range r.Paths {
			if _, err := os.Stat(p); err != nil {
				return 0, err
			}
			names = append(names, utf16.Encode([]rune(p))...)
			names = append(names, 0)
		}
		names = append(names, 0)
		data := make([]byte, 20+len(names)*2)
		binary.LittleEndian.PutUint32(data, 20)
		binary.LittleEndian.PutUint32(data[16:], 1)
		for i, v := range names {
			binary.LittleEndian.PutUint16(data[20+i*2:], v)
		}
		formats = append(formats, struct {
			format uintptr
			data   []byte
		}{15, data}, struct {
			format uintptr
			data   []byte
		}{clipFormat("Preferred DropEffect"), []byte{1, 0, 0, 0}})
	} else {
		data, err := os.ReadFile(r.ContentPath)
		if err != nil {
			return 0, err
		}
		if r.Kind == "text" {
			if len(data) > clipboardTextLimit {
				return 0, errors.New("clipboard_limit")
			}
			u := append(utf16.Encode([]rune(string(data))), 0)
			b := make([]byte, len(u)*2)
			for i, v := range u {
				binary.LittleEndian.PutUint16(b[i*2:], v)
			}
			formats = append(formats, struct {
				format uintptr
				data   []byte
			}{13, b})
		} else {
			if err := validateExchangePNG(data); err != nil {
				return 0, err
			}
			dib, err := exchangePNGToDIB(data)
			if err != nil {
				return 0, err
			}
			formats = append(formats, struct {
				format uintptr
				data   []byte
			}{clipFormat("PNG"), data}, struct {
				format uintptr
				data   []byte
			}{17, dib})
		}
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class, _ := syscall.UTF16PtrFromString("STATIC")
	hwnd, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if hwnd == 0 {
		return 0, errors.New("clipboard_window")
	}
	defer procDestroyWindow.Call(hwnd)
	opened := false
	for i := 0; i < 5; i++ {
		if n, _, _ := clipOpen.Call(hwnd); n != 0 {
			opened = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !opened {
		return 0, errors.New("clipboard_busy")
	}
	if c.generation() != r.ExpectedGeneration {
		clipClose.Call()
		return 0, errors.New("new_local_copy")
	}
	if r.PasteTarget != 0 {
		target, _, _ := clipForeground.Call()
		if uint64(target) != r.PasteTarget {
			clipClose.Call()
			return 0, errors.New("paste_target_changed")
		}
	}
	select {
	case <-r.Cancel:
		clipClose.Call()
		return 0, errors.New("cancelled")
	default:
	}
	if n, _, _ := clipEmpty.Call(); n == 0 {
		clipClose.Call()
		return 0, errors.New("clipboard_publish_failed")
	}
	for _, f := range formats {
		if err := clipPut(f.format, f.data); err != nil {
			clipClose.Call()
			return 0, err
		}
	}
	c.last = c.generation()
	clipClose.Call()
	if r.PasteTarget != 0 {
		exchangeReplayPaste(r.PasteTarget)
	}
	return c.last, nil
}
func (c *nativeExchangeClipboard) close() {}
func exchangePasteTarget() uint64         { n, _, _ := clipForeground.Call(); return uint64(n) }
func exchangeReplayPaste(target uint64) {
	current, _, _ := clipForeground.Call()
	if uint64(current) != target {
		return
	}
	// Tagged injected keys are ignored by the physical keyboard hook.
	ctrl, _, _ := procGetAsyncKeyState.Call(0x11)
	inputs := []keyboardInput{}
	if ctrl&0x8000 == 0 {
		inputs = append(inputs, makeKeyInput(vkEntry{0x11, false}, true))
	}
	inputs = append(inputs, makeKeyInput(vkEntry{0x56, false}, true), makeKeyInput(vkEntry{0x56, false}, false))
	if ctrl&0x8000 == 0 {
		inputs = append(inputs, makeKeyInput(vkEntry{0x11, false}, false))
	}
	procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
}
