package session

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
	"time"
)

// Hello is the tablet's first control message (6.2). Only the fields the
// tablet mode uses are decoded; unknown fields are ignored.
type Hello struct {
	Type   string `json:"type"`
	Proto  int    `json:"proto"`
	Device string `json:"device"`
	App    string `json:"app"`
	Panel  struct {
		Width          int   `json:"width"`
		Height         int   `json:"height"`
		RefreshRates   []int `json:"refreshRates"`
		CurrentRefresh int   `json:"currentRefresh"`
	} `json:"panel"`
	Input struct {
		Stylus   bool `json:"stylus"`
		Pressure bool `json:"pressure"`
		Tilt     bool `json:"tilt"`
		Hover    bool `json:"hover"`
		Buttons  int  `json:"buttons"`
	} `json:"input"`
}

type rectJSON struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type targetJSON struct {
	WidthPt  float64 `json:"widthPt"`
	HeightPt float64 `json:"heightPt"`
	Rotation int     `json:"rotation"`
}

type configJSON struct {
	ConfigID uint16     `json:"configId"`
	Target   targetJSON `json:"target"`
	Area     rectJSON   `json:"area"`
	Mapping  string     `json:"mapping"`
}

type portsJSON struct {
	TCP int `json:"tcp"`
	UDP int `json:"udp"`
}

// sessionMsg is `session`, or `configure` when InputPorts is nil (6.3).
type sessionMsg struct {
	Type       string     `json:"type"`
	SessionID  uint32     `json:"sessionId"`
	Mode       string     `json:"mode"`
	InputPorts *portsJSON `json:"inputPorts,omitempty"`
	Config     configJSON `json:"config"`
}

type incoming struct {
	Type         string `json:"type"`
	ConfigID     uint16 `json:"configId"`
	LastStateSeq uint32 `json:"lastStateSeq"`
	Code         string `json:"code"`
	Message      string `json:"message"`
	Reason       string `json:"reason"`
}

func configMsg(c Config) configJSON {
	return configJSON{
		ConfigID: c.ID,
		Target:   targetJSON{WidthPt: c.Display.Width, HeightPt: c.Display.Height, Rotation: c.Rotation},
		Area:     rectJSON{X: c.Area.X, Y: c.Area.Y, Width: c.Area.Width, Height: c.Area.Height},
		Mapping:  "absolute",
	}
}

// nextConfigID wraps 65535 to 1; 0 means "no config" (section 2).
func nextConfigID(id uint16) uint16 {
	if id == 0xFFFF {
		return 1
	}
	return id + 1
}

// Server is the v2 control server for pen-tablet mode. One tablet session
// is active at a time; an approved new connection replaces the old one.
type Server struct {
	Engine *Engine
	// Approve is asked after hello and before a session starts (section 7:
	// plaintext sessions need approval on the Mac). It may block.
	Approve func(h Hello, remote net.Addr) bool
	// Target returns the current tablet target; Config.ID is ignored.
	Target func() (Config, error)
	// NowMicros is the monotonic clock for heartbeat `t`.
	NowMicros func() int64

	InputTCPPort, InputUDPPort int

	HandshakeTimeout  time.Duration // hello and first ready, default 10 s
	HeartbeatInterval time.Duration // default 1 s
	HeartbeatTimeout  time.Duration // default 3 s

	mu      sync.Mutex
	cur     *conn
	nextSID uint32
	closed  bool
}

// ErrNoConnection is returned by Reconfigure when no tablet is connected.
var ErrNoConnection = errors.New("session: no tablet connected")

// Serve accepts control connections until ln is closed.
func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	if s.nextSID == 0 {
		var b [4]byte
		rand.Read(b[:])
		s.nextSID = binary.BigEndian.Uint32(b[:])
	}
	s.mu.Unlock()
	for {
		nc, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go s.handle(nc)
	}
}

// Close says bye to the connected tablet and ends its session.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	c := s.cur
	s.mu.Unlock()
	if c != nil {
		c.closeWith("shutdown")
		<-c.finished
	}
}

// Reconfigure sends a new target or area to the connected tablet. It is
// sent once no stroke is down and becomes active after the switch
// handshake (6.1, 6.3).
func (s *Server) Reconfigure(cfg Config) error {
	s.mu.Lock()
	c := s.cur
	s.mu.Unlock()
	if c == nil {
		return ErrNoConnection
	}
	select {
	case c.reconf <- cfg:
		return nil
	case <-c.ctx.Done():
		return ErrNoConnection
	}
}

func (s *Server) timeouts() (hs, hbi, hbt time.Duration) {
	hs, hbi, hbt = s.HandshakeTimeout, s.HeartbeatInterval, s.HeartbeatTimeout
	if hs == 0 {
		hs = 10 * time.Second
	}
	if hbi == 0 {
		hbi = time.Second
	}
	if hbt == 0 {
		hbt = 3 * time.Second
	}
	return
}

type conn struct {
	s        *Server
	nc       net.Conn
	wmu      sync.Mutex
	sid      uint32
	ctx      context.Context
	cancel   context.CancelFunc
	reconf   chan Config
	finished chan struct{}
	once     sync.Once
}

func (c *conn) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.nc.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, err = c.nc.Write(b)
	return err
}

func (c *conn) sendError(code, msg string) {
	c.send(map[string]string{"type": "error", "code": code, "message": msg})
}

func (c *conn) closeWith(reason string) {
	c.once.Do(func() {
		c.send(map[string]string{"type": "bye", "reason": reason})
		c.nc.Close()
		c.cancel()
	})
}

