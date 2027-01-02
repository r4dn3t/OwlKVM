package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ServerTLSConfig configures TLS 1.3 on the Linux server.
type ServerTLSConfig struct {
	Enabled  bool   `yaml:"enabled"`
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}

// ClientTLSConfig configures TLS 1.3 and certificate pinning on the macOS client.
type ClientTLSConfig struct {
	Enabled           bool   `yaml:"enabled"`
	ServerFingerprint string `yaml:"server_fingerprint"`
	TrustOnFirstUse   bool   `yaml:"trust_on_first_use"`
}

// ClientEntry configures optional server-side IP pinning and shortcut slot for a client/target.
type ClientEntry struct {
	IP       string `yaml:"ip,omitempty" json:"ip,omitempty"`
	Shortcut int    `yaml:"shortcut,omitempty" json:"shortcut,omitempty"`
}

// LayoutDevicePos stores a device's top-left anchor in global 2D desk coordinates.
type LayoutDevicePos struct {
	X int `yaml:"x" json:"x"`
	Y int `yaml:"y" json:"y"`
}

// LayoutConfig configures the 2D multi-monitor desk topology and mouse edge-switching.
type LayoutConfig struct {
	EdgeEnabled     bool                       `yaml:"edge_enabled" json:"edge_enabled"`
	EdgeResistance  int                        `yaml:"edge_resistance" json:"edge_resistance"`
	LocalMouseScale float64                    `yaml:"local_mouse_scale,omitempty" json:"local_mouse_scale,omitempty"`
	Devices         map[string]LayoutDevicePos `yaml:"devices,omitempty" json:"devices,omitempty"`
}

// ServerConfig configures the Linux evdev input server.
type ServerConfig struct {
	Listen          string                 `yaml:"listen"`
	Token           string                 `yaml:"token"`
	TLS             ServerTLSConfig        `yaml:"tls"`
	Discovery       bool                   `yaml:"discovery"`
	Targets         []string               `yaml:"targets,omitempty"`
	TargetShortcuts map[int]string         `yaml:"target_shortcuts,omitempty"`
	Clients         map[string]ClientEntry `yaml:"clients,omitempty"`
	Layout          LayoutConfig           `yaml:"layout,omitempty"`
	Devices         []string               `yaml:"devices"`
	Hotkey          HotkeyConfig           `yaml:"hotkey"`
	Clipboard       bool                   `yaml:"clipboard"`
	ClipboardUser   string                 `yaml:"clipboard_user"`
}

// HotkeyConfig defines how to toggle control between local Linux and remote Mac.
// Mode can be "double_tap" (default, e.g. Key: "right_ctrl", WindowMs: 400)
// or "combo" (e.g. Keys: ["left_ctrl", "left_alt", "s"]).
type HotkeyConfig struct {
	Mode     string   `yaml:"mode"`
	Key      string   `yaml:"key"`
	WindowMs int      `yaml:"window_ms"`
	Keys     []string `yaml:"keys"`
}

// GazePose stores calibrated head-pose + pupil-offset coordinates.
type GazePose struct {
	Yaw    float64 `yaml:"yaw" json:"yaw"`
	Pitch  float64 `yaml:"pitch" json:"pitch"`
	PupilX float64 `yaml:"pupil_x" json:"pupil_x"`
	PupilY float64 `yaml:"pupil_y" json:"pupil_y"`
}

