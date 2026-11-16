package main

import "testing"

func TestDeferredPasteStaysSuppressedUntilPhysicalRelease(t *testing.T) {
	var gate pasteShortcutGate
	report := [8]byte{1, 0, 0x19}
	calls := 0
	prepare := func() bool { calls++; return true }
	if containsUsage(gate.filter(report, prepare), 0x19) || !gate.held {
		t.Fatal("deferred paste not suppressed")
	}
	for i := 0; i < 4; i++ {
		if containsUsage(gate.filter(report, prepare), 0x19) {
			t.Fatal("held V replayed after completion")
		}
	}
	report[0] = 0
	if containsUsage(gate.filter(report, prepare), 0x19) {
		t.Fatal("modifier release replayed held V")
	}
	gate.filter([8]byte{}, prepare)
	if gate.held || calls != 1 {
		t.Fatal("physical release or repeat handling wrong")
	}
	if !containsUsage(gate.filter(report, prepare), 0x19) {
		t.Fatal("ordinary V was swallowed")
	}
}
