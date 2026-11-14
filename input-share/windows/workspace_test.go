package main

import (
	"errors"
	"reflect"
	"testing"
)

type fakeDisplays struct {
	calls []string
	fail  string
}

func (f *fakeDisplays) snapshot() ([]byte, error) {
	f.calls = append(f.calls, "snapshot")
	return []byte("original"), nil
}
func (f *fakeDisplays) split(string) error {
	f.calls = append(f.calls, "split")
	if f.fail == "split" {
		return errors.New("split failed")
	}
	return nil
}
func (f *fakeDisplays) restore([]byte) error {
	f.calls = append(f.calls, "restore")
	if f.fail == "restore" {
		return errors.New("restore failed")
	}
	return nil
}
func (f *fakeDisplays) input(string) (uint32, error) { return 0x0f, nil }
func (f *fakeDisplays) setInput(_ string, v uint32) error {
	if v == 0x12 {
		f.calls = append(f.calls, "hdmi2")
	} else {
		f.calls = append(f.calls, "dp")
	}
	if f.fail == "input" {
		return errors.New("input failed")
	}
	return nil
}
func TestDesktopProfileRestoresOriginalWindowsTopology(t *testing.T) {
	f := &fakeDisplays{}
	m := &workspaceManager{backend: f}
	if !m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell", SwitchInput: true}).Success {
		t.Fatal("external")
	}
	if !m.record.External {
		t.Fatal("not recorded")
	}
	if !m.handle(Message{Type: "displayProfile", Profile: "laptop", SwitchInput: true}).Success {
		t.Fatal("laptop")
	}
	want := []string{"snapshot", "hdmi2", "split", "restore", "dp"}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("%v", f.calls)
	}
	if m.record.External {
		t.Fatal("not restored")
	}
}
func TestFailedDisplaySplitRollsBackInputAndTopology(t *testing.T) {
	f := &fakeDisplays{fail: "split"}
	m := &workspaceManager{backend: f}
	reply := m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell", SwitchInput: true})
	if reply.Success || m.record.External {
		t.Fatal("failed transaction reported success")
	}
	if !reflect.DeepEqual(f.calls, []string{"snapshot", "hdmi2", "split", "restore", "dp"}) {
		t.Fatal(f.calls)
	}
}
func TestUnsupportedDDCDoesNotDisableWindowsMonitor(t *testing.T) {
	f := &fakeDisplays{fail: "input"}
	m := &workspaceManager{backend: f}
	if m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell", SwitchInput: true}).Success {
		t.Fatal("unexpected success")
	}
	if !reflect.DeepEqual(f.calls, []string{"snapshot", "hdmi2", "dp"}) {
		t.Fatal(f.calls)
	}
}
func TestIndependentProfileRestoresDisplaysWithoutSwitchingInput(t *testing.T) {
	f := &fakeDisplays{}
	m := &workspaceManager{backend: f}
	m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell"})
	reply := m.handle(Message{Type: "displayProfile", Profile: "independent"})
	if !reply.Success || m.record.External {
		t.Fatal(reply)
	}
	if !reflect.DeepEqual(f.calls, []string{"snapshot", "split", "restore"}) {
		t.Fatal(f.calls)
	}
}
func TestFailedSnapshotSavePreventsDisplayMutation(t *testing.T) {
	f := &fakeDisplays{}
	m := &workspaceManager{backend: f, path: "/dev/null/not-a-file"}
	if m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell"}).Success {
		t.Fatal("unexpected success")
	}
	if !reflect.DeepEqual(f.calls, []string{"snapshot"}) {
		t.Fatal(f.calls)
	}
}
