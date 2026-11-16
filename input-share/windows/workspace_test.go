package main

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

type fakeDisplays struct {
	calls []string
	fail  string
	// dellOn models whether Windows currently has an active path to the Dell.
	dellOn bool
}

func (f *fakeDisplays) active(string) (bool, error) {
	f.calls = append(f.calls, "active")
	if f.fail == "active" {
		return false, errors.New("query failed")
	}
	return f.dellOn, nil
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
	f.dellOn = false
	return nil
}
func (f *fakeDisplays) restore([]byte) error {
	f.calls = append(f.calls, "restore")
	if f.fail == "restore" {
		return errors.New("restore failed")
	}
	f.dellOn = true
	return nil
}
func (f *fakeDisplays) input(string) (uint32, error) { return 0x0f, nil }
func (f *fakeDisplays) setInput(_ string, v uint32) error {
	if v == 0x11 {
		f.calls = append(f.calls, "hdmi1")
	} else if v == 0x12 {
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
	want := []string{"snapshot", "hdmi1", "split", "restore", "dp"}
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
	if !reflect.DeepEqual(f.calls, []string{"snapshot", "hdmi1", "split", "restore", "dp"}) {
		t.Fatal(f.calls)
	}
}
func TestUnsupportedDDCDoesNotDisableWindowsMonitor(t *testing.T) {
	f := &fakeDisplays{fail: "input"}
	m := &workspaceManager{backend: f}
	if m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell", SwitchInput: true}).Success {
		t.Fatal("unexpected success")
	}
	if !reflect.DeepEqual(f.calls, []string{"snapshot", "hdmi1", "dp"}) {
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

func TestDesktopMacInputSelectionPersistsForRollback(t *testing.T) {
	f := &fakeDisplays{}
	m := &workspaceManager{backend: f}
	if !m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell", SwitchInput: true, InputSource: 0x12}).Success {
		t.Fatal("HDMI2 selection failed")
	}
	if m.record.MacInput != 0x12 {
		t.Fatal("selected Mac input was not saved")
	}
	if m.handle(Message{Type: "displayProfile", Profile: "external", InputSource: 0x99}).Success {
		t.Fatal("invalid input accepted")
	}
	if !reflect.DeepEqual(f.calls, []string{"snapshot", "hdmi2", "split"}) {
		t.Fatal(f.calls)
	}
}

// Reported case: external profile recorded, then Windows re-enabled the Dell
// (OSD input switch hot-plug). Re-applying the profile used to answer
// "Mac 화면 구성을 유지합니다" without touching the topology, forever.
func TestReapplyExternalDisablesDellThatWindowsReEnabled(t *testing.T) {
	f := &fakeDisplays{dellOn: true}
	m := &workspaceManager{backend: f}
	if !m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell"}).Success {
		t.Fatal("external")
	}
	f.dellOn = true // Windows re-applied its stored LG+Dell topology
	f.calls = nil
	reply := m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell"})
	if !reply.Success || f.dellOn {
		t.Fatalf("Dell still active: %+v", reply)
	}
	if !reflect.DeepEqual(f.calls, []string{"active", "split"}) {
		t.Fatal(f.calls)
	}
	if reply.Message != "Windows가 다시 켠 Dell 화면을 껐습니다" {
		t.Fatal(reply.Message)
	}
}
func TestReapplyExternalLeavesTopologyWhenDellAlreadyOff(t *testing.T) {
	f := &fakeDisplays{dellOn: true}
	m := &workspaceManager{backend: f}
	m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell"})
	f.calls = nil
	if !m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell"}).Success {
		t.Fatal("reapply")
	}
	if !reflect.DeepEqual(f.calls, []string{"active"}) {
		t.Fatal(f.calls)
	}
}
func TestReapplyExternalReportsTopologyQueryFailure(t *testing.T) {
	f := &fakeDisplays{dellOn: true}
	m := &workspaceManager{backend: f}
	m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell"})
	f.fail = "active"
	if m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell"}).Success {
		t.Fatal("query failure reported success")
	}
	if !m.record.External {
		t.Fatal("record lost")
	}
}
func TestEnforceOnlyActsOnRecordedExternalProfile(t *testing.T) {
	f := &fakeDisplays{dellOn: true}
	m := &workspaceManager{backend: f}
	if changed, err := m.enforce(); changed || err != nil || len(f.calls) != 0 {
		t.Fatal("enforce touched displays outside the external profile", f.calls)
	}
	m.handle(Message{Type: "displayProfile", Profile: "external", SharedMonitor: "dell"})
	f.dellOn = true
	f.calls = nil
	if changed, err := m.enforce(); !changed || err != nil || f.dellOn {
		t.Fatal("enforce did not disable re-enabled Dell")
	}
	m.handle(Message{Type: "displayProfile", Profile: "laptop"})
	f.calls = nil
	if changed, _ := m.enforce(); changed || len(f.calls) != 0 {
		t.Fatal("enforce acted after leaving the external profile", f.calls)
	}
}
func TestEnforceBudgetStopsFightingWindows(t *testing.T) {
	var b enforceBudget
	start := time.Unix(1000, 0)
	for i := 0; i < 3; i++ {
		if !b.allow(start.Add(time.Duration(i)*time.Second), 3, time.Minute) {
			t.Fatal("attempt", i)
		}
	}
	if b.allow(start.Add(10*time.Second), 3, time.Minute) {
		t.Fatal("fourth attempt inside the window was allowed")
	}
	if !b.allow(start.Add(2*time.Minute), 3, time.Minute) {
		t.Fatal("budget did not recover")
	}
}
func TestNeedsDisplayEnforce(t *testing.T) {
	m := &workspaceManager{backend: &fakeDisplays{}}
	two := []MonitorInfo{{ID: "lg"}, {ID: "dell"}}
	if needsDisplayEnforce(nil, two) {
		t.Fatal("nil workspace")
	}
	m.profile.Store("external")
	if !needsDisplayEnforce(m, two) || needsDisplayEnforce(m, two[:1]) {
		t.Fatal("external")
	}
	m.profile.Store("laptop")
	if needsDisplayEnforce(m, two) {
		t.Fatal("laptop")
	}
}
