package protocol

import (
	"encoding/binary"
	"fmt"
	"io"
)

const (
	MsgAuth         byte = 1
	MsgAuthOK       byte = 2
	MsgAuthErr      byte = 3
	MsgInput        byte = 4
	MsgSwitch       byte = 5
	MsgClipboard    byte = 6
	MsgClipboardReq byte = 7
	MsgPing         byte = 8
	MsgPong         byte = 9
	MsgSwitchReq    byte = 10
	MsgActiveTarget byte = 11
	MsgGazeToggle   byte = 12
	MsgClipboardImg byte = 13
	MsgDeskAction   byte = 14
	MsgClientList   byte = 15
	MsgClientConfig byte = 16
	MsgMonitors     byte = 17
	MsgLayoutState  byte = 18
	MsgLayoutUpdate byte = 19
	MsgEdgeCross    byte = 20
	MsgWarpCursor   byte = 21
	MsgOwlToggle    byte = 22
	MsgExtendStart  byte = 23
	MsgExtendStop   byte = 24
	MsgVideoFrame   byte = 25
)

// ExtendStartRequest initiates an extended display stream from SourceDevice -> TargetDevice/TargetMonitor.
type ExtendStartRequest struct {
	SourceDevice  string `json:"source_device"`
	TargetDevice  string `json:"target_device"`
	TargetMonitor string `json:"target_monitor"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	FPS           int    `json:"fps"`
}

// MonitorRect describes one physical display attached to a device (in device-local logical pixels).
type MonitorRect struct {
	Name         string  `yaml:"name,omitempty" json:"name"`
	X            int     `yaml:"x" json:"x"`
	Y            int     `yaml:"y" json:"y"`
	Width        int     `yaml:"width" json:"width"`
	Height       int     `yaml:"height" json:"height"`
	PhysWidthMM  int     `yaml:"phys_width_mm,omitempty" json:"phys_width_mm,omitempty"`
	PhysHeightMM int     `yaml:"phys_height_mm,omitempty" json:"phys_height_mm,omitempty"`
	RefreshHz    float64 `yaml:"refresh_hz,omitempty" json:"refresh_hz,omitempty"`
	Primary      bool    `yaml:"primary,omitempty" json:"primary,omitempty"`
}

// DeviceLayoutNode describes a device's 2D position on the virtual desk plus its attached monitors.
type DeviceLayoutNode struct {
	Name     string        `json:"name"`
	X        int           `json:"x"`
	Y        int           `json:"y"`
	Online   bool          `json:"online"`
	Active   bool          `json:"active"`
	IsLocal  bool          `json:"is_local,omitempty"`
	Monitors []MonitorRect `json:"monitors"`
}

// LayoutState is broadcast by the server to HUD clients.
type LayoutState struct {
	EdgeEnabled     bool               `json:"edge_enabled"`
	EdgeResistance  int                `json:"edge_resistance"`
	LocalMouseScale float64            `json:"local_mouse_scale"`
	Devices         []DeviceLayoutNode `json:"devices"`
}

// LayoutUpdate is sent by the HUD to save updated 2D desk positions and edge-switching settings.
type LayoutUpdate struct {
	EdgeEnabled     bool              `json:"edge_enabled"`
	EdgeResistance  int               `json:"edge_resistance"`
	LocalMouseScale float64           `json:"local_mouse_scale"`
	Positions       map[string][2]int `json:"positions"` // device name -> [x, y]
}

// EdgeCrossEvent is sent by a client when the user pushes the mouse past an outer monitor edge.
type EdgeCrossEvent struct {
	Edge string  `json:"edge"` // "left", "right", "top", "bottom"
	X    float64 `json:"x"`    // device-local cursor X at crossing
	Y    float64 `json:"y"`    // device-local cursor Y at crossing
}

// WarpCursorEvent instructs a client to warp its cursor to exact device-local coordinates.
type WarpCursorEvent struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// ClientStatus describes a server-known target/client for live management UIs.
type ClientStatus struct {
	Name     string `json:"name"`
	IP       string `json:"ip,omitempty"`
	PinnedIP string `json:"pinned_ip,omitempty"`
	Online   bool   `json:"online"`
	Active   bool   `json:"active"`
	Shortcut int    `json:"shortcut"`
	IsLocal  bool   `json:"is_local,omitempty"`
}

// ClientConfigUpdate is sent by a trusted client UI to update a target's shortcut or pinned IP.
type ClientConfigUpdate struct {
	Name     string `json:"name"`
	PinnedIP string `json:"pinned_ip"`
	Shortcut int    `json:"shortcut"`
	Remove   bool   `json:"remove,omitempty"`
}

// MaxPayloadSize limits clipboard/auth payload size (16 MB for high-DPI PNG screenshots).
const MaxPayloadSize = 16 * 1024 * 1024

// InputEvent mirrors the essential fields of Linux evdev input_event.
type InputEvent struct {
	Type  uint16
	Code  uint16
	Value int32
}

// Frame is a single length-prefixed protocol message.
type Frame struct {
	Type    byte
	Payload []byte
}

func WriteFrame(w io.Writer, msgType byte, payload []byte) error {
	if len(payload) > MaxPayloadSize {
		return fmt.Errorf("payload too large: %d > %d", len(payload), MaxPayloadSize)
	}
	var hdr [5]byte
	hdr[0] = msgType
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	size := binary.BigEndian.Uint32(hdr[1:5])
	if size > MaxPayloadSize {
		return Frame{}, fmt.Errorf("incoming frame too large: %d", size)
	}
	var payload []byte
	if size > 0 {
		payload = make([]byte, size)
		if _, err := io.ReadFull(r, payload); err != nil {
			return Frame{}, err
		}
	}
	return Frame{Type: hdr[0], Payload: payload}, nil
}

func EncodeInputEvent(ev InputEvent) []byte {
	var buf [8]byte
	binary.BigEndian.PutUint16(buf[0:2], ev.Type)
	binary.BigEndian.PutUint16(buf[2:4], ev.Code)
	binary.BigEndian.PutUint32(buf[4:8], uint32(ev.Value))
	return buf[:]
}

func DecodeInputEvent(b []byte) (InputEvent, error) {
	if len(b) != 8 {
		return InputEvent{}, fmt.Errorf("invalid input event length: %d", len(b))
	}
	return InputEvent{
		Type:  binary.BigEndian.Uint16(b[0:2]),
		Code:  binary.BigEndian.Uint16(b[2:4]),
		Value: int32(binary.BigEndian.Uint32(b[4:8])),
	}, nil
}

// EncodeAuth packs token and optional client target name as "<token>\x00<name>".
func EncodeAuth(token, name string) []byte {
	if name == "" {
		return []byte(token)
	}
	out := make([]byte, 0, len(token)+1+len(name))
	out = append(out, token...)
	out = append(out, 0)
	out = append(out, name...)
	return out
}

// DecodeAuth unpacks "<token>\x00<name>" (or legacy "<token>", defaulting name to "mac").
func DecodeAuth(b []byte) (token, name string) {
	for i, c := range b {
		if c == 0 {
			return string(b[:i]), string(b[i+1:])
		}
	}
	return string(b), "mac"
}

// DecodeSwitchTarget interprets MsgSwitchReq payloads:
// legacy 1-byte (0 -> "local", 1 -> senderName) or UTF-8 target name ("local", "mac", "pi").
func DecodeSwitchTarget(b []byte, senderName string) string {
	if len(b) == 0 {
		return "local"
	}
	if len(b) == 1 {
		if b[0] == 0 {
			return "local"
		}
		if b[0] == 1 {
			if senderName != "" {
				return senderName
			}
			return "mac"
		}
	}
	return string(b)
}
