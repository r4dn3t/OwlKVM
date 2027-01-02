package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CertFingerprint returns the canonical "sha256:<lowercase-hex>" fingerprint of a DER certificate.
func CertFingerprint(rawCert []byte) string {
	sum := sha256.Sum256(rawCert)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// NormalizeFingerprint normalizes user-provided fingerprints (trims spaces, strips colons, lowercases).
func NormalizeFingerprint(fp string) string {
	s := strings.ToLower(strings.TrimSpace(fp))
	s = strings.TrimPrefix(s, "sha256:")
	s = strings.ReplaceAll(s, ":", "")
	if s == "" {
		return ""
	}
	return "sha256:" + s
}

// EnsureServerCert loads an existing TLS cert/key pair or generates a new ECDSA P-256 self-signed pair.
func EnsureServerCert(certPath, keyPath string) (tls.Certificate, string, error) {
	if _, err := os.Stat(certPath); err == nil {
		if _, err := os.Stat(keyPath); err == nil {
			cert, err := tls.LoadX509KeyPair(certPath, keyPath)
			if err != nil {
				return tls.Certificate{}, "", fmt.Errorf("load TLS keypair: %w", err)
			}
			return cert, CertFingerprint(cert.Certificate[0]), nil
		}
	}

	if err := os.MkdirAll(filepath.Dir(certPath), 0755); err != nil {
		return tls.Certificate{}, "", fmt.Errorf("mkdir cert dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0755); err != nil {
		return tls.Certificate{}, "", fmt.Errorf("mkdir key dir: %w", err)
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("generate ECDSA key: %w", err)
	}

	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("generate serial: %w", err)
	}

	hostname, _ := os.Hostname()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "owlkvm-server",
			Organization: []string{"OwlKVM"},
		},
		NotBefore:             time.Now().Add(-5 * time.Minute),
		NotAfter:              time.Now().Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	if hostname != "" {
		tmpl.DNSNames = append(tmpl.DNSNames, hostname, hostname+".local")
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("create certificate: %w", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	keyBytes, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("marshal EC key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBytes})

	if err := os.WriteFile(certPath, certPEM, 0644); err != nil {
		return tls.Certificate{}, "", fmt.Errorf("write cert %s: %w", certPath, err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0600); err != nil {
		return tls.Certificate{}, "", fmt.Errorf("write key %s: %w", keyPath, err)
	}

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("parse generated keypair: %w", err)
	}
	return cert, CertFingerprint(derBytes), nil
}

// ServerTLSConfig returns a TLS 1.3 server config using the given certificate.
func ServerTLSConfig(cert tls.Certificate) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}
}

// ClientTLSConfig returns a TLS 1.3 client config that verifies the server's
// certificate via pinned SHA-256 fingerprint (or Trust-On-First-Use if enabled).
func ClientTLSConfig(pinnedFingerprint string, trustOnFirstUse bool, onTOFU func(fp string) error) *tls.Config {
	expected := NormalizeFingerprint(pinnedFingerprint)
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		// We intentionally skip CA chain verification and enforce strict
		// certificate fingerprint pinning in VerifyPeerCertificate below.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return fmt.Errorf("server presented no TLS certificate")
			}
			got := CertFingerprint(rawCerts[0])
			if expected != "" {
				if subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
					return fmt.Errorf("TLS certificate fingerprint mismatch! expected %s, got %s (possible MITM or server cert regenerated)", expected, got)
				}
				return nil
			}
			if trustOnFirstUse {
				if onTOFU != nil {
					if err := onTOFU(got); err != nil {
						return fmt.Errorf("save TOFU fingerprint: %w", err)
					}
				}
				return nil
			}
			return fmt.Errorf("server TLS fingerprint is not pinned (server presented %s); run `owlkvm pair` or set tls.server_fingerprint", got)
		},
	}
}

// FetchServerFingerprint dials addr over TLS 1.3 and returns the server's SHA-256 certificate fingerprint.
func FetchServerFingerprint(addr string, timeout time.Duration) (string, error) {
	dialer := &net.Dialer{Timeout: timeout}
	var gotFP string
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return fmt.Errorf("server presented no TLS certificate")
			}
			gotFP = CertFingerprint(rawCerts[0])
			return nil
		},
	}
	conn, err := tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	if err != nil {
		return "", err
	}
	_ = conn.Close()
	return gotFP, nil
}
