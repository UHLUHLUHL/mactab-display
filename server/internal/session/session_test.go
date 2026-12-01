package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/luke/android-mac/server/internal/protov2"
	"github.com/luke/android-mac/server/internal/tablet"
)

// recSink records pen actions; the engine goroutine writes, tests read.
type recSink struct {
	mu      sync.Mutex
	got     []string
	applied []uint16
}

func (r *recSink) add(kind string, s protov2.PenSample) {
	r.mu.Lock()
	r.got = append(r.got, fmt.Sprintf("%s:%d", kind, s.StrokeID))
	r.mu.Unlock()
}
func (r *recSink) ProximityIn(s protov2.PenSample)  { r.add("in", s) }
func (r *recSink) ProximityOut(s protov2.PenSample) { r.add("out", s) }
func (r *recSink) Down(s protov2.PenSample)         { r.add("down", s) }
func (r *recSink) Move(s protov2.PenSample)         { r.add("move", s) }
func (r *recSink) Up(s protov2.PenSample)           { r.add("up", s) }
func (r *recSink) Cancel(s protov2.PenSample)       { r.add("cancel", s) }
func (r *recSink) Buttons(s protov2.PenSample)      { r.add("buttons", s) }
func (r *recSink) apply(c Config) {
	r.mu.Lock()
	r.applied = append(r.applied, c.ID)
	r.mu.Unlock()
}

func (r *recSink) snapshot() ([]string, []uint16) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...), append([]uint16(nil), r.applied...)
}

