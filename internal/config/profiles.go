package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Profile represents a switchable OwlKVM desk/connection profile (Server or Client mode).
type Profile struct {
	ID                string `yaml:"id" json:"id"`
	Name              string `yaml:"name" json:"name"`
	Role              string `yaml:"role" json:"role"`                                     // "client" or "server"
	DeviceName        string `yaml:"device_name" json:"device_name"`                       // e.g. "mac", "macbook-pro"
	ServerAddr        string `yaml:"server_addr,omitempty" json:"server_addr"`             // client mode: host:port (empty = mDNS auto)
	ListenAddr        string `yaml:"listen_addr,omitempty" json:"listen_addr"`             // server mode: default 0.0.0.0:24800
	Token             string `yaml:"token" json:"token"`                                   // shared secret token
	TLSEnabled        bool   `yaml:"tls_enabled" json:"tls_enabled"`                       // TLS 1.3 encryption
	TrustOnFirstUse   bool   `yaml:"trust_on_first_use" json:"trust_on_first_use"`         // TOFU pinning for client
	ServerFingerprint string `yaml:"server_fingerprint,omitempty" json:"server_fingerprint"` // pinned sha256:...
	EdgeEnabled       bool   `yaml:"edge_enabled" json:"edge_enabled"`                     // server mode 2D edge switching
}

// ProfileStore persists all user-defined profiles, the active profile ID, and master KVM enable state.
type ProfileStore struct {
	ActiveProfile string    `yaml:"active_profile" json:"active_profile"`
	KVMDisabled   bool      `yaml:"kvm_disabled,omitempty" json:"kvm_disabled,omitempty"`
	Profiles      []Profile `yaml:"profiles" json:"profiles"`
}

// DefaultProfilesPath returns ~/.config/owlkvm/profiles.yaml.
func DefaultProfilesPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "owlkvm", "profiles.yaml")
}

// DefaultServerCertPaths returns user-writable TLS cert/key paths for macOS/desktop server mode.
func DefaultServerCertPaths() (string, string) {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".config", "owlkvm")
	return filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
}

// NormalizeRole returns "server" or "client".
func NormalizeRole(r string) string {
	if strings.EqualFold(strings.TrimSpace(r), "server") {
		return "server"
	}
	return "client"
}

// Active returns the currently selected Profile (or the first profile if ActiveProfile is unset).
func (s ProfileStore) Active() Profile {
	for _, p := range s.Profiles {
		if p.ID == s.ActiveProfile {
			p.Role = NormalizeRole(p.Role)
			return p
		}
	}
	if len(s.Profiles) > 0 {
		p := s.Profiles[0]
		p.Role = NormalizeRole(p.Role)
		return p
	}
	return Profile{
		ID:              "default",
		Name:            "Default (Client)",
		Role:            "client",
		DeviceName:      "mac",
		ListenAddr:      "0.0.0.0:24800",
		TLSEnabled:      true,
		TrustOnFirstUse: true,
	}
}

