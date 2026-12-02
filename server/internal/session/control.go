package session

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
	"time"

	"github.com/luke/android-mac/server/internal/pairing"
	"github.com/luke/android-mac/server/internal/video"
)

// InputShareDirectInfo carries the tablet's direct TLS 1.3 input-share endpoint
// (hosted by the Android client with Shizuku Binder worker) over the already-authenticated
// MacTab control channel.
type InputShareDirectInfo struct {
	Port              int    `json:"port"`
	Fingerprint       string `json:"fingerprint"`
	ServerFingerprint string `json:"serverFingerprint,omitempty"`
	Token             string `json:"token"`
}

// Hello is the tablet's first control message (6.2). Unknown fields are
// ignored. Refresh rates are floats: Android reports values like 120.00001.
type Hello struct {
	PeerFingerprint  string                `json:"-"`
	Type             string                `json:"type"`
	Proto            int                   `json:"proto"`
	Device           string                `json:"device"`
	App              string                `json:"app"`
	Mode             string                `json:"mode,omitempty"`
	InputShareAction string                `json:"inputShareAction,omitempty"`
	InputShareDirect *InputShareDirectInfo `json:"inputShareDirect,omitempty"`
	Panel            struct {
		Width          int       `json:"width"`
		Height         int       `json:"height"`
		RefreshRates   []float64 `json:"refreshRates"`
		CurrentRefresh float64   `json:"currentRefresh"`
	} `json:"panel"`
	Decoders  []video.Decoder `json:"decoders"`
	// PairCommit is the tablet's commitment to its pairing nonce (6.5).
	PairCommit []byte `json:"pairCommit,omitempty"`
	// PairRequest asks for pairing even if the Mac trusts this tablet: the
	// tablet does not trust the Mac's certificate.
	PairRequest bool `json:"pairRequest,omitempty"`
	VideoPort int             `json:"videoPort"`
	Input     struct {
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
	Rotation *int    `json:"rotation,omitempty"`
}

type colorJSON struct {
	Primaries string `json:"primaries"`
	Transfer  string `json:"transfer"`
	Matrix    string `json:"matrix"`
	Range     string `json:"range"`
}

// configJSON carries either the tablet fields (area, mapping) or the
// video fields (codec … content), never both (6.3).
type configJSON struct {
	ConfigID uint16     `json:"configId"`
	Codec    string     `json:"codec,omitempty"`
	Profile  string     `json:"profile,omitempty"`
	Level    string     `json:"level,omitempty"`
	Width    int        `json:"width,omitempty"`
	Height   int        `json:"height,omitempty"`
	FPS      int        `json:"fps,omitempty"`
	Bitrate  int        `json:"bitrate,omitempty"`
	Color    *colorJSON `json:"color,omitempty"`
	Rotation *int       `json:"rotation,omitempty"`
	Content  *rectJSON  `json:"content,omitempty"`
	Target   targetJSON `json:"target"`
	Area     *rectJSON  `json:"area,omitempty"`
	Mapping  string     `json:"mapping,omitempty"`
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
	// InputToken must be the first bytes on the input TCP connection (4.1).
	InputToken []byte `json:"inputToken,omitempty"`
	Config     configJSON `json:"config"`
}

type incoming struct {
	Type             string                `json:"type"`
	Command          string                `json:"command"`
	InputShareDirect *InputShareDirectInfo `json:"inputShareDirect,omitempty"`
	ConfigID         uint16                `json:"configId"`
	LastStateSeq uint32 `json:"lastStateSeq"`
	LastGoodID   uint32 `json:"lastGoodFrameId"`
	Code         string `json:"code"`
	Message      string `json:"message"`
	Reason       string `json:"reason"`
	Portrait     bool   `json:"portrait"`
}

func configMsg(c Config) configJSON {
	rot := c.Rotation
	if v := c.Video; v != nil && c.mode() != "tablet" {
		// Rotation sits at config level in video modes (6.3 example).
		return configJSON{
			ConfigID: c.ID, Codec: v.Codec, Profile: v.Profile, Level: v.Level,
			Width: v.Width, Height: v.Height, FPS: v.FPS, Bitrate: v.Bitrate,
			Color:    &colorJSON{Primaries: "bt709", Transfer: "bt709", Matrix: "bt709", Range: "limited"},
			Rotation: &rot,
			Content:  &rectJSON{X: v.Content.X, Y: v.Content.Y, Width: v.Content.Width, Height: v.Content.Height},
			Target:   targetJSON{WidthPt: c.Display.Width, HeightPt: c.Display.Height},
		}
	}
	return configJSON{
		ConfigID: c.ID,
		Target:   targetJSON{WidthPt: c.Display.Width, HeightPt: c.Display.Height, Rotation: &rot},
		Area:     &rectJSON{X: c.Area.X, Y: c.Area.Y, Width: c.Area.Width, Height: c.Area.Height},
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

// Display serves one session in a video mode: it owns the virtual
// monitor, capture and video sender for that tablet.
type Display interface {
	// Config is the first config of the session; its ID is ignored.
	Config() Config
	// Activated is called after `active` for cfg has been sent; video for
	// cfg starts with an IDR from here (3.3, 6.3). It must not block.
	Activated(sessionID uint32, cfg Config)
	// KeyframeRequest forwards the tablet's request for the active config.
	// The display coalesces requests (6.4).
	KeyframeRequest()
	// Close stops video and removes the virtual monitor (6.4 bye).
	Close()
}

// InputShareReply describes the state of the standalone Mac Input Share
// helper returned to a tablet connecting with Mode == "inputshare".
type InputShareReply struct {
	Transport       string `json:"transport,omitempty"`
	TransportReason string `json:"transportReason,omitempty"`
	State           string `json:"state"`
	Status          string `json:"status,omitempty"`
	DeviceLabel     string `json:"deviceLabel,omitempty"`
	Message         string `json:"message,omitempty"`
}

// Server is the v2 control server. One tablet session is active at a
// time; an approved new connection replaces the old one.
type Server struct {
	Engine *Engine
	// Approve is asked after hello and before a session starts. With TLS it
	// is asked only while pairing an unknown tablet, with the 6-digit code
	// the tablet also shows (6.5); without TLS it is asked for every
	// connection with an empty code. It may block.
	Approve func(h Hello, remote net.Addr, code string) bool
	// TLS, if set, makes the control channel TLS and enables pairing; Pairs
	// then holds the paired tablets.
	TLS   *tls.Config
	Pairs *pairing.Store
	// Target returns the current tablet target; Config.ID is ignored. It
	// is used when Open is nil.
	Target func() (Config, error)
	// Open, if set, creates the Display that serves an approved tablet
	// (extend mode). An error is sent to the tablet as unsupported_config,
	// except ErrTabletMode, which serves this connection with Target instead.
	Open func(h Hello, remote net.Addr) (Display, error)
	// OnSession, if set, is told when a session starts and ends.
	OnSession func(device string, started bool)
	// OnInputShare, if set, handles control connections whose hello requests
	// Mode == "inputshare" instead of a video or pen tablet session.
	OnInputShare func(ctx context.Context, h Hello, remote net.Addr, command string) InputShareReply
	// NowMicros is the monotonic clock for heartbeat `t`.
	NowMicros func() int64

	InputTCPPort, InputUDPPort int

	HandshakeTimeout  time.Duration // hello and first ready, default 10 s
	HeartbeatInterval time.Duration // default 1 s
	HeartbeatTimeout  time.Duration // default 3 s: silence that releases pressed input
	DeadTimeout       time.Duration // default 10 s: silence that ends the session

	mu      sync.Mutex
	cur     *conn
	nextSID uint32
	closed  bool

	uplink uplinkWatch
}

// NotePing is told of each clock ping of session sid (ServeInputUDP's onPing). It
// only feeds the uplink gap log: the 3 s input release and the 10 s end still
// follow the control connection, which carries the input path's fate (see run).
func (s *Server) NotePing(sid uint32) {
	if line := s.uplink.note(pathUDP, sid, time.Now()); line != "" {
		log.Printf("control: session %d: %s", sid, line)
	}
}

// ErrTabletMode, returned by Open, serves the connection as a pen tablet.
var ErrTabletMode = errors.New("session: tablet mode")

// Disconnect ends the current tablet session, if any.
func (s *Server) Disconnect() {
	s.mu.Lock()
	c := s.cur
	s.mu.Unlock()
	if c != nil {
		c.closeWith("disconnected on the Mac")
	}
}

// Reconnect ends the current session with bye reason "reconnect"; the tablet
// connects again at once (a mode change on the Mac needs a new session).
func (s *Server) Reconnect() {
	s.mu.Lock()
	c := s.cur
	s.mu.Unlock()
	if c != nil {
		c.closeWith("reconnect")
	}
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

func (s *Server) deadTimeout() time.Duration {
	if s.DeadTimeout == 0 {
		return 10 * time.Second
	}
	return s.DeadTimeout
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
	display  Display // nil in tablet mode
	once     sync.Once
	token    []byte // input TCP token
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

	var tabFP string
	if s.TLS != nil {
		tc := tls.Server(nc, s.TLS)
		tc.SetDeadline(time.Now().Add(hs))
		if err := tc.Handshake(); err != nil {
			log.Printf("control: TLS with %s failed: %v", nc.RemoteAddr(), err)
			nc.Close()
			return
		}
		tc.SetDeadline(time.Time{})
		tabFP = pairing.Fingerprint(tc.ConnectionState().PeerCertificates[0].Raw)
		nc, c.nc = tc, tc
	}
	sc := bufio.NewScanner(nc)
	sc.Buffer(make([]byte, 4096), 64*1024)
	nc.SetReadDeadline(time.Now().Add(hs))
	if !sc.Scan() {
		return
	}
	var h Hello
	if err := json.Unmarshal(sc.Bytes(), &h); err != nil || (h.Type != "hello" && h.Type != "inputShareRecovery") {
		c.sendError("unexpected", "hello expected")
		return
	}
	if h.Proto != 2 {
		c.sendError("proto_mismatch", fmt.Sprintf("server speaks proto 2, got %d", h.Proto))
		return
	}
	h.PeerFingerprint = tabFP
	// A background renewal must never replace a display or interactive control session.
	if h.Type == "inputShareRecovery" {
		if s.TLS == nil || s.Pairs == nil || !s.Pairs.Contains(tabFP) || s.OnInputShare == nil ||
			h.InputShareDirect == nil || h.InputShareDirect.Fingerprint != tabFP {
			c.sendError("not_approved", "paired input-share tablet required")
			return
		}
		reply := s.OnInputShare(ctx, h, nc.RemoteAddr(), "recover")
		_ = c.send(map[string]string{"type": "inputShareRecovery", "state": reply.State})
		return
	}
	log.Printf("control: hello from %s (%s, app %s, panel %dx%d)", nc.RemoteAddr(), h.Device, h.App, h.Panel.Width, h.Panel.Height)
	nc.SetReadDeadline(time.Time{})
	switch {
	case s.TLS != nil && !h.PairRequest && s.Pairs.Trusted(tabFP):
		log.Printf("control: paired tablet %s…", tabFP[:12])
	case s.TLS != nil:
		if !c.pair(sc, h, tabFP) {
			return
		}
	case s.Approve != nil && !s.Approve(h, nc.RemoteAddr(), ""):
		c.sendError("not_approved", "connection was not approved on the Mac")
		return
	}
	if h.Mode == "inputshare" {
		if s.OnInputShare == nil {
			c.sendError("unsupported_config", "input share is not available")
			return
		}
		if !s.install(c) {
			return
		}
		defer s.remove(c)
		c.runInputShare(sc, h)
		return
	}
	c.token = make([]byte, 16)
	rand.Read(c.token)
	if !s.install(c) {
		return
	}
	defer s.remove(c)
	var (
		cfg Config
		err error
	)
	if s.Open != nil {
		// install waited for a replaced session to finish, so its virtual
		// monitor is gone before a new one is created.
		c.display, err = s.Open(h, nc.RemoteAddr())
		if errors.Is(err, ErrTabletMode) {
			c.display = nil
			cfg, err = s.Target()
		} else if err == nil {
			defer c.display.Close()
			if r, ok := c.display.(Reconfigurable); ok {
				r.SetReconfigure(func(cfg Config) {
					select {
					case c.reconf <- cfg:
					case <-c.ctx.Done():
					}
				})
			}
			cfg = c.display.Config()
		}
	} else {
		cfg, err = s.Target()
	}
	if err != nil {
		log.Printf("control: cannot serve %s: %v", nc.RemoteAddr(), err)
		c.sendError("unsupported_config", err.Error())
		return
	}
	cfg.ID = 1

	s.Engine.Start(c.sid)
	defer s.Engine.End(c.sid)
	err = c.send(sessionMsg{Type: "session", SessionID: c.sid, Mode: cfg.mode(),
		InputPorts: &portsJSON{TCP: s.InputTCPPort, UDP: s.InputUDPPort}, InputToken: c.token, Config: configMsg(cfg)})
	if err != nil {
		return
	}
	log.Printf("control: session %d started", c.sid)
	if s.OnSession != nil {
		s.OnSession(h.Device, true)
		defer s.OnSession(h.Device, false)
	}
	c.run(sc, cfg)
	log.Printf("control: session %d ended", c.sid)
}

// pair runs 6.5 for a tablet whose certificate is not paired: nonce exchange,
// then the same code is confirmed on the Mac (Approve) and on the tablet.
func (c *conn) pair(sc *bufio.Scanner, h Hello, tabFP string) bool {
	s := c.s
	hs, _, _ := s.timeouts()
	fail := func(code, msg string) bool {
		log.Printf("control: pairing with %s failed: %s", c.nc.RemoteAddr(), msg)
		c.sendError(code, msg)
		return false
	}
	if len(h.PairCommit) == 0 {
		return fail("not_paired", "this tablet is not paired and sent no pairing commitment")
	}
	macNonce := make([]byte, pairing.NonceSize)
	rand.Read(macNonce)
	if c.send(map[string]any{"type": "pair", "nonce": macNonce}) != nil {
		return false
	}
	read := func(timeout time.Duration) (incomingPair, bool) {
		c.nc.SetReadDeadline(time.Now().Add(timeout))
		defer c.nc.SetReadDeadline(time.Time{})
		var m incomingPair
		if !sc.Scan() || json.Unmarshal(sc.Bytes(), &m) != nil {
			return m, false
		}
		return m, true
	}
	m, ok := read(hs)
	if !ok || m.Type != "pairReveal" {
		return fail("unexpected", "pairReveal expected")
	}
	if subtle.ConstantTimeCompare(pairing.Commit(m.Nonce), h.PairCommit) != 1 {
		return fail("pair_failed", "pairing nonce does not match its commitment")
	}
	macFP := pairing.Fingerprint(s.TLS.Certificates[0].Certificate[0])
	code, err := pairing.Code(macFP, tabFP, macNonce, m.Nonce)
	if err != nil {
		return fail("pair_failed", err.Error())
	}
	log.Printf("control: pairing %s (%s), code %s", h.Device, c.nc.RemoteAddr(), code)
	// The tablet's answer is read while the Mac's user decides.
	answer := make(chan incomingPair, 1)
	go func() {
		m, ok := read(2 * time.Minute)
		if !ok {
			m.Type = ""
		}
		answer <- m
	}()
	if s.Approve == nil || !s.Approve(h, c.nc.RemoteAddr(), code) {
		return fail("not_approved", "pairing was not approved on the Mac")
	}
	select {
	case m = <-answer:
	case <-c.ctx.Done():
		return false
	}
	if m.Type != "pairConfirm" || !m.Accept {
		return fail("not_approved", "pairing was not confirmed on the tablet")
	}
	s.Pairs.Add(tabFP, h.Device)
	log.Printf("control: paired %s (%s…)", h.Device, tabFP[:12])
	return c.send(map[string]string{"type": "paired"}) == nil
}

type incomingPair struct {
	Type   string `json:"type"`
	Nonce  []byte `json:"nonce"`
	Accept bool   `json:"accept"`
}

// InputAuthorized reports whether token is the current session's input token
// (4.1). Input connections that fail it are closed.
func (s *Server) InputAuthorized(token []byte) bool {
	s.mu.Lock()
	c := s.cur
	s.mu.Unlock()
	return c != nil && len(c.token) > 0 && subtle.ConstantTimeCompare(c.token, token) == 1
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
		<-old.finished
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
	statsSeen := 0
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
	// Wi-Fi can drop the tablet's uplink for a few seconds while the Mac's messages
	// still arrive (seen on a phone hotspot). A short silence only releases pressed
	// input, as a lost up would leave it held; the session ends after a long one.
	dead := s.deadTimeout()
	alive := time.NewTimer(hs) // first ready must come within the handshake timeout
	defer alive.Stop()
	stall := time.NewTimer(hbt)
	defer stall.Stop()
	stalled := false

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
			// Only control lines reset these: a UDP ping proves the radio works, not that
			// queued input (TCP, like this connection) gets through, and releasing
			// held input is what the 3 s timer is for.
			alive.Reset(dead)
			stall.Reset(hbt)
			if line := s.uplink.note(pathTCP, c.sid, time.Now()); line != "" {
				log.Printf("control: session %d: %s", c.sid, line)
			}
			if stalled {
				stalled = false
				log.Printf("control: session %d: tablet heard again", c.sid)
			}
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
				if c.display != nil {
					c.display.Activated(c.sid, active)
				}
				if queued != nil {
					cfg := *queued
					queued = nil
					startConfigure(cfg)
				}
			case "keyframeRequest":
				log.Printf("control: keyframe request (config %d, last good frame %d, %s)", m.ConfigID, m.LastGoodID, m.Reason)
				if c.display != nil && active.ID != 0 && m.ConfigID == active.ID {
					c.display.KeyframeRequest()
				}
			case "stats":
				// The tablet sends stats every second; keep every fifth in the log.
				if statsSeen++; statsSeen%5 == 0 {
					log.Printf("control: tablet stats %s", b)
				}
				var clock struct {
					OffsetUs *int64 `json:"clockOffsetUs"` // absent until the tablet's clock is synced
				}
				if json.Unmarshal(b, &clock) == nil && clock.OffsetUs != nil {
					s.Engine.SetClockOffset(c.sid, *clock.OffsetUs)
				}
				if r, ok := c.display.(StatsReceiver); ok {
					var st TabletStats
					if json.Unmarshal(b, &st) == nil {
						r.TabletStats(st)
					}
				}
			case "orientation":
				if o, ok := c.display.(Orientable); ok {
					o.SetPortrait(m.Portrait)
				}
			case "heartbeat":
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
			if err := c.send(sessionMsg{Type: "configure", SessionID: c.sid, Mode: cfg.mode(), Config: configMsg(cfg)}); err != nil {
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
		case <-stall.C:
			if !stalled {
				stalled = true
				log.Printf("control: session %d: nothing from the tablet for %v, releasing input", c.sid, hbt)
				s.Engine.ReleaseInput(c.sid)
			}
		case <-alive.C:
			log.Printf("control: session %d timed out", c.sid)
			c.closeWith("timeout")
			return
		case <-c.ctx.Done():
			return
		}
	}
}

func (c *conn) runInputShare(sc *bufio.Scanner, h Hello) {
	s := c.s
	_, hbi, _ := s.timeouts()
	dead := s.deadTimeout()
	runCtx, runCancel := context.WithCancel(c.ctx)
	defer runCancel()

	lines := make(chan []byte, 16)
	go func() {
		defer close(lines)
		for sc.Scan() {
			b := append([]byte(nil), sc.Bytes()...)
			select {
			case lines <- b:
			case <-runCtx.Done():
				return
			}
		}
	}()

	type cmdReq struct {
		cmd    string
		direct *InputShareDirectInfo
		ctx    context.Context
	}
	cmdQueue := make(chan cmdReq, 4)
	defer close(cmdQueue)

	var cmdMu sync.Mutex
	var activeCancel context.CancelFunc
	enqueue := func(cmd string, direct *InputShareDirectInfo) {
		if cmd == "" {
			cmd = "start"
		}
		cmdMu.Lock()
		if activeCancel != nil {
			activeCancel()
		}
		ctx, cancel := context.WithCancel(runCtx)
		activeCancel = cancel
		cmdMu.Unlock()
		select {
		case cmdQueue <- cmdReq{cmd: cmd, direct: direct, ctx: ctx}:
		default:
			cancel()
		}
	}
	defer func() {
		cmdMu.Lock()
		if activeCancel != nil {
			activeCancel()
		}
		cmdMu.Unlock()
	}()

	replies := make(chan InputShareReply, 4)
	go func() {
		for req := range cmdQueue {
			if req.ctx.Err() != nil {
				continue
			}
			reqHello := h
			if req.direct != nil {
				reqHello.InputShareDirect = req.direct
			}
			r := s.OnInputShare(req.ctx, reqHello, c.nc.RemoteAddr(), req.cmd)
			if req.ctx.Err() != nil {
				continue
			}
			select {
			case replies <- r:
			case <-runCtx.Done():
				return
			}
		}
	}()

	initial := h.InputShareAction
	if initial == "" {
		initial = "start"
	}
	enqueue(initial, h.InputShareDirect)

	heartbeat := time.NewTicker(hbi)
	defer heartbeat.Stop()
	alive := time.NewTimer(dead)
	defer alive.Stop()

	for {
		select {
		case r := <-replies:
			if err := c.send(map[string]any{
				"type":            "inputShare",
				"state":           r.State,
				"status":          r.Status,
				"deviceLabel":     r.DeviceLabel,
				"transport":       r.Transport,
				"transportReason": r.TransportReason,
				"directRecovery":  true,
				"message":         r.Message,
			}); err != nil {
				return
			}
		case b, ok := <-lines:
			if !ok {
				return
			}
			alive.Reset(dead)
			var m incoming
			if err := json.Unmarshal(b, &m); err != nil {
				c.sendError("bad_json", err.Error())
				continue
			}
			switch m.Type {
			case "inputShareCommand":
				enqueue(m.Command, m.InputShareDirect)
			case "heartbeat":
			case "bye":
				log.Printf("control: tablet input-share said bye (%s)", m.Reason)
				return
			case "error":
				log.Printf("control: tablet error %s: %s", m.Code, m.Message)
			default:
				c.sendError("unknown_type", m.Type)
			}
		case <-heartbeat.C:
			var t int64
			if s.NowMicros != nil {
				t = s.NowMicros()
			}
			if err := c.send(map[string]any{"type": "heartbeat", "t": t}); err != nil {
				return
			}
		case <-alive.C:
			log.Printf("control: input-share session %d timed out", c.sid)
			c.closeWith("timeout")
			return
		case <-c.ctx.Done():
			return
		}
	}
}
