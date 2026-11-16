//go:build windows

package main

import "syscall"

// NewCallback registrations are never released by the Go runtime. Creating a
// closure on each screen poll eventually exhausts the process callback table.
// EnumDisplayMonitors is synchronous; monitorEnumMu owns the current visitor.
var monitorVisitor func(uintptr) bool
var monitorEnumerationCallback = syscall.NewCallback(func(h, _, _, _ uintptr) uintptr {
	if monitorVisitor != nil && monitorVisitor(h) {
		return 1
	}
	return 0
})

func enumerateMonitors(visit func(uintptr) bool) {
	monitorEnumMu.Lock()
	defer monitorEnumMu.Unlock()
	monitorVisitor = visit
	defer func() { monitorVisitor = nil }()
	procEnumDisplayMonitors.Call(0, 0, monitorEnumerationCallback, 0)
}
