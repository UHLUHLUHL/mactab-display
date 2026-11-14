package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

type desktopSecurity struct {
	Certificate        tls.Certificate
	Token, Fingerprint string
}

func loadDesktopSecurity(tokenOverride string) (desktopSecurity, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return desktopSecurity{}, err
	}
	dir = filepath.Join(dir, "MacTabInputShareWindows")
	return loadDesktopSecurityAt(dir, tokenOverride)
}
func loadDesktopSecurityAt(dir, tokenOverride string) (desktopSecurity, error) {
	var err error
	if err = os.MkdirAll(dir, 0700); err != nil {
		return desktopSecurity{}, err
	}
	certPath, keyPath := filepath.Join(dir, "identity.pem"), filepath.Join(dir, "identity-key.pem")
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		// Never silently replace an existing identity and invalidate trusted peers.
		if _, e := os.Stat(certPath); e == nil {
			return desktopSecurity{}, err
		}
		key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if e != nil {
			return desktopSecurity{}, e
		}
		serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
		if e != nil {
			return desktopSecurity{}, e
		}
		now := time.Now()
		template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "MacTab Windows Input Share"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, DNSNames: []string{"mactab-input.local"}}
		der, e := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
		if e != nil {
			return desktopSecurity{}, e
		}
		keyDER, e := x509.MarshalPKCS8PrivateKey(key)
		if e != nil {
			return desktopSecurity{}, e
		}
		if e = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0600); e != nil {
			return desktopSecurity{}, e
		}
		if e = os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); e != nil {
			return desktopSecurity{}, e
		}
		cert, err = tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			return desktopSecurity{}, err
		}
	}
	token := tokenOverride
	if token == "" {
		path := filepath.Join(dir, "connection-key")
		if data, e := os.ReadFile(path); e == nil {
			token = string(data)
		} else if !os.IsNotExist(e) {
			return desktopSecurity{}, e
		}
		if token == "" {
			data := make([]byte, 32)
			if _, e := rand.Read(data); e != nil {
				return desktopSecurity{}, e
			}
			token = hex.EncodeToString(data)
			if e := os.WriteFile(path, []byte(token), 0600); e != nil {
				return desktopSecurity{}, e
			}
		}
	}
	digest := sha256.Sum256(cert.Certificate[0])
	return desktopSecurity{Certificate: cert, Token: token, Fingerprint: hex.EncodeToString(digest[:])}, nil
}
