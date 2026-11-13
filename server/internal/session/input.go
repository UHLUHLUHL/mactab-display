package session

import (
	"errors"
	"io"
	"log"
	"net"
	"time"

	"github.com/luke/android-mac/server/internal/netqos"
	"github.com/luke/android-mac/server/internal/protov2"
)

// maxInputMessage is the largest length the 16-bit header field allows.
const maxInputMessage = 0xFFFF

// InputTokenSize is the length of the token that opens an input connection.
const InputTokenSize = 16

// ServeInputTCP accepts input connections (4.1) and delivers each framed
// message. A connection must first send the session's input token, which
// authorize checks; one that does not is closed. It returns when ln is closed.
func ServeInputTCP(ln net.Listener, authorize func(token []byte) bool, deliver func(protov2.Message)) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		if tc, ok := c.(*net.TCPConn); ok {
			tc.SetNoDelay(true)
			// The Mac's ACKs share the air with video: ask for the voice access
			// category so they are not queued behind it.
			log.Printf("input tcp %s: %s", c.RemoteAddr(), netqos.Describe(tc, netqos.VO))
		}
		go func() {
			defer c.Close()
			tok := make([]byte, InputTokenSize)
			c.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.ReadFull(c, tok); err != nil || !authorize(tok) {
				log.Printf("input tcp %s: no valid session token, closed", c.RemoteAddr())
				return
			}
			c.SetReadDeadline(time.Time{})
			if err := ReadInputStream(c, deliver); err != nil {
				log.Printf("input tcp %s: %v", c.RemoteAddr(), err)
			}
		}()
	}
}

// ReadInputStream splits a TCP byte stream into messages using the header
// length (replacing v1's fixed 34-byte reads). Messages of an unknown or
// disabled type are skipped; a malformed header ends the stream because
// framing is lost. It returns nil at EOF.
func ReadInputStream(r io.Reader, deliver func(protov2.Message)) error {
	buf := make([]byte, maxInputMessage)
	for {
		if _, err := io.ReadFull(r, buf[:4]); err != nil {
			if err == io.EOF || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		n, err := protov2.PeekLength(buf[:4])
		if err != nil {
			return err
		}
		if _, err := io.ReadFull(r, buf[4:n]); err != nil {
			return err
		}
		m, err := protov2.UnmarshalInput(buf[:n])
		if err != nil {
			if errors.Is(err, protov2.ErrUnknownType) {
				continue
			}
			return err
		}
		deliver(m)
	}
}

// ServeInputUDP answers TimePing for the current session with TimePong to
// the sender (5). Datagrams carry no session token, so no input is taken from
// them: all input arrives on the authenticated TCP connection (4.1). onPing,
// if set, is told of each ping of the current session (uplink diagnostics).
func ServeInputUDP(pc net.PacketConn, sessionID func() uint32, nowMicros func() int64, onPing func(sid uint32)) error {
	buf := make([]byte, 2048)
	for {
		n, addr, err := pc.ReadFrom(buf)
		t2 := nowMicros()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		m, err := protov2.UnmarshalInput(buf[:n])
		if err != nil {
			continue
		}
		if m.Header.MsgType == protov2.MsgTimePing {
			sid := sessionID()
			if sid == 0 || m.Header.SessionID != sid {
				continue
			}
			pong := protov2.MarshalTimePong(sid, m.Header.ConfigID, m.T1, t2, nowMicros())
			pc.WriteTo(pong, addr)
			if onPing != nil {
				onPing(sid)
			}
			continue
		}
	}
}