// GazeConfig configures optional macOS camera gaze/head-pose auto-switching.
type GazeConfig struct {
	Enabled        bool                `yaml:"enabled" json:"enabled"`
	FPS            int                 `yaml:"fps" json:"fps"`
	LookAtMacMs    int                 `yaml:"look_at_mac_ms" json:"look_at_mac_ms"`
	LookAwayMs     int                 `yaml:"look_away_ms" json:"look_away_ms"`
	ManualPauseSec int                 `yaml:"manual_pause_sec" json:"manual_pause_sec"`
	NoFaceTarget   string              `yaml:"no_face_target,omitempty" json:"no_face_target,omitempty"`
	Targets        map[string]GazePose `yaml:"targets,omitempty" json:"targets,omitempty"`
	MacPose        GazePose            `yaml:"mac_pose,omitempty" json:"mac_pose,omitempty"`
	LinuxPose      GazePose            `yaml:"linux_pose,omitempty" json:"linux_pose,omitempty"`
	YawWeight      float64             `yaml:"yaw_weight" json:"yaw_weight"`
	PitchWeight    float64             `yaml:"pitch_weight" json:"pitch_weight"`
	PupilWeight    float64             `yaml:"pupil_weight" json:"pupil_weight"`
	Margin         float64             `yaml:"margin" json:"margin"`
}

// PresenceConfig configures on-device face recognition auto-lock & auto-wake.
type PresenceConfig struct {
	Enabled        bool    `yaml:"enabled" json:"enabled"`
	LockAfterSec   int     `yaml:"lock_after_sec" json:"lock_after_sec"`
	MatchThreshold float64 `yaml:"match_threshold" json:"match_threshold"`
	UnlockLinux    bool    `yaml:"unlock_linux" json:"unlock_linux"`
	FacePrintFile  string  `yaml:"faceprint_file,omitempty" json:"faceprint_file,omitempty"`
}

// ClientConfig configures a lankvm input receiver client (macOS or Linux/Pi).
type ClientConfig struct {
	Name             string            `yaml:"name,omitempty"`
	Server           string            `yaml:"server"`
	Token            string            `yaml:"token"`
	TLS              ClientTLSConfig   `yaml:"tls"`
	Discovery        bool              `yaml:"discovery"`
	ReconnectMs      int               `yaml:"reconnect_ms"`
	MouseSensitivity float64           `yaml:"mouse_sensitivity"`
	ScrollSpeed      int               `yaml:"scroll_speed"`
	NaturalScroll    bool              `yaml:"natural_scroll"`
	SwapCtrlCmd      bool              `yaml:"swap_ctrl_cmd"`
	SuperIsCmd       bool              `yaml:"super_is_cmd"`
	KeyRemap         map[uint16]uint16 `yaml:"key_remap,omitempty"`
	Clipboard        bool              `yaml:"clipboard"`
	Gaze             GazeConfig        `yaml:"gaze"`
	Presence         PresenceConfig    `yaml:"presence"`
}

func DefaultServerConfig() ServerConfig {
	return ServerConfig{
		Listen: "0.0.0.0:24800",
		Token:  "change-me",
		TLS: ServerTLSConfig{
			Enabled:  true,
			CertFile: "/etc/lankvm/server.crt",
			KeyFile:  "/etc/lankvm/server.key",
		},
		Discovery: true,
		Targets:   []string{"local", "mac", "pi"},
		Devices: []string{
			"/dev/input/by-id/*-event-kbd",
			"/dev/input/by-id/*-event-mouse",
		},
		Hotkey: HotkeyConfig{
			Mode:     "double_tap",
			Key:      "right_ctrl",
			WindowMs: 400,
		},
		Clipboard:     true,
		ClipboardUser: "",
	}
}

func DefaultClientConfig() ClientConfig {
	return ClientConfig{
		Server: "10.10.20.50:24800",
		Token:  "change-me",
		TLS: ClientTLSConfig{
			Enabled:         true,
			TrustOnFirstUse: false,
		},
		Discovery:   true,
		ReconnectMs: 2000,
		MouseSensitivity: 1.0,
		ScrollSpeed:      3,
		NaturalScroll:    false,
		SwapCtrlCmd:      false,
		SuperIsCmd:       true,
		Clipboard:        true,
		Gaze: GazeConfig{
			Enabled:        false,
			FPS:            6,
			LookAtMacMs:    350,
			LookAwayMs:     500,
			ManualPauseSec: 10,
			MacPose:        GazePose{Yaw: 0.0, Pitch: 0.0, PupilX: 0.0, PupilY: 0.0},
			LinuxPose:      GazePose{Yaw: 0.45, Pitch: 0.0, PupilX: 0.25, PupilY: 0.0},
			YawWeight:      1.5,
			PitchWeight:    1.5,
			PupilWeight:    1.0,
			Margin:         0.10,
		},
		Presence: PresenceConfig{
			Enabled:        false,
			LockAfterSec:   20,
			MatchThreshold: 0.72,
			UnlockLinux:    false,
		},
	}
}