func (r *recSink) waitFor(t *testing.T, want ...string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got, _ := r.snapshot()
		if reflect.DeepEqual(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("pen actions:\n got %v\nwant %v", got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

var testTarget = Config{Display: tablet.Rect{Width: 1512, Height: 982}, Area: tablet.FullArea}

type rig struct {
	t      *testing.T
	sink   *recSink
	engine *Engine
	srv    *Server
	ctrlLn net.Listener
	inLn   net.Listener
}

func newRig(t *testing.T, mod func(*Server)) *rig {
	t.Helper()
	r := &rig{t: t, sink: &recSink{}}
	r.engine = NewEngine(r.sink, r.sink.apply)
	r.engine.ActivateTimeout = 100 * time.Millisecond
	go r.engine.Run()
	var err error
	if r.ctrlLn, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	if r.inLn, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	go ServeInputTCP(r.inLn, func(tok []byte) bool { return r.srv.InputAuthorized(tok) }, r.engine.Deliver)
	r.srv = &Server{
		Engine:       r.engine,
		Approve:      func(Hello, net.Addr, string) bool { return true },
		Target:       func() (Config, error) { return testTarget, nil },
		NowMicros:    func() int64 { return 42 },
		InputTCPPort: r.inLn.Addr().(*net.TCPAddr).Port,
		InputUDPPort: 1,
	}
	if mod != nil {
		mod(r.srv)
	}
	go r.srv.Serve(r.ctrlLn)
	t.Cleanup(func() {
		r.srv.Close()
		r.ctrlLn.Close()
		r.inLn.Close()
		r.engine.Close()
	})
	return r
}

// tab is the tablet side of a test connection.
type tab struct {
	t     *testing.T
	ctrl  net.Conn
	lines *bufio.Scanner
	input net.Conn
	sid   uint32
	seq   uint32
}

func (r *rig) dial(hello string) *tab {
	r.t.Helper()
	c, err := net.Dial("tcp", r.ctrlLn.Addr().String())
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { c.Close() })
	tb := &tab{t: r.t, ctrl: c, lines: bufio.NewScanner(c)}
	tb.sendLine(hello)
	return tb
}

func (tb *tab) sendLine(s string) {
	tb.t.Helper()
	if _, err := tb.ctrl.Write([]byte(s + "\n")); err != nil {
		tb.t.Fatal(err)
	}
}

// next returns the next non-heartbeat control message.
func (tb *tab) next() map[string]any {
	tb.t.Helper()
	tb.ctrl.SetReadDeadline(time.Now().Add(2 * time.Second))
	for tb.lines.Scan() {
		var m map[string]any
		if err := json.Unmarshal(tb.lines.Bytes(), &m); err != nil {
			tb.t.Fatalf("bad json %q", tb.lines.Text())
		}
		if m["type"] != "heartbeat" {
			return m
		}
	}
	tb.t.Fatalf("control closed: %v", tb.lines.Err())
	return nil
}

func (tb *tab) expectType(want string) map[string]any {
	tb.t.Helper()
	m := tb.next()
	if m["type"] != want {
		tb.t.Fatalf("got %v, want type %q", m, want)
	}
	return m
}

const helloV2 = `{"type":"hello","proto":2,"device":"SM-X916B","app":"0.1.0","panel":{"width":2960,"height":1848},"input":{"stylus":true}}`

// connect runs hello → session → ready → active and opens input TCP.
func (r *rig) connect() *tab {
	r.t.Helper()
	tb := r.dial(helloV2)
	m := tb.expectType("session")
	tb.sid = uint32(m["sessionId"].(float64))
	if m["mode"] != "tablet" {
		r.t.Fatalf("mode %v", m["mode"])
	}
	cfg := m["config"].(map[string]any)
	if cfg["configId"].(float64) != 1 || cfg["mapping"] != "absolute" {
		r.t.Fatalf("config %v", cfg)
	}
	target := cfg["target"].(map[string]any)
	if target["widthPt"].(float64) != 1512 || target["heightPt"].(float64) != 982 {
		r.t.Fatalf("target %v", target)
	}
	if _, ok := cfg["codec"]; ok {
		r.t.Fatal("tablet config must not carry video fields")
	}
	ports := m["inputPorts"].(map[string]any)
	in, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", int(ports["tcp"].(float64))))
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { in.Close() })
	tok, _ := base64.StdEncoding.DecodeString(m["inputToken"].(string))
	if len(tok) != InputTokenSize {
		r.t.Fatalf("input token %v", m["inputToken"])
	}
	in.Write(tok)
	tb.input = in
	tb.sendLine(`{"type":"ready","configId":1,"lastStateSeq":0}`)
	a := tb.expectType("active")
	if a["configId"].(float64) != 1 || a["inputReset"] != false {
		r.t.Fatalf("active %v", a)
	}
	return tb
}

func (tb *tab) state(cfg uint16, event byte, stroke uint32, contact bool) {
	tb.t.Helper()
	tb.seq++
	s := protov2.PenSample{StrokeID: stroke, SampleSeq: tb.seq, ToolType: protov2.ToolPen, X: 0.5, Y: 0.5}
	if contact {
		s.Flags = protov2.SampleContact
	}
	if _, err := tb.input.Write(protov2.MarshalPenState(tb.sid, cfg, event, tb.seq, s)); err != nil {
		tb.t.Fatal(err)
	}
}

func TestSessionPenFlow(t *testing.T) {
	r := newRig(t, nil)
	tb := r.connect()
	tb.state(1, protov2.PenProximityIn, 0, false)
	tb.state(1, protov2.PenDown, 1, true)
	tb.state(1, protov2.PenUp, 1, false)
	tb.state(1, protov2.PenProximityOut, 1, false)
	r.sink.waitFor(t, "in:0", "down:1", "up:1", "out:1")
	if _, applied := r.sink.snapshot(); !reflect.DeepEqual(applied, []uint16{1}) {
		t.Fatalf("applied %v", applied)
	}
}

func TestProtoMismatch(t *testing.T) {
	r := newRig(t, nil)
	tb := r.dial(`{"type":"hello","proto":1}`)
	if m := tb.expectType("error"); m["code"] != "proto_mismatch" {
		t.Fatalf("%v", m)
	}
}

func TestNotApproved(t *testing.T) {
	r := newRig(t, func(s *Server) { s.Approve = func(Hello, net.Addr, string) bool { return false } })
	tb := r.dial(helloV2)
	if m := tb.expectType("error"); m["code"] != "not_approved" {
		t.Fatalf("%v", m)
	}
	if r.engine.SessionID() != 0 {
		t.Fatal("session started without approval")
	}
}

func TestUnknownTypeAnswered(t *testing.T) {
	r := newRig(t, nil)
	tb := r.connect()
	tb.sendLine(`{"type":"frobnicate"}`)
	if m := tb.expectType("error"); m["code"] != "unknown_type" {
		t.Fatalf("%v", m)
	}
}

func TestHeartbeatStallReleasesThenTimesOut(t *testing.T) {
	r := newRig(t, func(s *Server) {
		s.HeartbeatTimeout = 200 * time.Millisecond
		s.DeadTimeout = 600 * time.Millisecond
	})
	tb := r.connect()
	sid := r.engine.SessionID()
	tb.state(1, protov2.PenDown, 1, true)
	r.sink.waitFor(t, "in:1", "down:1")
	// Say nothing on the control connection: a short silence only lets go of the pen.
	r.sink.waitFor(t, "in:1", "down:1", "cancel:1", "out:1")
	if r.engine.SessionID() != sid {
		t.Fatal("a short silence ended the session")
	}
	// A long one ends it, and the tablet is told why so it can reconnect.
	if m := tb.expectType("bye"); m["reason"] != "timeout" {
		t.Fatalf("%v", m)
	}
	if r.engine.SessionID() != 0 {
		t.Fatal("session still current")
	}
}

func TestByeEndsSession(t *testing.T) {
	r := newRig(t, nil)
	tb := r.connect()
	tb.state(1, protov2.PenDown, 1, true)
	r.sink.waitFor(t, "in:1", "down:1")
	tb.sendLine(`{"type":"bye","reason":"user"}`)
	r.sink.waitFor(t, "in:1", "down:1", "cancel:1", "out:1")
}

func TestReconfigureWaitsForStrokeEnd(t *testing.T) {
	r := newRig(t, nil)
	tb := r.connect()
	tb.state(1, protov2.PenDown, 1, true)
	r.sink.waitFor(t, "in:1", "down:1")

	cfg := testTarget
	cfg.Area = tablet.Area{X: 0, Y: 0, Width: 0.5, Height: 0.5}
	if err := r.srv.Reconfigure(cfg); err != nil {
		t.Fatal(err)
	}
	// No configure while the stroke is down.
	tb.ctrl.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	for tb.lines.Scan() {
		if !bytes.Contains(tb.lines.Bytes(), []byte(`"heartbeat"`)) {
			t.Fatalf("sent during stroke: %s", tb.lines.Text())
		}
	}
	tb.lines = bufio.NewScanner(tb.ctrl) // the deadline error is sticky

	tb.state(1, protov2.PenUp, 1, false)
	m := tb.expectType("configure")
	c := m["config"].(map[string]any)
	if c["configId"].(float64) != 2 || c["area"].(map[string]any)["width"].(float64) != 0.5 {
		t.Fatalf("configure %v", m)
	}
	if _, ok := m["inputPorts"]; ok {
		t.Fatal("configure must not carry inputPorts")
	}
	tb.sendLine(fmt.Sprintf(`{"type":"ready","configId":2,"lastStateSeq":%d}`, tb.seq))
	if a := tb.expectType("active"); a["configId"].(float64) != 2 || a["inputReset"] != false {
		t.Fatalf("active %v", a)
	}
	tb.state(2, protov2.PenDown, 2, true)
	r.sink.waitFor(t, "in:1", "down:1", "up:1", "down:2")
	if _, applied := r.sink.snapshot(); !reflect.DeepEqual(applied, []uint16{1, 2}) {
		t.Fatalf("applied %v", applied)
	}
}

func TestNewConnectionReplacesOld(t *testing.T) {
	r := newRig(t, nil)
	old := r.connect()
	old.state(1, protov2.PenDown, 1, true)
	r.sink.waitFor(t, "in:1", "down:1")
	fresh := r.connect()
	if fresh.sid == old.sid {
		t.Fatal("session id reused")
	}
	old.expectType("bye")
	r.sink.waitFor(t, "in:1", "down:1", "cancel:1", "out:1")
	// Input of the old session is dropped.
	old.state(1, protov2.PenDown, 2, true)
	fresh.state(1, protov2.PenDown, 1, true)
	r.sink.waitFor(t, "in:1", "down:1", "cancel:1", "out:1", "in:1", "down:1")
}

func TestActivateWaitsForLastStateSeq(t *testing.T) {
	sink := &recSink{}
	e := NewEngine(sink, sink.apply)
	go e.Run()
	defer e.Close()
	e.Start(9)

	done := make(chan bool, 1)
	go func() {
		reset, err := e.Activate(context.Background(), 9, Config{ID: 2}, 2)
		if err != nil {
			t.Error(err)
		}
		done <- reset
	}()
	time.Sleep(20 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("activated before lastStateSeq arrived")
	default:
	}
	up := protov2.Message{Header: protov2.InputHeader{MsgType: protov2.MsgPenState, SessionID: 9, ConfigID: 1}, Event: protov2.PenUp, StateSeq: 1}
	e.Deliver(up)
	up.StateSeq = 2
	e.Deliver(up)
	if reset := <-done; reset {
		t.Fatal("unexpected input reset")
	}
	if _, applied := sink.snapshot(); !reflect.DeepEqual(applied, []uint16{2}) {
		t.Fatalf("applied %v", applied)
	}
}

func TestActivateTimeoutResets(t *testing.T) {
	sink := &recSink{}
	e := NewEngine(sink, sink.apply)
	e.ActivateTimeout = 50 * time.Millisecond
	go e.Run()
	defer e.Close()
	e.Start(9)
	start := time.Now()
	reset, err := e.Activate(context.Background(), 9, Config{ID: 1}, 7)
	if err != nil || !reset {
		t.Fatalf("reset=%v err=%v", reset, err)
	}
	if d := time.Since(start); d < 45*time.Millisecond || d > time.Second {
		t.Fatalf("timeout after %v", d)
	}
}

func TestImplicitDownFiresWithoutInput(t *testing.T) {
	// The engine must wake for the 8 ms down wait on its own.
	sink := &recSink{}
	e := NewEngine(sink, sink.apply)
	go e.Run()
	defer e.Close()
	e.Start(9)
	if _, err := e.Activate(context.Background(), 9, Config{ID: 1}, 0); err != nil {
		t.Fatal(err)
	}
	s := protov2.PenSample{StrokeID: 1, SampleSeq: 1, Flags: protov2.SampleContact, ToolType: protov2.ToolPen}
	e.Deliver(protov2.Message{Header: protov2.InputHeader{MsgType: protov2.MsgPenSamples, SessionID: 9, ConfigID: 1}, Samples: []protov2.PenSample{s}})
	sink.waitFor(t, "in:1", "down:1")
}

func TestReadInputStreamSkipsUnknownType(t *testing.T) {
	var buf bytes.Buffer
	touch := protov2.MarshalInputReset(5, 1)
	touch[1] = 0x20 // a type this build does not know
	buf.Write(touch)
	buf.Write(protov2.MarshalInputReset(5, 1))
	var got []byte
	if err := ReadInputStream(&buf, func(m protov2.Message) { got = append(got, m.Header.MsgType) }); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []byte{protov2.MsgInputReset}) {
		t.Fatalf("got %v", got)
	}
	bad := bytes.NewReader([]byte{9, 1, 0, 12})
	if err := ReadInputStream(bad, func(protov2.Message) {}); err == nil {
		t.Fatal("bad version accepted")
	}
}

