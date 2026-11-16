package main

import (
	"crypto/subtle"
	"fmt"
	"log"
	"math"
	"net"
	"time"
)

type receivedMessage struct {
	message Message
	err     error
}
type desktopSession struct {
	pasteGate         pasteShortcutGate
	probeBusy         bool
	cfg               sessionConfig
	writer            *sessionWriter
	hook              *MouseHook
	keyboard          *KeyboardHook
	owner             controlOwner
	screen            VirtualScreen
	monitors          []MonitorInfo
	bridges           []EdgeBridge
	bridgesConfigured bool
	detectors         map[string]*EdgePushDetector
	fallback          *EdgePushDetector
	ignored           []string
	allowed           []ScreenRect
	edge, target      string
	buttons           int
	keys              [8]byte
	outButtons        int
	fx, fy, ox, oy    float64
	exitAccum         float64
	lastExit          time.Time
	cooldown          time.Time
	lastCursor        time.Time
	lastSignature     string
	sharing           bool
	workspaceBusy     bool
}

func runSession(raw net.Conn, cfg sessionConfig, hook *MouseHook, keyboard *KeyboardHook) {
	lines := NewLineConn(raw)
	defer raw.Close()
	_ = raw.SetReadDeadline(time.Now().Add(90 * time.Second))
	hello, err := lines.Receive()
	if err != nil {
		return
	}
	if hello.Type == "exchange.connect" {
		if cfg.exchange != nil {
			cfg.exchange.attach(raw, lines, hello)
		}
		return
	}
	if hello.Type != "hello" || hello.Protocol != desktopProtocol {
		_ = raw.SetWriteDeadline(time.Now().Add(time.Second))
		_ = lines.Send(Message{Type: "rejected", Reason: "desktop_update_required", Protocol: desktopProtocol})
		return
	}
	if cfg.token != "" && subtle.ConstantTimeCompare([]byte(hello.Token), []byte(cfg.token)) != 1 {
		_ = raw.SetWriteDeadline(time.Now().Add(time.Second))
		_ = lines.Send(Message{Type: "rejected", Reason: "invalid_token"})
		return
	}
	if cfg.acquire != nil {
		if !cfg.acquire() {
			_ = raw.SetWriteDeadline(time.Now().Add(time.Second))
			_ = lines.Send(Message{Type: "rejected", Reason: "peer_busy"})
			return
		}
		if cfg.release != nil {
			defer cfg.release()
		}
	}
	writer := newSessionWriter(raw, lines)
	defer writer.close()
	hook.SetSessionActive(true)
	keyboard.PrepareSession()
	defer hook.SetSessionActive(false)
	s := &desktopSession{cfg: cfg, writer: writer, hook: hook, keyboard: keyboard, edge: cfg.macEdge,
		detectors: map[string]*EdgePushDetector{}, fallback: NewEdgePushDetector(cfg.macEdge, 28), sharing: true}
	defer func() { s.reset(); hook.SetAllowedRects(nil) }()
	s.refreshScreens()
	welcome := Message{Type: "hello", Protocol: desktopProtocol, DeviceID: cfg.deviceID, DeviceName: cfg.deviceName,
		NativeCursor: true, Width: float64(s.screen.Width), Height: float64(s.screen.Height), DPI: s.screen.DPI,
		Elevated: cfg.elevated, Monitors: s.monitors, DisplayInputs: []uint32{0x0f, 0x11, 0x12}}
	if cfg.exchange != nil && hello.DeviceID != "" {
		lease := cfg.exchange.begin(hello.DeviceID, cfg.deviceID)
		defer func() { s.reset(); lease.close() }()
		welcome.ExchangeSession = lease.id
		welcome.ExchangeToken = lease.token
	}
	writer.send(welcome)
	incoming := make(chan receivedMessage, 32)
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		for {
			_ = raw.SetReadDeadline(time.Now().Add(idleLease))
			m, e := lines.Receive()
			select {
			case incoming <- receivedMessage{m, e}:
			case <-finished:
				return
			}
			if e != nil {
				return
			}
		}
	}()
	workspaceReplies := make(chan Message, 2)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	lastReceive, lastPing, lastDisplay := time.Now(), time.Now(), time.Now()
	// Windows may re-enable the Dell after the external profile disabled it
	// (hot-plug when the Dell input changes, sleep/wake). Re-disable it after
	// the topology settles, a bounded number of times.
	var enforceAt time.Time
	var budget enforceBudget
	for {
		select {
		case <-writer.done:
			return
		case r := <-incoming:
			if r.err != nil {
				return
			}
			lastReceive = time.Now()
			if r.message.Type == "displayProfile" || r.message.Type == "displayProbe" {
				probing := r.message.Type == "displayProbe"
				if (probing && (s.probeBusy || s.workspaceBusy)) || (!probing && s.workspaceBusy) {
					writer.send(Message{Type: r.message.Type, RequestID: r.message.RequestID, Message: "화면 구성을 확인하는 중입니다"})
					continue
				}
				if probing {
					s.probeBusy = true
				} else {
					s.revoke("display_configuration", "", 0.5)
					s.workspaceBusy = true
				}

				request := r.message
				go func() {
					var response Message
					if cfg.workspace == nil {
						response = Message{Type: request.Type, Message: "화면 구성 관리가 준비되지 않았습니다"}
					} else {
						response = cfg.workspace.handle(request)
					}
					response.RequestID = request.RequestID
					select {
					case workspaceReplies <- response:
					case <-finished:
					}
				}()
				continue
			}
			s.receive(r.message, time.Now())
		case reply := <-workspaceReplies:
			if reply.Type == "displayEnforce" {
				// Internal watcher result; the Mac learns the new monitor list
				// from the regular state message.
				s.workspaceBusy = false
				if reply.Message != "" {
					log.Printf("display watcher: %s", reply.Message)
				}
				s.refreshScreens()
				writer.send(s.state("state"))
				continue
			}
			if reply.Type == "displayProbe" {
				s.probeBusy = false
			} else {
				s.workspaceBusy = false
				s.refreshScreens()
				reply.Monitors = s.monitors
				reply.Width = float64(s.screen.Width)
				reply.Height = float64(s.screen.Height)
			}
			writer.send(reply)

		case <-keyboard.EmergencyEvents():
			if cfg.exchange != nil {
				go cfg.exchange.cancel()
			}
			s.revoke("emergency_return", "", 0.5)
		case k := <-keyboard.Events():
			if k.EmergencyReturn {
				if cfg.exchange != nil {
					go cfg.exchange.cancel()
				}
				s.revoke("emergency_return", "", 0.5)
				continue
			}
			if s.owner.phase == sendingToPeer {
				rep := make([]int, 8)
				for i, v := range k.Report {
					rep[i] = int(v)
				}
				s.sendInput(Message{Type: "keyboard", Report: rep, RepeatUsage: int(k.RepeatUsage)})
			}
		case e := <-hook.Events():
			s.physical(e, time.Now())
		case now := <-tick.C:
			if s.owner.phase == sendingToPeer && (!hook.Capturing() || !keyboard.Capturing()) {
				s.revoke("capture_failed", "", 0.5)
			}
			if hook.Overflowed() || keyboard.Overflowed() {
				return
			}
			lease := idleLease
			if s.owner.phase != localControl {
				lease = activeLease
			}
			if now.Sub(lastReceive) > lease {
				return
			}
			if s.owner.phase == enteringPeer && now.Sub(s.owner.started) > entryTimeout {
				s.revoke("entry_timeout", "", 0.5)
			}
			interval := time.Second
			if s.owner.phase != localControl {
				interval = 100 * time.Millisecond
			}
			if now.Sub(lastPing) >= interval {
				lastPing = now
				writer.send(Message{Type: "ping", ID: uint64(now.UnixNano())})
			}
			if !s.workspaceBusy && now.Sub(lastDisplay) > time.Second {
				lastDisplay = now
				if s.refreshScreens() {
					s.revoke("display_changed", "", 0.5)
					writer.send(s.state("state"))
					if needsDisplayEnforce(cfg.workspace, s.monitors) {
						enforceAt = now.Add(1500 * time.Millisecond)
					}
				}
			}
			if !enforceAt.IsZero() && now.After(enforceAt) && !s.workspaceBusy {
				enforceAt = time.Time{}
				if !needsDisplayEnforce(cfg.workspace, s.monitors) {
					continue
				}
				if !budget.allow(now, 3, time.Minute) {
					log.Printf("display watcher: Windows keeps re-enabling the shared monitor; leaving it for a manual re-apply")
					continue
				}
				s.revoke("display_configuration", "", 0.5)
				s.workspaceBusy = true
				go func() {
					response := Message{Type: "displayEnforce"}
					if changed, err := cfg.workspace.enforce(); err != nil {
						response.Message = "re-disable failed: " + err.Error()
					} else if changed {
						response.Message = "shared monitor was re-enabled by Windows; disabled it again"
					}
					select {
					case workspaceReplies <- response:
					case <-finished:
					}
				}()
			}
		}
	}
}

