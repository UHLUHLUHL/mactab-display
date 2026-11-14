package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDesktopIdentityAndKeyPersist(t *testing.T) {
	dir := t.TempDir()
	a, err := loadDesktopSecurityAt(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := loadDesktopSecurityAt(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if a.Fingerprint != b.Fingerprint || a.Token != b.Token || len(a.Token) != 64 {
		t.Fatal("identity was replaced")
	}
	if a.Certificate.PrivateKey == nil {
		t.Fatal("no private key")
	}
}
func TestCorruptExistingIdentityIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "identity.pem"), []byte("invalid"), 0600)
	if _, err := loadDesktopSecurityAt(dir, ""); err == nil {
		t.Fatal("corrupt identity silently replaced")
	}
}
