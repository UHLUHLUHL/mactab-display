package session

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/luke/android-mac/server/internal/pairing"
)

type pairRig struct {
	*rig
	macFP string
	mu    sync.Mutex
	codes []string
	allow bool
}

func newPairRig(t *testing.T) *pairRig {
	dir := t.TempDir()
	id, err := pairing.LoadIdentity(filepath.Join(dir, "identity.pem"))
	if err != nil {
		t.Fatal(err)
	}
	p := &pairRig{macFP: pairing.Fingerprint(id.Certificate[0]), allow: true}
	p.rig = newRig(t, func(s *Server) {
		s.TLS = pairing.ServerConfig(id)
		s.Pairs = pairing.OpenStore(filepath.Join(dir, "trusted.json"))
		s.Approve = func(_ Hello, _ net.Addr, code string) bool {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.codes = append(p.codes, code)
			return p.allow
		}
	})
	return p
}

// tabletID is a tablet certificate; a fresh directory gives a new tablet.
func tabletID(t *testing.T) (tls.Certificate, string) {
	id, err := pairing.LoadIdentity(filepath.Join(t.TempDir(), "tab.pem"))
	if err != nil {
		t.Fatal(err)
	}
	return id, pairing.Fingerprint(id.Certificate[0])
}

func (p *pairRig) dialTLS(id tls.Certificate, hello string) (*tab, string) {
	p.t.Helper()
	c, err := tls.Dial("tcp", p.ctrlLn.Addr().String(), &tls.Config{
		Certificates: []tls.Certificate{id}, InsecureSkipVerify: true, MinVersion: tls.VersionTLS13})
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { c.Close() })
	tb := &tab{t: p.t, ctrl: c, lines: bufio.NewScanner(c)}
	tb.sendLine(hello)
	return tb, pairing.Fingerprint(c.ConnectionState().PeerCertificates[0].Raw)
}

func helloCommit(nonce []byte) string {
	return fmt.Sprintf(`{"type":"hello","proto":2,"device":"SM-X916B","panel":{"width":2960,"height":1848},"pairCommit":"%s"}`,
		base64.StdEncoding.EncodeToString(pairing.Commit(nonce)))
}

func (tb *tab) pairNonce() []byte {
	m := tb.expectType("pair")
	n, _ := base64.StdEncoding.DecodeString(m["nonce"].(string))
	return n
}

func TestPairingThenTrusted(t *testing.T) {
	p := newPairRig(t)
	id, tabFP := tabletID(t)
	tn := bytes.Repeat([]byte{7}, pairing.NonceSize)
	tb, macFP := p.dialTLS(id, helloCommit(tn))
	if macFP != p.macFP {
		t.Fatal("Mac certificate is not the identity")
	}
	mn := tb.pairNonce()
	tb.sendLine(fmt.Sprintf(`{"type":"pairReveal","nonce":"%s"}`, base64.StdEncoding.EncodeToString(tn)))
	tb.sendLine(`{"type":"pairConfirm","accept":true}`)
	tb.expectType("paired")
	tb.expectType("session")
	want, _ := pairing.Code(macFP, tabFP, mn, tn)
	p.mu.Lock()
	if len(p.codes) != 1 || p.codes[0] != want {
		t.Fatalf("Mac showed %v, tablet computes %s", p.codes, want)
	}
	p.mu.Unlock()
	tb.ctrl.Close()

	// The same tablet reconnects without pairing or a prompt.
	tb2, _ := p.dialTLS(id, `{"type":"hello","proto":2,"device":"SM-X916B","panel":{"width":2960,"height":1848}}`)
	tb2.expectType("session")
	p.mu.Lock()
	if len(p.codes) != 1 {
		t.Fatalf("asked again: %v", p.codes)
	}
	p.mu.Unlock()
	tb2.ctrl.Close()

	// A tablet that does not trust the Mac (its list was cleared) pairs again.
	tb3, _ := p.dialTLS(id, `{"type":"hello","proto":2,"device":"SM-X916B","pairRequest":true,"pairCommit":"`+
		base64.StdEncoding.EncodeToString(pairing.Commit(tn))+`"}`)
	tb3.pairNonce()
}

func TestPairingRejects(t *testing.T) {
	cases := []struct {
		name   string
		reveal []byte
		accept bool
		allow  bool
		code   string
	}{
		{"wrong nonce", bytes.Repeat([]byte{8}, pairing.NonceSize), true, true, "pair_failed"},
		{"tablet declines", nil, false, true, "not_approved"},
		{"Mac declines", nil, true, false, "not_approved"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newPairRig(t)
			p.allow = tc.allow
			id, _ := tabletID(t)
			tn := bytes.Repeat([]byte{7}, pairing.NonceSize)
			tb, _ := p.dialTLS(id, helloCommit(tn))
			tb.pairNonce()
			reveal := tn
			if tc.reveal != nil {
				reveal = tc.reveal
			}
			tb.sendLine(fmt.Sprintf(`{"type":"pairReveal","nonce":"%s"}`, base64.StdEncoding.EncodeToString(reveal)))
			tb.sendLine(fmt.Sprintf(`{"type":"pairConfirm","accept":%v}`, tc.accept))
			if m := tb.expectType("error"); m["code"] != tc.code {
				t.Fatalf("%v", m)
			}
			if p.engine.SessionID() != 0 {
				t.Fatal("session started")
			}
		})
	}
}

func TestUnpairedTabletWithoutCommit(t *testing.T) {
	p := newPairRig(t)
	id, _ := tabletID(t)
	tb, _ := p.dialTLS(id, helloV2)
	if m := tb.expectType("error"); m["code"] != "not_paired" {
		t.Fatalf("%v", m)
	}
}

func TestInputNeedsToken(t *testing.T) {
	r := newRig(t, nil)
	tb := r.connect()
	in, err := net.Dial("tcp", r.inLn.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	in.Write(bytes.Repeat([]byte{1}, InputTokenSize))
	in.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := in.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("wrong token: %v, want the connection closed", err)
	}
	_ = tb
}

// A recovery offer from a previously paired tablet must leave its foreground control socket usable.
func TestInputShareRecoveryKeepsControlSession(t *testing.T) {
	p := newPairRig(t)
	id, fp := tabletID(t)
	p.srv.Pairs.Add(fp, "test tablet")
	p.srv.OnInputShare = func(_ context.Context, h Hello, _ net.Addr, command string) InputShareReply {
		if command == "recover" && h.PeerFingerprint == fp {
			return InputShareReply{State: "offered"}
		}
		return InputShareReply{State: "ready", Transport: "adb"}
	}
	control, _ := p.dialTLS(id, `{"type":"hello","proto":2,"mode":"inputshare","inputShareAction":"status"}`)
	first := control.expectType("inputShare")
	if first["directRecovery"] != true || first["transport"] != "adb" {
		t.Fatal(first)
	}
	offer := fmt.Sprintf(`{"type":"inputShareRecovery","proto":2,"inputShareDirect":{"fingerprint":"%s"}}`, fp)
	renewal, _ := p.dialTLS(id, offer)
	if state := renewal.expectType("inputShareRecovery")["state"]; state != "offered" {
		t.Fatal(state)
	}
	other, _ := tabletID(t)
	unpaired, _ := p.dialTLS(other, offer)
	if code := unpaired.expectType("error")["code"]; code != "not_approved" {
		t.Fatal(code)
	}
	control.sendLine(`{"type":"inputShareCommand","command":"status"}`)
	if state := control.expectType("inputShare")["state"]; state != "ready" {
		t.Fatal(state)
	}
}