func (s *desktopSession) state(kind string) Message {
	m := Message{Type: kind, Width: float64(s.screen.Width), Height: float64(s.screen.Height), Monitors: s.monitors}
	if s.cfg.workspace != nil {
		m.Profile = s.cfg.workspace.currentProfile()
	}
	if x, y, ok := GetCursorPos(); ok {
		m.X, m.Y = s.screen.ToNormalized(x, y)
	}
	return m
}
func (s *desktopSession) refreshScreens() bool {
	s.screen = GetVirtualScreen()
	s.monitors = GetMonitors()
	sig := monitorsSignature(s.monitors)
	changed := s.lastSignature != "" && s.lastSignature != sig
	s.lastSignature = sig
	s.allowed = AllowedScreenRects(s.screen, s.monitors, s.ignored)
	s.hook.SetAllowedRects(s.allowed)
	return changed
}
func (s *desktopSession) reset() {
	s.pasteGate = pasteShortcutGate{}
	s.hook.SetCapturing(false, 0, 0)
	s.keyboard.SetCapturing(false)
	if s.buttons != 0 {
		InjectButtons(s.buttons, 0)
	}
	if s.keys != ([8]byte{}) {
		s.injectKeys([8]byte{})
	}
	s.buttons, s.outButtons, s.keys = 0, 0, [8]byte{}
	s.fx, s.fy, s.ox, s.oy, s.exitAccum = 0, 0, 0, 0, 0
	s.owner.clear()
	s.cooldown = time.Now().Add(180 * time.Millisecond)
	s.fallback.Reset()
	s.detectors = map[string]*EdgePushDetector{}
}
func (s *desktopSession) revoke(reason, edge string, position float64) {
	if reason == "edge_return" && s.cfg.exchange != nil {
		s.cfg.exchange.leaving()
	}
	phase, epoch := s.owner.phase, s.owner.epoch
	source := "windows"
	if phase == receivingFromPeer {
		source = "mac"
	}
	s.reset()
	if phase != localControl {
		s.writer.send(Message{Type: "revoked", Source: source, Epoch: epoch, Reason: reason, Edge: edge, Position: position})
	}
}
func (s *desktopSession) sendInput(m Message) {
	if s.owner.phase != sendingToPeer {
		if s.owner.phase == receivingFromPeer && (s.buttons != 0 || s.keys != ([8]byte{})) {
			return
		}
		return
	}
	s.owner.sequence++
	m.Source = "windows"
	m.Epoch = s.owner.epoch
	m.Seq = s.owner.sequence
	s.writer.send(m)
}
func (s *desktopSession) receive(m Message, now time.Time) {
	switch m.Type {
	case "ping":
		p := s.state("pong")
		p.ID = m.ID
		p.Monitors = nil
		s.writer.send(p)
	case "pong":
	case "config":
		if m.SharingEnabled != nil {
			s.sharing = *m.SharingEnabled
			if !s.sharing {
				s.revoke("sharing_disabled", "", 0.5)
			}
		}
		s.configure(m)
	case "enter":
		if !s.sharing || s.workspaceBusy || m.Source != "mac" || m.Epoch == 0 || m.Epoch <= s.owner.lastIncoming {
			s.writer.send(Message{Type: "rejected", Source: "mac", Epoch: m.Epoch, Reason: "entry_unavailable"})
			return
		}
		if s.cfg.exchange != nil {
			s.cfg.exchange.entering()
		}
		s.reset()
		s.configure(m)
		if !s.owner.accept(m.Epoch) {
			return
		}
		vx, vy := s.screen.ToVirtual(m.X, m.Y)
		if x, y, clamped := ClampPointToRects(s.allowed, vx, vy); clamped {
			vx, vy = x, y
		}
		InjectMoveAbsolute(s.screen, vx, vy)
		x, y := s.screen.ToNormalized(vx, vy)
		s.writer.send(Message{Type: "entered", Source: "mac", Epoch: m.Epoch, X: x, Y: y, Width: float64(s.screen.Width), Height: float64(s.screen.Height)})
	case "entered":
		if m.Source == "windows" && s.owner.acknowledge(m.Epoch, now) {
			s.keyboard.SetCapturing(true)
			// Mouse capture starts after acknowledgement, never on an unanswered enter.
			x, y := s.screen.Left+s.screen.Width/2, s.screen.Top+s.screen.Height/2
			if len(s.allowed) > 0 {
				x = (s.allowed[0].Left + s.allowed[0].Right) / 2
				y = (s.allowed[0].Top + s.allowed[0].Bottom) / 2
			}
			s.hook.SetCapturing(true, x, y)
		}
	case "pointer", "scroll", "keyboard":
		if m.Source != "mac" || !finite(m.DX, m.DY, m.X, m.Y) || !s.owner.input(m.Epoch, m.Seq) {
			return
		}
		switch m.Type {
		case "pointer":
			s.pointer(m, now)
		case "scroll":
			InjectScroll(clamp(m.X, -127, 127), clamp(m.Y, -127, 127))
		case "keyboard":
			if len(m.Report) != 8 {
				return
			}
			var next [8]byte
			for i, v := range m.Report {
				if v < 0 || v > 255 {
					return
				}
				next[i] = byte(v)
			}
			next = s.pasteGate.filter(next, func() bool { return s.cfg.exchange != nil && s.cfg.exchange.paste(exchangePasteTarget()) })
			s.injectKeys(next)
			s.keys = next
			if m.RepeatUsage > 1 && m.RepeatUsage < 256 && containsUsage(next, byte(m.RepeatUsage)) {
				InjectKeyRepeat(byte(m.RepeatUsage))
			}
		}
	case "leave", "revoked", "rejected":
		source := "windows"
		if s.owner.phase == receivingFromPeer {
			source = "mac"
		}
		if s.owner.phase == localControl || m.Source != source || m.Epoch != s.owner.epoch {
			return
		}
		wasSending := s.owner.phase == sendingToPeer || s.owner.phase == enteringPeer
		s.reset()
		if wasSending {
			if s.cfg.exchange != nil && (m.Type == "leave" || m.Reason == "edge_return") {
				s.cfg.exchange.entering()
			}
			target := s.target
			if m.TargetMonitor != "" {
				target = m.TargetMonitor
			}
			if vx, vy, ok := resolveReturnCursorPos(s.screen, s.monitors, s.bridges, s.edge, target, m.Edge, m.Position); ok {
				SetCursorPos(vx, vy)
			}
		}
	}
}
func (s *desktopSession) configure(m Message) {
	if validEdge(m.Edge) {
		s.edge = m.Edge
		s.fallback.Edge = m.Edge
	}
	if m.TargetMonitor != "" {
		s.target = m.TargetMonitor
	}
	if m.Bridges != nil {
		s.bridgesConfigured = true
		s.bridges = append([]EdgeBridge(nil), m.Bridges...)
		s.detectors = map[string]*EdgePushDetector{}
	}
	if m.IgnoredMonitors != nil {
		s.ignored = append([]string(nil), (*m.IgnoredMonitors)...)
		s.allowed = AllowedScreenRects(s.screen, s.monitors, s.ignored)
		s.hook.SetAllowedRects(s.allowed)
	}
}
func (s *desktopSession) physical(e MouseHookEvent, now time.Time) {
	if !s.sharing || s.workspaceBusy {
		return
	}
	if s.owner.phase == enteringPeer {
		return
	}
	if s.owner.phase == receivingFromPeer && (s.buttons != 0 || s.keys != ([8]byte{}) || s.pasteGate.held) {
		return
	}
	if s.owner.phase != sendingToPeer {
		if now.Before(s.cooldown) || e.Kind != "move" || e.Blocked || PhysicalInputHeld() || s.keyboard.HasPressed() {
			return
		}
		edge, pos, screen, ok := s.crossing(e, now)
		if !ok {
			return
		}
		if s.owner.phase == receivingFromPeer {
			s.revoke("physical_handoff", edge, pos)
		}
		epoch := s.owner.begin(now)
		if s.cfg.exchange != nil {
			s.cfg.exchange.leaving()
		}
		s.writer.send(Message{Type: "enter", Source: "windows", Epoch: epoch, Edge: edge, Position: pos, TargetScreen: screen})
		return
	}
	switch e.Kind {
	case "move":
		scale := 1.0
		if s.cfg.scaleDPI {
			nx, ny := s.screen.ToNormalized(e.X, e.Y)
			if m, ok := FindTargetMonitor(s.monitors, "", nx, ny); ok && m.DPI > 0 {
				scale = m.DPI / 96
			}
		}
		s.ox += float64(e.DX) / scale
		s.oy += float64(e.DY) / scale
		dx, dy := math.Trunc(s.ox), math.Trunc(s.oy)
		s.ox -= dx
		s.oy -= dy
		if dx != 0 || dy != 0 {
			s.sendInput(Message{Type: "pointer", DX: dx, DY: dy, Buttons: s.outButtons})
		}
	case "button":
		if e.Down {
			s.outButtons |= 1 << e.Button
		} else {
			s.outButtons &^= 1 << e.Button
		}
		s.sendInput(Message{Type: "pointer", Buttons: s.outButtons})
	case "wheel":
		s.sendInput(Message{Type: "scroll", Y: float64(e.Delta) / wheelDelta})
	case "hwheel":
		s.sendInput(Message{Type: "scroll", X: -float64(e.Delta) / wheelDelta})
	}
}
func (s *desktopSession) crossing(e MouseHookEvent, now time.Time) (string, float64, uint32, bool) {
	if s.bridgesConfigured {
		for _, b := range s.bridges {
			m, ok := FindTargetMonitor(s.monitors, b.MonitorID, 0, 0)
			if !ok {
				continue
			}
			key := fmt.Sprintf("%s:%s:%d:%f", b.MonitorID, b.WinEdge, b.MacScreenID, b.WinMin)
			d := s.detectors[key]
			if d == nil {
				d = NewEdgePushDetector(b.WinEdge, 28)
				s.detectors[key] = d
			}
			hit, f := d.FeedInBounds(s.screen.Left+m.X, s.screen.Top+m.Y, m.Width, m.Height, e.X, e.Y, float64(e.DX), float64(e.DY), now)
			if hit && f >= b.WinMin-0.01 && f <= b.WinMax+0.01 {
				t := clamp01((f - b.WinMin) / math.Max(0.001, b.WinMax-b.WinMin))
				return b.MacEdge, clamp01(b.MacMin + t*(b.MacMax-b.MacMin)), b.MacScreenID, true
			}
		}
		return "", 0, 0, false
	}
	if m, ok := FindTargetMonitor(s.monitors, s.target, 0, 0); ok {
		hit, pos := s.fallback.FeedInBounds(s.screen.Left+m.X, s.screen.Top+m.Y, m.Width, m.Height, e.X, e.Y, float64(e.DX), float64(e.DY), now)
		return OppositeEdge(s.edge), pos, 0, hit
	}
	return "", 0, 0, false
}
func (s *desktopSession) pointer(m Message, now time.Time) {
	scale := 1.0
	bx, by, before := GetCursorPos()
	if s.cfg.scaleDPI && before {
		nx, ny := s.screen.ToNormalized(bx, by)
		if mon, ok := FindTargetMonitor(s.monitors, "", nx, ny); ok && mon.DPI > 0 {
			scale = mon.DPI / 96
		}
	}
	s.fx += clamp(m.DX, -32767, 32767) * scale
	s.fy += clamp(m.DY, -32767, 32767) * scale
	dx, dy := int32(math.Round(s.fx)), int32(math.Round(s.fy))
	s.fx -= float64(dx)
	s.fy -= float64(dy)
	if dx != 0 || dy != 0 {
		InjectMoveRelative(dx, dy)
	}
	nextButtons := m.Buttons & 31
	if nextButtons != s.buttons {
		InjectButtons(s.buttons, nextButtons)
		s.buttons = nextButtons
	}
	ax, ay, after := GetCursorPos()
	if !after {
		return
	}
	clampedX, clampedY := false, false
	if x, y, changed := ClampPointToRects(s.allowed, ax, ay); changed {
		clampedX = x != ax
		clampedY = y != ay
		SetCursorPos(x, y)
		ax, ay = x, y
	}
	nx, ny := s.screen.ToNormalized(ax, ay)
	if before && s.buttons == 0 && !s.pasteGate.held && s.keys == ([8]byte{}) {
		type candidate struct {
			edge   string
			amount float64
		}
		var candidates []candidate
		if dx > 0 && (ax == bx || clampedX) {
			candidates = append(candidates, candidate{"right", float64(dx)})
		}
		if dx < 0 && (ax == bx || clampedX) {
			candidates = append(candidates, candidate{"left", float64(-dx)})
		}
		if dy > 0 && (ay == by || clampedY) {
			candidates = append(candidates, candidate{"bottom", float64(dy)})
		}
		if dy < 0 && (ay == by || clampedY) {
			candidates = append(candidates, candidate{"top", float64(-dy)})
		}
		if now.Sub(s.lastExit) > 200*time.Millisecond {
			s.exitAccum = 0
		}
		matched := false
		for _, c := range candidates {
			if b, pos, ok := MatchBridge(s.monitors, s.bridges, nx, ny, c.edge); ok {
				matched = true
				s.exitAccum += c.amount
				s.lastExit = now
				if s.exitAccum >= 20 {
					s.revoke("edge_return", b.MacEdge, pos)
					return
				}
				break
			}
			if !s.bridgesConfigured && c.edge == s.edge {
				matched = true
				s.exitAccum += c.amount
				s.lastExit = now
				pos := ny / math.Max(1, float64(s.screen.Height))
				if c.edge == "top" || c.edge == "bottom" {
					pos = nx / math.Max(1, float64(s.screen.Width))
				}
				if s.exitAccum >= 20 {
					s.revoke("edge_return", OppositeEdge(c.edge), pos)
					return
				}
			}
		}
		if !matched {
			s.exitAccum = 0
		}
	}
	if now.Sub(s.lastCursor) >= 16*time.Millisecond {
		s.lastCursor = now
		s.writer.send(Message{Type: "cursor", Source: "mac", Epoch: m.Epoch, X: nx, Y: ny})
	}
}
func validEdge(e string) bool { return e == "left" || e == "right" || e == "top" || e == "bottom" }
func finite(v ...float64) bool {
	for _, n := range v {
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return false
		}
	}
	return true
}
func clamp(n, lo, hi float64) float64 { return math.Min(hi, math.Max(lo, n)) }
func (s *desktopSession) injectKeys(next [8]byte) {
	if s.cfg.injectKeyboard != nil {
		s.cfg.injectKeyboard(s.keys, next)
	} else {
		InjectKeyboardReport(s.keys, next)
	}
}
func containsUsage(report [8]byte, usage byte) bool {
	for _, v := range report[2:] {
		if v == usage {
			return true
		}
	}
	return false
}

// needsDisplayEnforce is a cheap pre-check before touching CCD: the external
// profile leaves exactly one Windows monitor.
func needsDisplayEnforce(w *workspaceManager, monitors []MonitorInfo) bool {
	return w != nil && w.currentProfile() == "external" && len(monitors) > 1
}
