package pairing

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The vector is shared with the tablet's PairingTest.
func TestCodeVector(t *testing.T) {
	mac := strings.Repeat("11", 32)
	tab := strings.Repeat("22", 32)
	mn := bytes.Repeat([]byte{3}, NonceSize)
	tn := bytes.Repeat([]byte{4}, NonceSize)
	code, err := Code(mac, tab, mn, tn)
	if err != nil {
		t.Fatal(err)
	}
	if code != codeVector {
		t.Fatalf("code %s", code)
	}
	if c2, _ := Code(tab, mac, mn, tn); c2 == code {
		t.Fatal("code must depend on which side is which")
	}
	if _, err := Code(mac, tab, mn[:5], tn); err == nil {
		t.Fatal("short nonce accepted")
	}
	if got := Commit(tn); len(got) != 32 || bytes.Equal(got, Commit(mn)) {
		t.Fatalf("commit %x", got)
	}
}

const codeVector = "870987"

func TestIdentityPersists(t *testing.T) {
	p := filepath.Join(t.TempDir(), "id", "identity.pem")
	a, err := LoadIdentity(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadIdentity(p)
	if err != nil {
		t.Fatal(err)
	}
	if Fingerprint(a.Certificate[0]) != Fingerprint(b.Certificate[0]) {
		t.Fatal("identity changed on reload")
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
}

func TestStore(t *testing.T) {
	p := filepath.Join(t.TempDir(), "trusted.json")
	s := OpenStore(p)
	if s.Trusted("aa") {
		t.Fatal("empty store trusts")
	}
	s.Add("aa", "SM-X916B")
	s.Add("bb", "other")
	if !OpenStore(p).Trusted("aa") {
		t.Fatal("not persisted")
	}
	s.Remove("aa")
	if l := OpenStore(p).List(); len(l) != 1 || l[0].Fingerprint != "bb" || l[0].Name != "other" {
		t.Fatalf("list %+v", l)
	}
	s.Remove("")
	if len(OpenStore(p).List()) != 0 {
		t.Fatal("remove all")
	}
}
