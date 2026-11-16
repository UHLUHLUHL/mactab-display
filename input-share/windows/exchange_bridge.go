package main

import (
	"bufio"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// The Mac app embeds this Go helper. Native clipboard access stays in AppKit;
// framing, capabilities, staging, cancellation, and hashes are the same code
// used by the Windows agent. Credentials travel only on the private stdin pipe.
type exchangeIPC struct {
	Type        string          `json:"type"`
	Host        string          `json:"host,omitempty"`
	Port        uint16          `json:"port,omitempty"`
	Fingerprint string          `json:"fingerprint,omitempty"`
	Session     string          `json:"session,omitempty"`
	Token       string          `json:"token,omitempty"`
	LocalID     string          `json:"localId,omitempty"`
	PeerID      string          `json:"peerId,omitempty"`
	Enabled     bool            `json:"enabled,omitempty"`
	Clipboard   *localClipboard `json:"clipboard,omitempty"`
	Ready       *readyClipboard `json:"ready,omitempty"`
	Target      uint64          `json:"target,omitempty"`
	Request     string          `json:"request,omitempty"`
	Generation  uint64          `json:"generation,omitempty"`
	Success     bool            `json:"success,omitempty"`
	State       string          `json:"state,omitempty"`
	JobID       string          `json:"jobId,omitempty"`
	Bytes       uint64          `json:"bytes,omitempty"`
}
type pipeExchangeClipboard struct {
	latest     chan localClipboard
	serial     atomic.Uint64
	refreshing atomic.Bool
	emit       func(exchangeIPC)
	mu         sync.Mutex
	replies    map[string]chan exchangeIPC
	done       chan struct{}
	once       sync.Once
}

func (p *pipeExchangeClipboard) read() (localClipboard, bool) {
	select {
	case c := <-p.latest:
		return c, true
	default:
		return localClipboard{}, false
	}
}
func (p *pipeExchangeClipboard) generation() uint64 { return p.serial.Load() }
func (p *pipeExchangeClipboard) close()             { p.once.Do(func() { close(p.done) }) }
func (p *pipeExchangeClipboard) apply(r readyClipboard) (uint64, error) {
	id := exchangeID()
	reply := make(chan exchangeIPC, 1)
	p.mu.Lock()
	p.replies[id] = reply
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.replies, id); p.mu.Unlock() }()
	p.emit(exchangeIPC{Type: "clipboard.ready", Request: id, Ready: &r})
	select {
	case m := <-reply:
		if !m.Success {
			return 0, errors.New("clipboard_not_applied")
		}
		p.serial.CompareAndSwap(r.ExpectedGeneration, m.Generation)
		return m.Generation, nil
	case <-time.After(10 * time.Second):
		p.emit(exchangeIPC{Type: "clipboard.cancelled", Request: id, JobID: r.JobID})
		return 0, errors.New("clipboard_ack_timeout")
	case <-r.Cancel:
		p.emit(exchangeIPC{Type: "clipboard.cancelled", Request: id, JobID: r.JobID})
		return 0, errors.New("cancelled")
	case <-p.done:
		return 0, errors.New("exchange_closed")
	}
}
func dialExchangeLane(init exchangeIPC, lane string) (*exchangeConn, error) {
	expected, err := hex.DecodeString(init.Fingerprint)
	if err != nil || len(expected) != sha256.Size {
		return nil, errors.New("pin_invalid")
	}
	config := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return errors.New("peer_identity_missing")
		}
		sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
		if subtle.ConstantTimeCompare(sum[:], expected) != 1 {
			return errors.New("peer_identity_changed")
		}
		return nil
	}}
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", net.JoinHostPort(init.Host, fmt.Sprint(init.Port)), config)
	if err != nil {
		return nil, errors.New("exchange_connect_failed")
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	lines := NewLineConn(c)
	if err = lines.Send(Message{Type: "exchange.connect", ExchangeSession: init.Session, Token: init.Token, Lane: lane}); err != nil {
		c.Close()
		return nil, err
	}
	ack, err := lines.Receive()
	if err != nil || ack.Type != "exchange.connected" || ack.Protocol != exchangeVersion {
		c.Close()
		return nil, errors.New("exchange_authentication_failed")
	}
	_ = c.SetDeadline(time.Time{})
	return newExchangeConn(c, lines.reader, lane == "bulk"), nil
}
func runExchangeBridge() {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), exchangeJSONLimit)
	if !scanner.Scan() {
		return
	}
	var init exchangeIPC
	if json.Unmarshal(scanner.Bytes(), &init) != nil || init.Type != "connect" || !validExchangeID(init.Session) || init.LocalID == "" || init.PeerID == "" {
		return
	}
	var outMu sync.Mutex
	emit := func(m exchangeIPC) { outMu.Lock(); defer outMu.Unlock(); _ = json.NewEncoder(os.Stdout).Encode(m) }
	control, err := dialExchangeLane(init, "control")
	if err != nil {
		emit(exchangeIPC{Type: "status", State: "connection_failed"})
		return
	}
	defer control.Close()
	bulk, err := dialExchangeLane(init, "bulk")
	if err != nil {
		emit(exchangeIPC{Type: "status", State: "connection_failed"})
		return
	}
	defer bulk.Close()
	p := &pipeExchangeClipboard{latest: make(chan localClipboard, 1), emit: emit, replies: map[string]chan exchangeIPC{}, done: make(chan struct{})}
	e := newExchangeEngine(control, bulk, init.Session, init.LocalID, init.PeerID, p)
	defer e.close()
	e.onEvent = func(kind, id string, n uint64) { emit(exchangeIPC{Type: "status", State: kind, JobID: id, Bytes: n}) }
	go e.run()
	go func() { <-e.done; emit(exchangeIPC{Type: "status", State: "disconnected"}); _ = os.Stdin.Close() }()
	e.setEnabled(init.Enabled)
	emit(exchangeIPC{Type: "status", State: "connected"})
	for scanner.Scan() {
		var m exchangeIPC
		if json.Unmarshal(scanner.Bytes(), &m) != nil {
			break
		}
		select {
		case <-e.done:
			return
		default:
		}
		switch m.Type {
		case "settings":
			e.setEnabled(m.Enabled)
		case "clipboard.local":
			if m.Clipboard != nil {
				p.serial.Store(m.Clipboard.Generation)
				p.refreshing.Store(false)
				select {
				case <-p.latest:
				default:
				}
				p.latest <- *m.Clipboard
			}
		case "clipboard.applied":
			p.mu.Lock()
			ch := p.replies[m.Request]
			p.mu.Unlock()
			if ch != nil {
				select {
				case ch <- m:
				default:
				}
			}
		case "entering":
			e.entering()
		case "clipboard.refresh":
			p.refreshing.Store(true)
		case "clipboard.preparing":
			p.serial.Store(m.Generation)
			p.refreshing.Store(true)
		case "leaving":
			e.leaving()
		case "paste":
			if !e.paste(m.Target) {
				go e.replayNewerLocal(m.Target, e.pendingExpected.Load())
			}
		case "cancel":
			e.cancelJobs()
		}
	}
}

func (p *pipeExchangeClipboard) ready() bool { return !p.refreshing.Load() }
