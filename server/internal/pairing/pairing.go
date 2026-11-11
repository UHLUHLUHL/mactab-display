// Package pairing holds the Mac's TLS identity, the tablets it trusts, and the
// short authentication string both screens show while pairing (protocol v2
// section 6.5).
//
// The control channel is TLS 1.3 with a self-signed certificate on each side.
// Neither side can verify the other's certificate on first contact, so pairing
// binds the two certificate fingerprints into a 6-digit code that the user
// compares on both screens. The tablet commits to its nonce before it sees the
// Mac's, so a man in the middle, who runs two separate TLS sessions, cannot pick
// values that make the two codes match except by a 1-in-a-million guess.
package pairing

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// NonceSize is the length of each side's pairing nonce.
const NonceSize = 32

const (
	commitLabel = "MacTab pair commit v1"
	codeLabel   = "MacTab pair code v1"
)

// Dir is ~/Library/Application Support/MacTab, or "" if it cannot be found.
func Dir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "MacTab")
}

// LoadIdentity reads the Mac's certificate and key from path, creating them
// (ECDSA P-256, self-signed, private file) if the file does not exist.
func LoadIdentity(path string) (tls.Certificate, error) {
	if b, err := os.ReadFile(path); err == nil {
		var certPEM, keyPEM []byte
		for rest := b; ; {
			var blk *pem.Block
			blk, rest = pem.Decode(rest)
			if blk == nil {
				break
			}
			switch blk.Type {
			case "CERTIFICATE":
				certPEM = pem.EncodeToMemory(blk)
			case "PRIVATE KEY":
				keyPEM = pem.EncodeToMemory(blk)
			}
		}
		return tls.X509KeyPair(certPEM, keyPEM)
	} else if !errors.Is(err, os.ErrNotExist) {
		return tls.Certificate{}, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	host, _ := os.Hostname()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "MacTab " + host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(30, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	pk, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	var out bytes.Buffer
	pem.Encode(&out, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	pem.Encode(&out, &pem.Block{Type: "PRIVATE KEY", Bytes: pk})
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return tls.Certificate{}, err
	}
	if err := writeFile(path, out.Bytes(), 0o600); err != nil {
		return tls.Certificate{}, err
	}
	return LoadIdentity(path)
}

// ServerConfig is the control channel's TLS configuration: TLS 1.3 only, and a
// client certificate is required (its signature is checked by the handshake;
// whether it is trusted is decided by fingerprint after hello).
func ServerConfig(id tls.Certificate) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{id},
		MinVersion:   tls.VersionTLS13,
		ClientAuth:   tls.RequireAnyClientCert,
	}
}

// Fingerprint is the SHA-256 of a DER certificate, as lowercase hex.
func Fingerprint(der []byte) string {
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:])
}

// Commit is the tablet's commitment to its nonce, sent in hello.
func Commit(nonce []byte) []byte {
	h := sha256.New()
	h.Write([]byte(commitLabel))
	h.Write(nonce)
	return h.Sum(nil)
}

// Code is the 6-digit string both screens show. Fingerprints are hex
// (Fingerprint); the hash takes their raw 32 bytes.
func Code(macFP, tabFP string, macNonce, tabNonce []byte) (string, error) {
	m, err1 := hex.DecodeString(macFP)
	t, err2 := hex.DecodeString(tabFP)
	if err1 != nil || err2 != nil || len(m) != sha256.Size || len(t) != sha256.Size {
		return "", errors.New("pairing: bad fingerprint")
	}
	if len(macNonce) != NonceSize || len(tabNonce) != NonceSize {
		return "", errors.New("pairing: bad nonce")
	}
	h := sha256.New()
	h.Write([]byte(codeLabel))
	h.Write(m)
	h.Write(t)
	h.Write(macNonce)
	h.Write(tabNonce)
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(h.Sum(nil)[:4])%1_000_000), nil
}

func writeFile(path string, b []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
