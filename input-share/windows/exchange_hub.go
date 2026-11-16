package main

import (
	"crypto/subtle"
	"net"
	"sync"
	"time"
)

// Only an authenticated input session can mint this capability. Its two
// auxiliary TLS connections are revoked with that input session.
type exchangeHub struct {
	mu      sync.Mutex
	current *exchangeLease
}
type exchangeLease struct {
	id, token, peerID, localID string
	control, bulk              *exchangeConn
	engine                     *exchangeEngine
	closed                     bool
	hub                        *exchangeHub
	ready, done                chan struct{}
}

func (h *exchangeHub) begin(peerID, localID string) *exchangeLease {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.current != nil {
		h.current.closeLocked()
	}
	l := &exchangeLease{id: exchangeID(), token: exchangeID(), peerID: peerID, localID: localID, hub: h, ready: make(chan struct{}), done: make(chan struct{})}
	h.current = l
	return l
}
func (l *exchangeLease) closeLocked() {
	if l.closed {
		return
	}
	l.closed = true
	close(l.done)
	if l.engine != nil {
		l.engine.close()
	}
	if l.control != nil {
		l.control.Close()
	}
	if l.bulk != nil {
		l.bulk.Close()
	}
}
func (l *exchangeLease) close() {
	l.hub.mu.Lock()
	defer l.hub.mu.Unlock()
	l.closeLocked()
	if l.hub.current == l {
		l.hub.current = nil
	}
}
func (h *exchangeHub) attach(raw net.Conn, lines *LineConn, m Message) {
	h.mu.Lock()
	l := h.current
	if l == nil || l.closed || m.ExchangeSession != l.id || subtle.ConstantTimeCompare([]byte(m.Token), []byte(l.token)) != 1 || (m.Lane != "control" && m.Lane != "bulk") {
		h.mu.Unlock()
		return
	}
	if (m.Lane == "control" && l.control != nil) || (m.Lane == "bulk" && l.bulk != nil) {
		h.mu.Unlock()
		return
	}
	_ = raw.SetWriteDeadline(time.Now().Add(time.Second))
	if lines.Send(Message{Type: "exchange.connected", Protocol: exchangeVersion}) != nil {
		h.mu.Unlock()
		return
	}
	_ = raw.SetDeadline(time.Time{})
	c := newExchangeConn(raw, lines.reader, m.Lane == "bulk")
	if m.Lane == "control" {
		l.control = c
	} else {
		l.bulk = c
	}
	if l.control != nil && l.bulk != nil {
		l.engine = newExchangeEngine(l.control, l.bulk, l.id, l.localID, l.peerID, newNativeClipboard())
		go l.engine.run()
		close(l.ready)
	}
	h.mu.Unlock()
	// The session owns this connection until input revocation or engine exit.
	select {
	case <-l.ready:
		<-l.engine.done
	case <-l.done:
	case <-time.After(10 * time.Second):
		l.close()
	}
}
func (h *exchangeHub) leaving() {
	if !h.mu.TryLock() {
		return
	}
	defer h.mu.Unlock()
	if h.current != nil && h.current.engine != nil {
		h.current.engine.leaving()
	}
}
func (h *exchangeHub) cancel() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.current != nil && h.current.engine != nil {
		h.current.engine.cancelJobs()
	}
}
func (h *exchangeHub) paste(target uint64) bool {
	if !h.mu.TryLock() {
		return false
	}
	defer h.mu.Unlock()
	return h.current != nil && h.current.engine != nil && h.current.engine.paste(target)
}

func (h *exchangeHub) entering() {
	if !h.mu.TryLock() {
		return
	}
	defer h.mu.Unlock()
	if h.current != nil && h.current.engine != nil {
		h.current.engine.entering()
	}
}

func (h *exchangeHub) cancelIfBusy() bool {
	if !h.mu.TryLock() {
		return false
	}
	busy := h.current != nil && h.current.engine != nil && (h.current.engine.sendingActive.Load() || h.current.engine.receivingActive.Load() || h.current.engine.pasteReady.Load())
	h.mu.Unlock()
	if busy {
		go h.cancel()
	}
	return busy
}
