//go:build !windows

package main

import (
	"bytes"
	"net"
	"testing"
	"time"
)

type writeObservation struct {
	net.Conn
	pointer chan struct{}
}

func TestPhysicalMouseCannotStealHeldIncomingInput(t *testing.T) {
	for _, kind := range []string{"key", "button", "deferred-paste"} {
		t.Run(kind, func(t *testing.T) {
			s := &desktopSession{sharing: true, owner: controlOwner{phase: receivingFromPeer, epoch: 1},
				hook: NewMouseHook(), keyboard: NewKeyboardHook(), screen: GetVirtualScreen(), monitors: GetMonitors(),
				fallback: NewEdgePushDetector("left", 28), detectors: map[string]*EdgePushDetector{},
				writer: &sessionWriter{queue: make(chan Message, 32), done: make(chan struct{})}}
			if kind == "key" {
				s.keys[0] = 1
			}
			if kind == "button" {
				s.buttons = 1
			}
			if kind == "deferred-paste" {
				s.pasteGate.held = true
			}
			for i := 0; i < 10; i++ {
				s.physical(MouseHookEvent{Kind: "move", X: 0, Y: 100, DX: -64}, time.Now().Add(time.Duration(i)*time.Millisecond))
			}
			if s.owner.phase != receivingFromPeer {
				t.Fatal("second input set stole held incoming input")
			}
		})
	}
}

func (w *writeObservation) Write(data []byte) (int, error) {
	if bytes.Contains(data, []byte(`"type":"pointer"`)) {
		select {
		case w.pointer <- struct{}{}:
		default:
		}
	}
	return w.Conn.Write(data)
}

type sessionHarness struct {
	client   *LineConn
	hook     *MouseHook
	keyboard *KeyboardHook
	keys     chan [8]byte
	pointer  <-chan struct{}
	raw      net.Conn
}

