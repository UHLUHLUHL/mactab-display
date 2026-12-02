package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/luke/android-mac/server/internal/session"
)

func TestBackgroundHandoffRequiresIdleSelectedTablet(t *testing.T) {
	m := newInputShareManager(t.TempDir(), nil)
	fp := strings.Repeat("a", 64)
	workerFP := strings.Repeat("d", 64)
	h := session.Hello{PeerFingerprint: fp, Device: "SM-X910", InputShareDirect: &session.InputShareDirectInfo{
		Port: 19444, Fingerprint: fp, ServerFingerprint: workerFP, Token: strings.Repeat("b", 64),
	}}
	remote := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 32000}
	for _, tc := range []struct {
		name, selected string
		idle           bool
		want           string
	}{
		{"remote cursor", fp, false, "idle"},
		{"another tablet", strings.Repeat("c", 64), true, "idle"},
		{"matching idle tablet", fp, true, "offered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := inputShareStatus{PID: os.Getpid(), AllowDirectRecovery: tc.idle, TabletFingerprint: tc.selected}
			b, err := json.Marshal(st)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(m.statusPath(), b, 0600); err != nil {
				t.Fatal(err)
			}
			r := m.handleRemote(context.Background(), h, remote, "recover")
			if r.State != tc.want {
				t.Fatalf("got %s, want %s", r.State, tc.want)
			}
			data, err := os.ReadFile(m.directHandoffPath() + ".recovery")
			if r.State != "offered" {
				if !os.IsNotExist(err) {
					t.Fatal("unexpected handoff", err)
				}
				return
			}
			var got directTabletHandoff
			if err != nil || json.Unmarshal(data, &got) != nil || got.Port != 19444 || got.Fingerprint != workerFP || got.TabletFingerprint != fp || got.Token != h.InputShareDirect.Token {
				t.Fatal("invalid recovery handoff")
			}
		})
	}
}
