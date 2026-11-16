package main

import (
	"crypto/tls"
	"net"
	"strings"
	"testing"
	"time"
)

func TestExchangeAuxiliaryCapabilityRejectsWrongSession(t *testing.T) {
	hub := &exchangeHub{}
	lease := hub.begin("mac", "windows")
	defer lease.close()
	a, b := net.Pipe()
	defer b.Close()
	done := make(chan struct{})
	go func() { runSession(a, sessionConfig{exchange: hub}, NewMouseHook(), NewKeyboardHook()); close(done) }()
	lines := NewLineConn(b)
	if err := lines.Send(Message{Type: "exchange.connect", ExchangeSession: lease.id, Token: "wrong", Lane: "control"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("unauthorized auxiliary connection did not close")
	}
	hub.mu.Lock()
	attached := lease.control != nil || lease.bulk != nil || lease.engine != nil
	hub.mu.Unlock()
	if attached {
		t.Fatal("unauthorized lane acquired exchange state")
	}
}
func TestExchangeAuxiliaryLanesCloseWithInputLease(t *testing.T) {
	hub := &exchangeHub{}
	lease := hub.begin("mac", "windows")
	connect := func(lane string) *exchangeConn {
		a, b := net.Pipe()
		go runSession(a, sessionConfig{exchange: hub}, NewMouseHook(), NewKeyboardHook())
		lines := NewLineConn(b)
		if err := lines.Send(Message{Type: "exchange.connect", ExchangeSession: lease.id, Token: lease.token, Lane: lane}); err != nil {
			t.Fatal(err)
		}
		ack, err := lines.Receive()
		if err != nil || ack.Type != "exchange.connected" {
			t.Fatal("auxiliary authentication failed")
		}
		return newExchangeConn(b, lines.reader, lane == "bulk")
	}
	control, bulk := connect("control"), connect("bulk")
	defer control.Close()
	defer bulk.Close()
	capabilities, err := control.read()
	if err != nil || capabilities.Message.Type != "exchange.capabilities" {
		t.Fatal("capability negotiation missing")
	}
	for _, cap := range capabilities.Message.Capabilities {
		if cap == "nativeFileDrag" {
			t.Fatal("unverified native drag advertised")
		}
	}
	lease.close()
	control.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := control.read(); err == nil {
		t.Fatal("auxiliary survived input revocation")
	}
}
func TestExchangeCertificatePinRejectsAnotherIdentity(t *testing.T) {
	identity, err := loadDesktopSecurityAt(t.TempDir(), "test-token")
	if err != nil {
		t.Fatal(err)
	}
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{identity.Certificate}})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		c, err := listener.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(time.Second))
		c.(*tls.Conn).Handshake()
	}()
	address := listener.Addr().(*net.TCPAddr)
	_, err = dialExchangeLane(exchangeIPC{Host: "127.0.0.1", Port: uint16(address.Port), Fingerprint: strings.Repeat("0", 64), Session: exchangeID(), Token: "test"}, "control")
	if err == nil {
		t.Fatal("wrong pinned identity accepted")
	}
}