func openSession(t *testing.T, workspace ...*workspaceManager) *sessionHarness {
	t.Helper()
	client, server := net.Pipe()
	pointer := make(chan struct{}, 4)
	h := &sessionHarness{client: NewLineConn(client), hook: NewMouseHook(), keyboard: NewKeyboardHook(), keys: make(chan [8]byte, 32), pointer: pointer, raw: client}
	done := make(chan struct{})
	var manager *workspaceManager
	if len(workspace) > 0 {
		manager = workspace[0]
	}
	go func() {
		runSession(&writeObservation{server, pointer}, sessionConfig{deviceID: "test", deviceName: "Test", token: "test-key", macEdge: "left", workspace: manager,
			injectKeyboard: func(_, next [8]byte) { h.keys <- next }}, h.hook, h.keyboard)
		close(done)
	}()
	t.Cleanup(func() {
		client.Close()
		server.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("session cleanup blocked")
		}
	})
	client.SetDeadline(time.Now().Add(4 * time.Second))
	if err := h.client.Send(Message{Type: "hello", Protocol: desktopProtocol, Token: "test-key"}); err != nil {
		t.Fatal(err)
	}
	h.read(t, "hello")
	return h
}
func (h *sessionHarness) read(t *testing.T, kind string) Message {
	t.Helper()
	for {
		m, err := h.client.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if m.Type == "ping" {
			if err = h.client.Send(Message{Type: "pong", ID: m.ID}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if m.Type == kind {
			return m
		}
	}
}
func (h *sessionHarness) enter(t *testing.T, epoch uint64) {
	t.Helper()
	if err := h.client.Send(Message{Type: "enter", Source: "mac", Epoch: epoch, X: 100, Y: 100}); err != nil {
		t.Fatal(err)
	}
	if m := h.read(t, "entered"); m.Epoch != epoch {
		t.Fatal(m)
	}
}
func waitCondition(t *testing.T, predicate func() bool) {
	t.Helper()
	deadline := time.NewTimer(150 * time.Millisecond)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if predicate() {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("condition not reached")
		}
	}
}
func TestSilentPeerReleasesHeldKeys(t *testing.T) {
	h := openSession(t)
	h.enter(t, 42)
	if err := h.client.Send(Message{Type: "keyboard", Source: "mac", Epoch: 42, Seq: 1, Report: []int{0, 0, 4, 0, 0, 0, 0, 0}}); err != nil {
		t.Fatal(err)
	}
	select {
	case report := <-h.keys:
		if report[2] != 4 {
			t.Fatal(report)
		}
	case <-time.After(time.Second):
		t.Fatal("no key-down")
	}
	// Keep TCP open without reading heartbeats or sending traffic.
	select {
	case report := <-h.keys:
		if report != ([8]byte{}) {
			t.Fatal(report)
		}
	case <-time.After(time.Second):
		t.Fatal("held key was not released")
	}
}
func TestOldEpochAndDuplicateSequenceAreIgnored(t *testing.T) {
	h := openSession(t)
	h.enter(t, 42)
	for _, message := range []Message{
		{Type: "keyboard", Source: "mac", Epoch: 41, Seq: 1, Report: []int{0, 0, 4, 0, 0, 0, 0, 0}},
		{Type: "keyboard", Source: "mac", Epoch: 42, Seq: 2, Report: []int{0, 0, 5, 0, 0, 0, 0, 0}},
		{Type: "keyboard", Source: "mac", Epoch: 42, Seq: 2, Report: []int{0, 0, 6, 0, 0, 0, 0, 0}},
		{Type: "keyboard", Source: "mac", Epoch: 42, Seq: 1, Report: []int{0, 0, 7, 0, 0, 0, 0, 0}},
	} {
		if err := h.client.Send(message); err != nil {
			t.Fatal(err)
		}
	}
	h.client.Send(Message{Type: "ping", ID: 9})
	h.read(t, "pong")
	if len(h.keys) != 1 {
		t.Fatalf("expected one accepted keyboard report, got %d", len(h.keys))
	}
	if report := <-h.keys; report[2] != 5 {
		t.Fatal(report)
	}
}
func TestWindowsHandoffRequiresAcknowledgement(t *testing.T) {
	h := openSession(t)
	h.hook.events <- MouseHookEvent{Kind: "move", X: 0, Y: 720, DX: -40}
	enter := h.read(t, "enter")
	if h.hook.capturing.Load() || h.keyboard.capturing.Load() {
		t.Fatal("captured before enter acknowledgement")
	}
	h.client.Send(Message{Type: "entered", Source: "windows", Epoch: enter.Epoch})
	waitCondition(t, func() bool { return h.hook.capturing.Load() && h.keyboard.capturing.Load() })
}
func TestEmergencyReleasesMouseDuringBlockedWrite(t *testing.T) {
	h := openSession(t)
	h.hook.events <- MouseHookEvent{Kind: "move", X: 0, Y: 720, DX: -40}
	enter := h.read(t, "enter")
	h.client.Send(Message{Type: "entered", Source: "windows", Epoch: enter.Epoch})
	waitCondition(t, func() bool { return h.hook.capturing.Load() })
	h.hook.events <- MouseHookEvent{Kind: "move", DX: 5, Blocked: true}
	select {
	case <-h.pointer:
	case <-time.After(time.Second):
		t.Fatal("no pointer write")
	}
	h.keyboard.emergency <- struct{}{}
	waitCondition(t, func() bool { return !h.hook.capturing.Load() && !h.keyboard.capturing.Load() })
}
func TestReconfigurationAndPhysicalInputHaveNoRace(t *testing.T) {
	h := openSession(t)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case h.hook.events <- MouseHookEvent{Kind: "move", X: 0, Y: 720}:
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for i := 0; i < 500; i++ {
		err := h.client.Send(Message{Type: "config", Edge: "left", Bridges: []EdgeBridge{{MonitorID: "MON1", MacScreenID: 7, WinEdge: "left", WinMin: 0, WinMax: 1, MacEdge: "right", MacMin: 0, MacMax: 1}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	h.client.Send(Message{Type: "ping", ID: 1})
	h.read(t, "pong")
}
func TestUnauthenticatedPeerCannotReleaseExistingCapture(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	h, k := NewMouseHook(), NewKeyboardHook()
	h.capturing.Store(true)
	k.capturing.Store(true)
	done := make(chan struct{})
	go func() { runSession(server, sessionConfig{token: "correct"}, h, k); close(done) }()
	client.SetDeadline(time.Now().Add(time.Second))
	c := NewLineConn(client)
	c.Send(Message{Type: "hello", Protocol: desktopProtocol, Token: "wrong"})
	message, err := c.Receive()
	if err != nil || message.Reason != "invalid_token" {
		t.Fatalf("%+v %v", message, err)
	}
	<-done
	if !h.capturing.Load() || !k.capturing.Load() {
		t.Fatal("unauthenticated connection touched input state")
	}
}
func TestOwnershipRejectsLateAndReplayedTransitions(t *testing.T) {
	var o controlOwner
	now := time.Now()
	epoch := o.begin(now)
	if o.acknowledge(epoch, now.Add(entryTimeout+time.Millisecond)) {
		t.Fatal("accepted expired enter")
	}
	o.clear()
	if o.acknowledge(epoch, now) {
		t.Fatal("accepted late acknowledgement")
	}
	if !o.accept(10) || !o.input(10, 1) || o.input(10, 1) || o.input(9, 2) {
		t.Fatal("input gate")
	}
	o.clear()
	if o.accept(10) {
		t.Fatal("accepted replayed epoch")
	}
	if !o.accept(11) {
		t.Fatal("rejected fresh epoch")
	}
}

func TestSessionPreparationDrainsOldInput(t *testing.T) {
	h, k := NewMouseHook(), NewKeyboardHook()
	h.events <- MouseHookEvent{Kind: "move", DX: 999}
	h.overflow.Store(true)
	k.events <- KeyboardHookEvent{Report: [8]byte{0, 0, 4}}
	k.emergency <- struct{}{}
	k.overflow.Store(true)
	h.SetSessionActive(true)
	k.PrepareSession()
	if len(h.events) != 0 || len(k.events) != 0 || len(k.emergency) != 0 || h.Overflowed() || k.Overflowed() || !h.observing.Load() {
		t.Fatal("old input survived a new session")
	}
}
func TestExplicitEmptyBridgesDisableFallbackCrossing(t *testing.T) {
	s := &desktopSession{screen: GetVirtualScreen(), monitors: GetMonitors(), edge: "left", fallback: NewEdgePushDetector("left", 28), detectors: map[string]*EdgePushDetector{}}
	s.configure(Message{Bridges: []EdgeBridge{}})
	_, _, _, crossed := s.crossing(MouseHookEvent{Kind: "move", X: 0, Y: 720, DX: -100}, time.Now())
	if crossed {
		t.Fatal("crossed an edge that has no shared boundary")
	}
}

func TestDisplayProbeDoesNotInterruptHeldInput(t *testing.T) {
	h := openSession(t, &workspaceManager{backend: &fakeDisplays{}})
	h.enter(t, 42)
	h.client.Send(Message{Type: "keyboard", Source: "mac", Epoch: 42, Seq: 1, Report: []int{0, 0, 4, 0, 0, 0, 0, 0}})
	select {
	case r := <-h.keys:
		if r[2] != 4 {
			t.Fatal(r)
		}
	case <-time.After(time.Second):
		t.Fatal("no key")
	}
	h.client.Send(Message{Type: "displayProbe", RequestID: 11})
	if result := h.read(t, "displayProbe"); !result.Success {
		t.Fatal(result)
	}
	h.client.Send(Message{Type: "keyboard", Source: "mac", Epoch: 42, Seq: 2, Report: []int{0, 0, 5, 0, 0, 0, 0, 0}})
	select {
	case r := <-h.keys:
		if r[2] != 5 {
			t.Fatalf("display probe interrupted input: %v", r)
		}
	case <-time.After(time.Second):
		t.Fatal("input no longer accepted")
	}
}
