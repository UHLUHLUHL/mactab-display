package main

import "testing"

func TestLanguageKeyDoesNotRemainHeldWithoutKeyUp(t *testing.T) {
	report := [8]byte{2, 0, 4}
	pressed, released, ok := languagePulse(report, 0x90)
	if !ok || pressed != ([8]byte{2, 0, 4, 0x90}) || released != report {
		t.Fatalf("bad language pulse: %v %v", pressed, released)
	}
	_, next, ok := languagePulse(released, 0x90)
	if !ok || next != report {
		t.Fatal("repeated language key remained held")
	}
	if _, _, ok = languagePulse([8]byte{0, 0, 4, 5, 6, 7, 8, 9}, 0x90); ok {
		t.Fatal("language pulse overwrote a held key")
	}
}
