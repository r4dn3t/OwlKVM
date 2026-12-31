package discovery

import (
	"net"
	"testing"
)

func TestParseFingerprintAndPickIP(t *testing.T) {
	fp := parseFingerprintTXT([]string{"v=1", "fp=SHA256:AABBCC"})
	if fp != "sha256:aabbcc" {
		t.Fatalf("got %q, want sha256:aabbcc", fp)
	}

	got := pickBestIP(
		[]net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("10.10.20.50")},
		[]net.IP{net.ParseIP("::1")},
	)
	if got != "10.10.20.50" {
		t.Fatalf("got %q, want 10.10.20.50", got)
	}
}