// LoadProfileStore loads ~/.config/owlkvm/profiles.yaml, auto-migrating from a legacy
// client.yaml on first run so existing setups continue working seamlessly.
func LoadProfileStore(profilesPath, legacyClientCfgPath string) (ProfileStore, error) {
	if profilesPath == "" {
		profilesPath = DefaultProfilesPath()
	}
	if data, err := os.ReadFile(profilesPath); err == nil {
		var st ProfileStore
		if err := yaml.Unmarshal(data, &st); err != nil {
			return ProfileStore{}, fmt.Errorf("parse profiles %s: %w", profilesPath, err)
		}
		for i := range st.Profiles {
			st.Profiles[i].Role = NormalizeRole(st.Profiles[i].Role)
			if st.Profiles[i].ListenAddr == "" {
				st.Profiles[i].ListenAddr = "0.0.0.0:24800"
			}
			if st.Profiles[i].DeviceName == "" {
				st.Profiles[i].DeviceName = "mac"
			}
		}
		if len(st.Profiles) > 0 {
			if st.ActiveProfile == "" {
				st.ActiveProfile = st.Profiles[0].ID
			}
			return st, nil
		}
	}

	// First run: bootstrap from legacy client.yaml if present.
	def := Profile{
		ID:              "default",
		Name:            "Home Desk (Client)",
		Role:            "client",
		DeviceName:      "mac",
		ListenAddr:      "0.0.0.0:24800",
		TLSEnabled:      true,
		TrustOnFirstUse: true,
		EdgeEnabled:     true,
	}
	if legacyClientCfgPath != "" {
		if c, err := LoadClientConfig(legacyClientCfgPath); err == nil {
			if c.Name != "" {
				def.DeviceName = c.Name
			}
			def.ServerAddr = c.Server
			def.Token = c.Token
			def.TLSEnabled = c.TLS.Enabled
			def.TrustOnFirstUse = c.TLS.TrustOnFirstUse
			def.ServerFingerprint = c.TLS.ServerFingerprint
		}
	}
	macSrv := Profile{
		ID:              "mac-server",
		Name:            "Mac-to-Mac Host (Server)",
		Role:            "server",
		DeviceName:      def.DeviceName,
		ListenAddr:      "0.0.0.0:24800",
		Token:           def.Token,
		TLSEnabled:      true,
		TrustOnFirstUse: true,
		EdgeEnabled:     true,
	}
	st := ProfileStore{
		ActiveProfile: def.ID,
		Profiles:      []Profile{def, macSrv},
	}
	_ = SaveProfileStore(profilesPath, st)
	return st, nil
}

// SaveProfileStore writes profiles.yaml atomically.
func SaveProfileStore(profilesPath string, st ProfileStore) error {
	if profilesPath == "" {
		profilesPath = DefaultProfilesPath()
	}
	if err := os.MkdirAll(filepath.Dir(profilesPath), 0o755); err != nil {
		return err
	}
	data, err := yaml.Marshal(st)
	if err != nil {
		return err
	}
	tmp := profilesPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, profilesPath)
}

// ApplyToClientConfig overlays a Client Profile onto a loaded ClientConfig
// (preserving Gaze calibrations, OwlWatch faceprints, sensitivity, etc.).
func (p Profile) ApplyToClientConfig(base ClientConfig) ClientConfig {
	cfg := base
	if p.DeviceName != "" {
		cfg.Name = p.DeviceName
	}
	srv := strings.TrimSpace(p.ServerAddr)
	if srv != "" && !strings.Contains(srv, ":") {
		srv += ":24800"
	}
	cfg.Server = srv
	if cfg.Server == "" {
		cfg.Discovery = true
	}
	if p.Token != "" {
		cfg.Token = p.Token
	}
	cfg.TLS.Enabled = p.TLSEnabled
	cfg.TLS.TrustOnFirstUse = p.TrustOnFirstUse
	cfg.TLS.ServerFingerprint = strings.TrimSpace(p.ServerFingerprint)
	return cfg
}

// ToServerConfig converts a Server Profile into a ready-to-run ServerConfig.
func (p Profile) ToServerConfig() ServerConfig {
	cfg := DefaultServerConfig()
	cfg.Targets = nil // auto-discover connected clients dynamically (works for Mac-to-Mac & Mac-to-Linux!)
	if strings.TrimSpace(p.ListenAddr) != "" {
		cfg.Listen = strings.TrimSpace(p.ListenAddr)
	}
	cfg.Token = p.Token
	cfg.TLS.Enabled = p.TLSEnabled
	certPath, keyPath := DefaultServerCertPaths()
	cfg.TLS.CertFile = certPath
	cfg.TLS.KeyFile = keyPath
	cfg.Discovery = true
	cfg.Clipboard = true
	cfg.Layout.EdgeEnabled = p.EdgeEnabled
	if cfg.Layout.EdgeResistance <= 0 {
		cfg.Layout.EdgeResistance = 35
	}
	return cfg
}
