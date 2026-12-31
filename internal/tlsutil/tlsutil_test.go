package tlsutil

import (
	"crypto/tls"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureCertAndPinning(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")

	cert1, fp1, err := EnsureServerCert(certPath, keyPath)
	if err != nil {
		t.Fatalf("EnsureServerCert 1: %v", err)
	}
	if !strings.HasPrefix(fp1, "sha256:") || len(fp1) != 7+64 {
		t.Fatalf("unexpected fingerprint format: %q", fp1)
	}

	// Second call must reload the same cert with identical fingerprint
	_, fp2, err := EnsureServerCert(certPath, keyPath)
	if err != nil {
		t.Fatalf("EnsureServerCert 2: %v", err)
	}
	if fp1 != fp2 {
		t.Fatalf("fingerprint changed across reload: %s vs %s", fp1, fp2)
	}

	// Start TLS 1.3 listener on localhost
	ln, err := tls.Listen("tcp", "127.0.0.1:0", ServerTLSConfig(cert1))
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
	}
	defer ln.Close()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// Complete TLS handshake on server side
			if tc, ok := c.(*tls.Conn); ok {
				_ = tc.Handshake()
			}
			_ = c.Close()
		}
	}()

	addr := ln.Addr().String()

	// 1. Matching pinned fingerprint -> must succeed with TLS 1.3
	c1, err := tls.Dial("tcp", addr, ClientTLSConfig(fp1, false, nil))
	if err != nil {
		t.Fatalf("expected pinned dial to succeed, got: %v", err)
	}
	if c1.ConnectionState().Version != tls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3, got 0x%x", c1.ConnectionState().Version)
	}
	_ = c1.Close()

	// 2. Mismatched fingerprint -> must FAIL
	badFP := "sha256:" + strings.Repeat("0", 64)
	if c2, err := tls.Dial("tcp", addr, ClientTLSConfig(badFP, false, nil)); err == nil {
		_ = c2.Close()
		t.Fatal("expected mismatched fingerprint to fail")
	}

	// 3. Unpinned without TOFU -> must FAIL
	if c3, err := tls.Dial("tcp", addr, ClientTLSConfig("", false, nil)); err == nil {
		_ = c3.Close()
		t.Fatal("expected unpinned non-TOFU dial to fail")
	}

	// 4. Unpinned with TOFU -> must succeed and invoke callback with fp1
	var savedFP string
	c4, err := tls.Dial("tcp", addr, ClientTLSConfig("", true, func(fp string) error {
		savedFP = fp
		return nil
	}))
	if err != nil {
		t.Fatalf("expected TOFU dial to succeed, got: %v", err)
	}
	_ = c4.Close()
	if savedFP != fp1 {
		t.Fatalf("TOFU callback got %q, want %q", savedFP, fp1)
	}

	// Sanity check FetchServerFingerprint
	gotFP, err := FetchServerFingerprint(addr, 0)
	if err != nil || gotFP != fp1 {
		t.Fatalf("FetchServerFingerprint got (%q, %v), want %q", gotFP, err, fp1)
	}
	_ = net.TCPAddr{}
}
