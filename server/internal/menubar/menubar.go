// Package menubar is MacTab's menu bar item: status, settings menus and the
// pairing alert. Run must be called on the main thread (the main goroutine
// with runtime.LockOSThread in init).
package menubar

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -mmacosx-version-min=14.0
#cgo LDFLAGS: -framework AppKit -framework Foundation -framework ServiceManagement
#include <stdlib.h>
#include "menubar_bridge.h"
*/
import "C"

import (
	"encoding/json"
	"sync"
	"unsafe"
)

// Item is one menu entry. Action and Value are passed back to the handler.
// Kind "status" is the header card: Title, Detail under it, and an SF Symbol
// in a badge coloured by Tone ("ok", "warn" or "" for idle). Kind "header" is
// a section heading. On ordinary entries Detail is the current value, shown
// at the right. (Item images are not used: macOS 27.2 did not draw them.)
type Item struct {
	Kind      string `json:"kind,omitempty"`
	Title     string `json:"title,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
	Tone      string `json:"tone,omitempty"`
	Action    string `json:"action,omitempty"`
	Value     string `json:"value,omitempty"`
	Checked   bool   `json:"checked,omitempty"`
	Disabled  bool   `json:"disabled,omitempty"`
	Separator bool   `json:"separator,omitempty"`
	Sub       []Item `json:"sub,omitempty"`
}

// Icon states.
const (
	IconIdle = iota
	IconConnected
	IconAttention
)

var (
	mu      sync.Mutex
	handler func(action, value string)
	ready   = make(chan struct{})
)

// Run shows the item and runs the application; it does not return. onReady
// runs (on its own goroutine) once the item exists.
func Run(onAction func(action, value string), onReady func()) {
	mu.Lock()
	handler = onAction
	mu.Unlock()
	go func() { <-ready; onReady() }()
	C.MBRun()
}

//export mbReady
func mbReady() { close(ready) }

//export mbAction
func mbAction(action, value *C.char) {
	mu.Lock()
	h := handler
	mu.Unlock()
	if h != nil {
		a, v := C.GoString(action), C.GoString(value)
		go h(a, v) // off the main thread: handlers may block (Approve)
	}
}

// SetMenu replaces the menu.
func SetMenu(items []Item) {
	b, _ := json.Marshal(items)
	cs := C.CString(string(b))
	defer C.free(unsafe.Pointer(cs))
	C.MBSetMenu(cs)
}

// SetIcon changes the status symbol.
func SetIcon(state int) { C.MBSetIcon(C.int(state)) }

// Approve shows a modal alert with 승인/거부 and returns true for 승인. A
// non-empty code (the pairing digits) is shown large under the message. A
// timeout counts as refusal. It must not be called on the main thread.
func Approve(title, message, code string, timeoutSec int) bool {
	t, m, c := C.CString(title), C.CString(message), C.CString(code)
	defer C.free(unsafe.Pointer(t))
	defer C.free(unsafe.Pointer(m))
	defer C.free(unsafe.Pointer(c))
	return C.MBApprove(t, m, c, C.int(timeoutSec)) != 0
}

// LoginItem reports whether MacTab opens at login (macOS Login Items).
func LoginItem() bool { return C.MBLoginItem(-1) == 1 }

// SetLoginItem adds MacTab to, or removes it from, the user's Login Items.
// macOS may ask the user to approve it in System Settings; the result is
// what is in effect afterwards.
func SetLoginItem(on bool) bool {
	v := 0
	if on {
		v = 1
	}
	return C.MBLoginItem(C.int(v)) == 1
}

// OpenURL opens url with the default handler.
func OpenURL(url string) {
	u := C.CString(url)
	defer C.free(unsafe.Pointer(u))
	C.MBOpenURL(u)
}