func (s *Server) handle(nc net.Conn) {
	hs, _, _ := s.timeouts()
	ctx, cancel := context.WithCancel(context.Background())
	c := &conn{s: s, nc: nc, ctx: ctx, cancel: cancel, reconf: make(chan Config, 1), finished: make(chan struct{})}
	defer close(c.finished)
	defer c.closeWith("closed")

	sc := bufio.NewScanner(nc)
	sc.Buffer(make([]byte, 4096), 64*1024)
	nc.SetReadDeadline(time.Now().Add(hs))
	if !sc.Scan() {
		return
	}
	var h Hello
	if err := json.Unmarshal(sc.Bytes(), &h); err != nil || h.Type != "hello" {
		c.sendError("unexpected", "hello expected")
		return
	}
	if h.Proto != 2 {
		c.sendError("proto_mismatch", fmt.Sprintf("server speaks proto 2, got %d", h.Proto))
		return
	}
	log.Printf("control: hello from %s (%s, app %s, panel %dx%d)", nc.RemoteAddr(), h.Device, h.App, h.Panel.Width, h.Panel.Height)
	nc.SetReadDeadline(time.Time{})
	if s.Approve != nil && !s.Approve(h, nc.RemoteAddr()) {
		c.sendError("not_approved", "connection was not approved on the Mac")
		return
	}
	cfg, err := s.Target()
	if err != nil {
		c.sendError("unsupported_config", err.Error())
		return
	}
	cfg.ID = 1
	if !s.install(c) {
		return
	}
	defer s.remove(c)

	s.Engine.Start(c.sid)
	defer s.Engine.End(c.sid)
	err = c.send(sessionMsg{Type: "session", SessionID: c.sid, Mode: "tablet",
		InputPorts: &portsJSON{TCP: s.InputTCPPort, UDP: s.InputUDPPort}, Config: configMsg(cfg)})
	if err != nil {
		return
	}
	log.Printf("control: session %d started", c.sid)
	c.run(sc, cfg)
	log.Printf("control: session %d ended", c.sid)
}

func (s *Server) install(c *conn) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	old := s.cur
	s.nextSID++
	if s.nextSID == 0 {
		s.nextSID = 1
	}
	c.sid = s.nextSID
	s.cur = c
	s.mu.Unlock()
	if old != nil {
		old.closeWith("replaced")
	}
	return true
}

func (s *Server) remove(c *conn) {
	s.mu.Lock()
	if s.cur == c {
		s.cur = nil
	}
	s.mu.Unlock()
}

// run is the session loop. pending is the config sent in session or
// configure that waits for ready.
func (c *conn) run(sc *bufio.Scanner, first Config) {
	s := c.s
	hs, hbi, hbt := s.timeouts()

	lines := make(chan []byte, 16)
	go func() {
		defer close(lines)
		for sc.Scan() {
			b := append([]byte(nil), sc.Bytes()...)
			select {
			case lines <- b:
			case <-c.ctx.Done():
				return
			}
		}
	}()

	pending := &first
	initial := true
	var active Config
	var queued *Config
	idleDone := make(chan Config, 1)
	waitingIdle := false

	heartbeat := time.NewTicker(hbi)
	defer heartbeat.Stop()
	alive := time.NewTimer(hs) // first ready must come within the handshake timeout
	defer alive.Stop()

	startConfigure := func(cfg Config) {
		waitingIdle = true
		go func() {
			if err := s.Engine.WaitIdle(c.ctx, c.sid); err == nil {
				idleDone <- cfg
			}
		}()
	}

	for {
		select {
		case b, ok := <-lines:
			if !ok {
				return
			}
			alive.Reset(hbt)
			var m incoming
			if err := json.Unmarshal(b, &m); err != nil {
				c.sendError("bad_json", err.Error())
				continue
			}
			switch m.Type {
			case "ready":
				if pending == nil || m.ConfigID != pending.ID {
					log.Printf("control: ignoring ready for config %d", m.ConfigID)
					continue
				}
				reset, err := s.Engine.Activate(c.ctx, c.sid, *pending, m.LastStateSeq)
				if err != nil {
					return
				}
				if err := c.send(map[string]any{"type": "active", "configId": pending.ID, "inputReset": reset}); err != nil {
					return
				}
				if reset {
					log.Printf("control: config %d active after timeout (input reset)", pending.ID)
				}
				active, pending, initial = *pending, nil, false
				if queued != nil {
					cfg := *queued
					queued = nil
					startConfigure(cfg)
				}
			case "heartbeat", "stats", "keyframeRequest":
			case "bye":
				log.Printf("control: tablet said bye (%s)", m.Reason)
				return
			case "error":
				log.Printf("control: tablet error %s: %s", m.Code, m.Message)
				if pending != nil {
					if initial {
						return
					}
					pending = nil // the tablet keeps the previous config
				}
			default:
				c.sendError("unknown_type", m.Type)
			}
		case cfg := <-c.reconf:
			if waitingIdle || pending != nil {
				queued = &cfg
				continue
			}
			startConfigure(cfg)
		case cfg := <-idleDone:
			waitingIdle = false
			cfg.ID = nextConfigID(active.ID)
			if err := c.send(sessionMsg{Type: "configure", SessionID: c.sid, Mode: "tablet", Config: configMsg(cfg)}); err != nil {
				return
			}
			pending = &cfg
		case <-heartbeat.C:
			var t int64
			if s.NowMicros != nil {
				t = s.NowMicros()
			}
			if err := c.send(map[string]any{"type": "heartbeat", "t": t}); err != nil {
				return
			}
		case <-alive.C:
			log.Printf("control: session %d timed out", c.sid)
			return
		case <-c.ctx.Done():
			return
		}
	}
}