func TestUDPTimePing(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	clock := int64(1000)
	var mu sync.Mutex
	now := func() int64 { mu.Lock(); defer mu.Unlock(); clock += 5; return clock }
	go ServeInputUDP(pc, func() uint32 { return 9 }, now, nil)

	c, err := net.Dial("udp", pc.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write(protov2.MarshalTimePing(8, 1, 111)) // other session: no reply
	c.Write(protov2.MarshalTimePing(9, 1, 222))
	b := make([]byte, 64)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := c.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	m, err := protov2.UnmarshalInput(b[:n])
	if err != nil || m.Header.MsgType != protov2.MsgTimePong {
		t.Fatalf("%v %+v", err, m)
	}
	if m.T1 != 222 || m.T2 <= 1000 || m.T3 <= m.T2 || m.Header.SessionID != 9 {
		t.Fatalf("pong %+v", m)
	}
}

type touchRec struct {
	recSink
	touches []byte
	resets  int
}

func (r *touchRec) Touch(t protov2.Touch) {
	r.mu.Lock()
	r.touches = append(r.touches, t.Action)
	r.mu.Unlock()
}
func (r *touchRec) TouchReset() { r.mu.Lock(); r.resets++; r.mu.Unlock() }

func TestEngineRoutesTouch(t *testing.T) {
	sink := &touchRec{}
	e := NewEngine(sink, nil)
	go e.Run()
	defer e.Close()
	e.Start(9)
	if _, err := e.Activate(context.Background(), 9, Config{ID: 1}, 0); err != nil {
		t.Fatal(err)
	}
	msg := func(cfg uint16, a byte) protov2.Message {
		return protov2.Message{Header: protov2.InputHeader{MsgType: protov2.MsgTouch, SessionID: 9, ConfigID: cfg},
			Touch: protov2.Touch{Action: a}}
	}
	sink.mu.Lock()
	sink.resets = 0 // Start released any earlier session's finger
	sink.mu.Unlock()
	e.Deliver(msg(1, protov2.TouchLeftDown))
	e.Deliver(msg(2, protov2.TouchLeftDrag)) // stale config: dropped
	e.Deliver(msg(2, protov2.TouchLeftUp))   // stale config: still releases
	e.Deliver(protov2.Message{Header: protov2.InputHeader{MsgType: protov2.MsgTouch, SessionID: 8, ConfigID: 1},
		Touch: protov2.Touch{Action: protov2.TouchLeftDown}}) // other session
	e.call(func() {}) // wait until the engine handled them
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if !reflect.DeepEqual(sink.touches, []byte{protov2.TouchLeftDown}) || sink.resets != 1 {
		t.Errorf("touches %v resets %d", sink.touches, sink.resets)
	}
}

func TestInputShareControlFlow(t *testing.T) {
	// Unavailable when callback is not wired.
	rNoHandler := newRig(t, nil)
	tbErr := rNoHandler.dial(`{"type":"hello","proto":2,"device":"SM-X910","mode":"inputshare"}`)
	if m := tbErr.expectType("error"); m["code"] != "unsupported_config" {
		t.Fatalf("unexpected error: %v", m)
	}

	var cmds []string
	var cmdsMu sync.Mutex
	r := newRig(t, func(s *Server) {
		s.OnInputShare = func(_ context.Context, h Hello, _ net.Addr, cmd string) InputShareReply {
			cmdsMu.Lock()
			cmds = append(cmds, h.Device+":"+cmd)
			cmdsMu.Unlock()
			if cmd == "stop" {
				return InputShareReply{State: "stopped", Status: "중지됨"}
			}
			return InputShareReply{State: "ready", Status: "준비됨", DeviceLabel: "SM_X910"}
		}
	})

	// Existing session should be replaced before starting Input Share.
	existing := r.connect()
	tb := r.dial(`{"type":"hello","proto":2,"device":"SM-X910","mode":"inputshare"}`)
	if bye := existing.expectType("bye"); bye["reason"] != "replaced" {
		t.Fatalf("expected old session replaced, got %v", bye)
	}
	first := tb.expectType("inputShare")
	if first["state"] != "ready" || first["deviceLabel"] != "SM_X910" {
		t.Fatalf("unexpected first reply: %v", first)
	}
	tb.sendLine(`{"type":"inputShareCommand","command":"status"}`)
	if st := tb.expectType("inputShare"); st["state"] != "ready" {
		t.Fatalf("unexpected status reply: %v", st)
	}
	tb.sendLine(`{"type":"inputShareCommand","command":"stop"}`)
	if stopped := tb.expectType("inputShare"); stopped["state"] != "stopped" {
		t.Fatalf("unexpected stop reply: %v", stopped)
	}
	tb.sendLine(`{"type":"bye","reason":"done"}`)

	cmdsMu.Lock()
	defer cmdsMu.Unlock()
	if !reflect.DeepEqual(cmds, []string{"SM-X910:start", "SM-X910:status", "SM-X910:stop"}) {
		t.Fatalf("commands %v", cmds)
	}
}

func TestInputShareDirectHandoff(t *testing.T) {
	var seen []string
	var mu sync.Mutex
	r := newRig(t, func(s *Server) {
		s.OnInputShare = func(_ context.Context, h Hello, _ net.Addr, cmd string) InputShareReply {
			mu.Lock()
			if h.InputShareDirect != nil {
				seen = append(seen, cmd+":"+h.InputShareDirect.Token)
			} else {
				seen = append(seen, cmd+":none")
			}
			mu.Unlock()
			return InputShareReply{State: "ready", Status: "준비됨", DeviceLabel: "SM-X910"}
		}
	})

	// Initial hello without direct token (e.g., before pairing), followed by post-pair inputShareCommand carrying short-lived token.
	tb := r.dial(`{"type":"hello","proto":2,"device":"SM-X910","mode":"inputshare"}`)
	tb.expectType("inputShare")
	tb.sendLine(`{"type":"inputShareCommand","command":"start","inputShareDirect":{"port":19444,"fingerprint":"abcd","token":"tok123"}}`)
	tb.expectType("inputShare")
	tb.sendLine(`{"type":"bye","reason":"done"}`)

	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(seen, []string{"start:none", "start:tok123"}) {
		t.Fatalf("unexpected direct handoff sequence: %v", seen)
	}
}