func LoadServerConfig(path string) (ServerConfig, error) {
	cfg := DefaultServerConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read server config: %w", err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse server config: %w", err)
	}
	cfg.Hotkey.Mode = strings.ToLower(strings.TrimSpace(cfg.Hotkey.Mode))
	if cfg.Hotkey.Mode == "" {
		cfg.Hotkey.Mode = "double_tap"
	}
	if cfg.Hotkey.WindowMs <= 0 {
		cfg.Hotkey.WindowMs = 400
	}
	if cfg.Listen == "" {
		cfg.Listen = "0.0.0.0:24800"
	}
	if cfg.TLS.CertFile == "" {
		cfg.TLS.CertFile = "/etc/lankvm/server.crt"
	}
	if cfg.TLS.KeyFile == "" {
		cfg.TLS.KeyFile = "/etc/lankvm/server.key"
	}
	if cfg.Token == "" {
		return cfg, fmt.Errorf("server config: token must not be empty")
	}
	return cfg, nil
}

func LoadClientConfig(path string) (ClientConfig, error) {
	cfg := DefaultClientConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read client config: %w", err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse client config: %w", err)
	}
	if cfg.Server == "" {
		if cfg.Discovery {
			cfg.Server = "auto"
		} else {
			return cfg, fmt.Errorf("client config: server must not be empty when discovery is disabled")
		}
	}
	if cfg.Token == "" {
		return cfg, fmt.Errorf("client config: token must not be empty")
	}
	if cfg.ReconnectMs <= 0 {
		cfg.ReconnectMs = 2000
	}
	if cfg.MouseSensitivity <= 0 {
		cfg.MouseSensitivity = 1.0
	}
	if cfg.ScrollSpeed <= 0 {
		cfg.ScrollSpeed = 3
	}
	if cfg.Gaze.FPS <= 0 {
		cfg.Gaze.FPS = 6
	}
	if cfg.Gaze.LookAtMacMs <= 0 {
		cfg.Gaze.LookAtMacMs = 350
	}
	if cfg.Gaze.LookAwayMs <= 0 {
		cfg.Gaze.LookAwayMs = 500
	}
	if cfg.Gaze.ManualPauseSec < 0 {
		cfg.Gaze.ManualPauseSec = 10
	}
	if cfg.Gaze.YawWeight == 0 && cfg.Gaze.PitchWeight == 0 && cfg.Gaze.PupilWeight == 0 {
		cfg.Gaze.YawWeight = 1.0
		cfg.Gaze.PitchWeight = 1.0
		cfg.Gaze.PupilWeight = 0.6
	}
	if cfg.Gaze.NoFaceTarget == "" {
		cfg.Gaze.NoFaceTarget = "local"
	}
	if cfg.Presence.LockAfterSec <= 0 {
		cfg.Presence.LockAfterSec = 20
	}
	if cfg.Presence.MatchThreshold <= 0 {
		cfg.Presence.MatchThreshold = 0.72
	}
	return cfg, nil
}

func SaveServerConfig(path string, cfg ServerConfig) error {
	out, err := yaml.Marshal(&cfg)
	if err != nil {
		return fmt.Errorf("marshal server config: %w", err)
	}
	return os.WriteFile(path, out, 0600)
}

func SaveClientConfig(path string, cfg ClientConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir client config dir: %w", err)
	}
	out, err := yaml.Marshal(&cfg)
	if err != nil {
		return fmt.Errorf("marshal client config: %w", err)
	}
	return os.WriteFile(path, out, 0600)
}
