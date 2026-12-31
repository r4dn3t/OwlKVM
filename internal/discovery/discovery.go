package discovery

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/grandcat/zeroconf"

	"lankvm/internal/tlsutil"
)

const (
	ServiceType = "_lankvm._tcp"
	Domain      = "local."
)

// DiscoveredServer describes a lankvm server found via mDNS/Bonjour.
type DiscoveredServer struct {
	Name        string
	Host        string
	Addr        string // host:port (prefers IPv4)
	Port        int
	Fingerprint string
}

// Advertiser wraps a running mDNS service registration.
type Advertiser struct {
	srv *zeroconf.Server
}

// Advertise registers this lankvm server on the local network via mDNS (_lankvm._tcp.local).
func Advertise(instanceName string, port int, fingerprint string) (*Advertiser, error) {
	if strings.TrimSpace(instanceName) == "" {
		h, err := os.Hostname()
		if err != nil || h == "" {
			h = "lankvm-server"
		}
		instanceName = h
	}
	txt := []string{"v=1"}
	if fp := tlsutil.NormalizeFingerprint(fingerprint); fp != "" {
		txt = append(txt, "fp="+fp)
	}
	srv, err := zeroconf.Register(instanceName, ServiceType, Domain, port, txt, nil)
	if err != nil {
		return nil, fmt.Errorf("mDNS register: %w", err)
	}
	return &Advertiser{srv: srv}, nil
}

func (a *Advertiser) Close() {
	if a != nil && a.srv != nil {
		a.srv.Shutdown()
	}
}

func parseFingerprintTXT(txt []string) string {
	for _, entry := range txt {
		if strings.HasPrefix(entry, "fp=") {
			return tlsutil.NormalizeFingerprint(strings.TrimPrefix(entry, "fp="))
		}
	}
	return ""
}

func pickBestIP(v4 []net.IP, v6 []net.IP) string {
	for _, ip := range v4 {
		if ip != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
			return ip.String()
		}
	}
	for _, ip := range v4 {
		if ip != nil {
			return ip.String()
		}
	}
	for _, ip := range v6 {
		if ip != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
			return ip.String()
		}
	}
	return ""
}

// Discover browses the LAN for _lankvm._tcp.local services for up to timeout.
// If expectedFingerprint is non-empty, returns immediately once a matching server is found.
func Discover(ctx context.Context, timeout time.Duration, expectedFingerprint string) ([]DiscoveredServer, error) {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	wantFP := tlsutil.NormalizeFingerprint(expectedFingerprint)

	resolver, err := zeroconf.NewResolver(nil)
	if err != nil {
		return nil, fmt.Errorf("mDNS resolver: %w", err)
	}

	browseCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	entries := make(chan *zeroconf.ServiceEntry, 16)
	var results []DiscoveredServer
	seen := make(map[string]bool)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for entry := range entries {
			ip := pickBestIP(entry.AddrIPv4, entry.AddrIPv6)
			if ip == "" || entry.Port <= 0 {
				continue
			}
			addr := net.JoinHostPort(ip, fmt.Sprintf("%d", entry.Port))
			if seen[addr] {
				continue
			}
			seen[addr] = true
			ds := DiscoveredServer{
				Name:        entry.Instance,
				Host:        strings.TrimSuffix(entry.HostName, "."),
				Addr:        addr,
				Port:        entry.Port,
				Fingerprint: parseFingerprintTXT(entry.Text),
			}
			results = append(results, ds)
			if wantFP != "" && ds.Fingerprint == wantFP {
				cancel()
			}
		}
	}()

	if err := resolver.Browse(browseCtx, ServiceType, Domain, entries); err != nil {
		return nil, fmt.Errorf("mDNS browse: %w", err)
	}
	<-browseCtx.Done()
	<-done

	return results, nil
}

// ResolveAuto discovers a single best server address via mDNS.
func ResolveAuto(ctx context.Context, timeout time.Duration, expectedFingerprint string) (DiscoveredServer, error) {
	servers, err := Discover(ctx, timeout, expectedFingerprint)
	if err != nil {
		return DiscoveredServer{}, err
	}
	if len(servers) == 0 {
		return DiscoveredServer{}, fmt.Errorf("no lankvm server found on LAN via mDNS (%s)", ServiceType)
	}
	wantFP := tlsutil.NormalizeFingerprint(expectedFingerprint)
	if wantFP != "" {
		for _, s := range servers {
			if s.Fingerprint == wantFP {
				return s, nil
			}
		}
	}
	return servers[0], nil
}
