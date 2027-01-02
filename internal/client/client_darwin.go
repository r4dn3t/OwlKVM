//go:build darwin

package client

/*
#cgo LDFLAGS: -framework CoreGraphics -framework ApplicationServices -framework IOKit
#include "cg_darwin.h"
*/
import "C"

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lankvm/internal/clipboard"
	"lankvm/internal/config"
	"lankvm/internal/discovery"
	"lankvm/internal/display"
	"lankvm/internal/gaze"
	"lankvm/internal/protocol"
	"lankvm/internal/tlsutil"
)

const (
	evKey = 0x01
	evRel = 0x02

	relX      = 0x00
	relY      = 0x01
	relHWheel = 0x06
	relWheel  = 0x08

	btnLeft   = 272
	btnRight  = 273
	btnMiddle = 274
	btnSide   = 275
	btnExtra  = 276

	keyLeftCtrl   = 29
	keyLeftShift  = 42
	keyRightShift = 54
	keyLeftAlt    = 56
	keyCapsLock   = 58
	keyRightCtrl  = 97
	keyRightAlt   = 100
	keyLeftSuper  = 125
	keyRightSuper = 126
)

type StatusFunc func(connected bool, serverAddr, activeTarget string, gazeOn, edgeOn, owlWatchOn bool)

type Client struct {
	cfg     config.ClientConfig
	cfgPath string
	clip    *clipboard.DarwinClipboard

	wmu        sync.Mutex
	statusMu   sync.Mutex
	onStatus    StatusFunc
	connAddr    string
	connUp      bool
	lastConnErr string
	activeConn  net.Conn
	videoConn      net.Conn
	videoCh        chan []byte
	clientList     []protocol.ClientStatus
	layoutState    protocol.LayoutState
	extendActive   atomic.Bool
	edgePushCode   int
	edgePushAcc    float64
	lastEdgeCross  time.Time
	gazeReq        chan struct{}

	// Input state
	buttonsMask uint32
	heldKeys    map[uint16]bool
	modShift    int
	modCtrl     int
	modAlt      int
	modCmd      int
	capsOn      bool

	// Double/triple click detection
	lastClickBtn   int
	lastClickTime  time.Time
	lastClickCount int

	// Throttle IOKit user activity declarations
	lastActivityTime time.Time

	// Gaze & presence tracking state
	activeTarget    atomic.Value // stores string ("local", "mac", "pi", ...)
	isActive        atomic.Bool
	busyButtons     atomic.Uint32
	gazeActive      atomic.Bool
	cameraActive    atomic.Bool
	gazeState       *gaze.DecisionState
	presenceState   *gaze.PresenceState
	gazeMu          sync.Mutex
	lastGazeReqTime time.Time
}

func New(cfg config.ClientConfig, cfgPath string) (*Client, error) {
	if cfg.Name == "" {
		cfg.Name = "mac"
	}
	c := &Client{
		cfg:           cfg,
		cfgPath:       cfgPath,
		clip:          &clipboard.DarwinClipboard{},
		heldKeys:      make(map[uint16]bool),
		gazeState:     gaze.NewDecisionState(cfg.Gaze),
		presenceState: gaze.NewPresenceState(cfg.Presence),
		gazeReq:       make(chan struct{}, 4),
	}
	c.activeTarget.Store("local")
	c.gazeActive.Store(cfg.Gaze.Enabled)
	return c, nil
}

func (c *Client) SetStatusHandler(fn StatusFunc) {
	c.statusMu.Lock()
	c.onStatus = fn
	c.statusMu.Unlock()
}

func (c *Client) notifyStatus() {
	c.statusMu.Lock()
	fn := c.onStatus
	connected := c.connUp
	addr := c.connAddr
	edgeOn := c.layoutState.EdgeEnabled
	c.statusMu.Unlock()
	c.gazeMu.Lock()
	owlOn := c.cfg.Presence.Enabled
	c.gazeMu.Unlock()
	if fn != nil {
		fn(connected, addr, c.currentTarget(), c.gazeActive.Load() && !edgeOn, edgeOn, owlOn)
	}
}

func (c *Client) syncCamera() {
	c.statusMu.Lock()
	edgeOn := c.layoutState.EdgeEnabled
	c.statusMu.Unlock()

	c.gazeMu.Lock()
	needCam := (c.gazeActive.Load() && !edgeOn) || c.cfg.Presence.Enabled
	fps := c.cfg.Gaze.FPS
	c.gazeMu.Unlock()
	if fps <= 0 {
		fps = 6
	}
	if needCam {
		if !c.cameraActive.Load() {
			if err := gaze.Start(fps); err != nil {
				log.Printf("[camera] failed to start MacBook camera: %v", err)
			} else {
				c.cameraActive.Store(true)
			}
		}
	} else {
		gaze.Stop()
		c.cameraActive.Store(false)
	}
}

func (c *Client) saveClientCfgLocked() {
	if c.cfgPath == "" {
		return
	}
	if err := config.SaveClientConfig(c.cfgPath, c.cfg); err != nil {
		log.Printf("failed to persist %s: %v", c.cfgPath, err)
	}
}

// ToggleOwlWatch toggles OwlWatch on/off independently of Gaze Tracking and persists to client.yaml.
func (c *Client) ToggleOwlWatch() {
	c.gazeMu.Lock()
	c.cfg.Presence.Enabled = !c.cfg.Presence.Enabled
	c.presenceState = gaze.NewPresenceState(c.cfg.Presence)
	enabled := c.cfg.Presence.Enabled
	c.saveClientCfgLocked()
	c.gazeMu.Unlock()

	if fp := c.facePrintPath(); fp != "" && enabled {
		gaze.LoadFacePrints(fp, c.cfg.Presence.MatchThreshold)
	}
	c.syncCamera()
	log.Printf("[owlwatch] toggled -> enabled=%v (saved to %s)", enabled, c.cfgPath)
	c.notifyStatus()
}

// ToggleEdgeSwitching toggles Mouse Edge-Switching on the server and persists to server.yaml.
func (c *Client) ToggleEdgeSwitching() {
	c.statusMu.Lock()
	st := c.layoutState
	c.statusMu.Unlock()
	pos := make(map[string][2]int, len(st.Devices))
	for _, d := range st.Devices {
		pos[d.Name] = [2]int{d.X, d.Y}
	}
	res := st.EdgeResistance
	if res <= 0 {
		res = 35
	}
	if err := c.UpdateLayout(protocol.LayoutUpdate{
		EdgeEnabled:     !st.EdgeEnabled,
		EdgeResistance:  res,
		LocalMouseScale: st.LocalMouseScale,
		Positions:       pos,
	}); err != nil {
		log.Printf("[layout] toggle edge-switching failed: %v", err)
	}
}

// LastError returns the most recent connection/authentication error string (empty when connected).
func (c *Client) LastError() string {
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	return c.lastConnErr
}

// IsConnected returns whether the client is currently authenticated to a server and its address.
func (c *Client) IsConnected() (bool, string) {
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	return c.connUp, c.connAddr
}

// IsAccessibilityTrusted returns whether macOS Accessibility permission is granted.
func IsAccessibilityTrusted() bool {
	return bool(C.cg_is_accessibility_trusted())
}

// LockLocalScreen immediately locks the macOS screen (used by standalone OwlWatch mode).
func LockLocalScreen() {
	lockMacScreen()
}

// PromptAccessibility asks macOS to display the native Accessibility permission dialog.
func PromptAccessibility() bool {
	return bool(C.cg_prompt_accessibility())
}

// UpdateGazeConfig hot-reloads calibrated gaze targets & tuning parameters without restarting.
func (c *Client) UpdateGazeConfig(gcfg config.GazeConfig) {
	c.gazeMu.Lock()
	c.cfg.Gaze = gcfg
	c.gazeState = gaze.NewDecisionState(gcfg)
	c.gazeState.PauseFor(time.Now(), 4*time.Second)
	c.gazeMu.Unlock()
	c.notifyStatus()
}

// PauseGaze temporarily pauses gaze auto-switching (e.g. while calibrating in Gaze Studio).
func (c *Client) PauseGaze(d time.Duration) {
	c.gazeMu.Lock()
	c.gazeState.PauseFor(time.Now(), d)
	c.gazeMu.Unlock()
}

// GetGazeConfig returns a copy of the active gaze configuration.
func (c *Client) GetGazeConfig() config.GazeConfig {
	c.gazeMu.Lock()
	defer c.gazeMu.Unlock()
	return c.cfg.Gaze
}

// GetPresenceConfig returns a copy of the active presence configuration.
func (c *Client) GetPresenceConfig() config.PresenceConfig {
	c.gazeMu.Lock()
	defer c.gazeMu.Unlock()
	return c.cfg.Presence
}

// UpdatePresenceConfig hot-reloads presence auto-lock/wake settings and reloads faceprints.
func (c *Client) UpdatePresenceConfig(pcfg config.PresenceConfig) {
	c.gazeMu.Lock()
	c.cfg.Presence = pcfg
	c.presenceState = gaze.NewPresenceState(pcfg)
	c.gazeMu.Unlock()
	if fp := c.facePrintPath(); fp != "" {
		gaze.LoadFacePrints(fp, pcfg.MatchThreshold)
	}
	c.syncCamera()
	c.notifyStatus()
}

func (c *Client) facePrintPath() string {
	if c.cfg.Presence.FacePrintFile != "" {
		return c.cfg.Presence.FacePrintFile
	}
	if c.cfgPath != "" {
		return filepath.Join(filepath.Dir(c.cfgPath), "faceprint.bin")
	}
	return ""
}

func lockMacScreen() {
	if !bool(C.cg_lock_screen()) {
		_ = exec.Command("pmset", "displaysleepnow").Start()
	}
}

// GetClients returns the latest list of server-known targets/clients.
func (c *Client) GetClients() []protocol.ClientStatus {
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	out := make([]protocol.ClientStatus, len(c.clientList))
	copy(out, c.clientList)
	return out
}

// UpdateClientConfig sends a client shortcut/IP-pinning update to the server.
func (c *Client) UpdateClientConfig(req protocol.ClientConfigUpdate) error {
	c.statusMu.Lock()
	conn := c.activeConn
	c.statusMu.Unlock()
	if conn == nil {
		return fmt.Errorf("not connected to server")
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return c.sendFrame(conn, protocol.MsgClientConfig, payload)
}

// GetLayout returns the latest 2D multi-monitor desk layout from the server.
func (c *Client) GetLayout() protocol.LayoutState {
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	return c.layoutState
}

// UpdateLayout sends updated 2D desk positions & edge-switching settings to the server.
func (c *Client) UpdateLayout(req protocol.LayoutUpdate) error {
	c.statusMu.Lock()
	conn := c.activeConn
	c.statusMu.Unlock()
	if conn == nil {
		return fmt.Errorf("not connected to server")
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return c.sendFrame(conn, protocol.MsgLayoutUpdate, payload)
}

func (c *Client) dialVideoStream(targetAddr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	rawConn, err := dialer.Dial("tcp", targetAddr)
	if err != nil {
		return nil, err
	}
	if tc, ok := rawConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetWriteBuffer(1 << 20)
	}
	var conn net.Conn = rawConn
	if c.cfg.TLS.Enabled {
		tlsCfg := tlsutil.ClientTLSConfig(c.cfg.TLS.ServerFingerprint, c.cfg.TLS.TrustOnFirstUse, nil)
		tlsConn := tls.Client(rawConn, tlsCfg)
		if err := tlsConn.Handshake(); err != nil {
			_ = rawConn.Close()
			return nil, err
		}
		conn = tlsConn
	}
	if err := protocol.WriteFrame(conn, protocol.MsgAuth, protocol.EncodeAuth(c.cfg.Token, "__video__")); err != nil {
		_ = conn.Close()
		return nil, err
	}
	resp, err := protocol.ReadFrame(conn)
	if err != nil || resp.Type != protocol.MsgAuthOK {
		_ = conn.Close()
		return nil, fmt.Errorf("video stream auth failed")
	}
	return conn, nil
}

// StartExtendDisplay creates a native macOS CGVirtualDisplay matching the chosen remote monitor
// and streams hardware VideoToolbox H.264 frames over a dedicated TLS 1.3 TCP socket (zero input lag).
func (c *Client) StartExtendDisplay(targetDevice, targetMonitor string) error {
	if c.extendActive.Load() {
		c.StopExtendDisplay()
		return nil
	}
	c.statusMu.Lock()
	conn := c.activeConn
	addr := c.connAddr
	st := c.layoutState
	c.statusMu.Unlock()
	if conn == nil || addr == "" {
		return fmt.Errorf("not connected to server")
	}

	w, h, pw, ph, fps := 1920, 1080, 0, 0, 60
	for _, d := range st.Devices {
		if d.Name == targetDevice {
			for _, m := range d.Monitors {
				if m.Name == targetMonitor || targetMonitor == "" {
					if m.Width > 0 && m.Height > 0 {
						w, h = m.Width, m.Height
						pw, ph = m.PhysWidthMM, m.PhysHeightMM
						if m.RefreshHz >= 30 && m.RefreshHz <= 120 {
							fps = int(m.RefreshHz + 0.5)
						}
					}
					break
				}
			}
		}
	}
	// Cap width to 3840 (4K) so ultrawides like 3440x1440 run at 100% native 1:1 resolution
	if w > 3840 {
		h = (h * 3840) / w
		w = 3840
		w &^= 1
		h &^= 1
	}

	vConn, err := c.dialVideoStream(addr)
	if err != nil {
		return fmt.Errorf("open dedicated video stream: %w", err)
	}

	req := protocol.ExtendStartRequest{
		SourceDevice:  c.cfg.Name,
		TargetDevice:  targetDevice,
		TargetMonitor: targetMonitor,
		Width:         w,
		Height:        h,
		FPS:           fps,
	}
	payload, _ := json.Marshal(req)
	if err := c.sendFrame(conn, protocol.MsgExtendStart, payload); err != nil {
		_ = vConn.Close()
		return err
	}

	vCh := make(chan []byte, 32)
	c.statusMu.Lock()
	c.videoConn = vConn
	c.videoCh = vCh
	c.statusMu.Unlock()
	c.extendActive.Store(true)

	// Dedicated video sender goroutine with 128 KB coalescing buffer so each H.264 frame
	// (5-byte header + NAL payload) flushes in a single TLS record without stalling input.
	go func() {
		bw := bufio.NewWriterSize(vConn, 128*1024)
		for frame := range vCh {
			if err := protocol.WriteFrame(bw, protocol.MsgVideoFrame, frame); err != nil {
				return
			}
			if err := bw.Flush(); err != nil {
				return
			}
		}
	}()

	err = display.StartVirtualHost(w, h, pw, ph, fps, func(h264 []byte) {
		if !c.extendActive.Load() {
			return
		}
		// Never drop P-frames mid-GOP (dropping a P-frame corrupts all following frames until
		// the next IDR keyframe). VideoToolbox's low-latency rate control keeps vCh near 0.
		select {
		case vCh <- h264:
		default:
			// Only drop if the socket is genuinely stalled for >32 frames (~0.5s)
		}
	})
	if err != nil {
		c.StopExtendDisplay()
		return err
	}

	// Refresh macOS display bounds so CoreGraphics immediately includes the new virtual display!
	C.cg_sync_cursor()
	log.Printf("[extend] MacBook virtual display active (%dx%d @ 60fps, dedicated TLS stream) -> %s / %s", w, h, targetDevice, targetMonitor)
	return nil
}

func (c *Client) IsExtending() bool { return c.extendActive.Load() }

// StopExtendDisplay tears down the macOS virtual display and closes the dedicated video stream.
func (c *Client) StopExtendDisplay() {
	if !c.extendActive.Swap(false) {
		return
	}
	display.StopVirtualHost()
	c.statusMu.Lock()
	conn := c.activeConn
	vConn := c.videoConn
	vCh := c.videoCh
	c.videoConn = nil
	c.videoCh = nil
	c.statusMu.Unlock()
	if vCh != nil {
		close(vCh)
	}
	if vConn != nil {
		_ = vConn.Close()
	}
	if conn != nil {
		_ = c.sendFrame(conn, protocol.MsgExtendStop, nil)
	}
	C.cg_sync_cursor()
	log.Printf("[extend] stopped MacBook extended display")
	c.notifyStatus()
}

func (c *Client) reportMonitors(conn net.Conn) {
	var rects [16]C.cg_display_rect
	n := int(C.cg_get_displays(&rects[0], 16))
	if n <= 0 {
		return
	}
	mons := make([]protocol.MonitorRect, 0, n)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("Display-%d", i+1)
		if bool(rects[i].primary) {
			name = "Built-in / Main"
		}
		mons = append(mons, protocol.MonitorRect{
			Name:    name,
			X:       int(rects[i].x),
			Y:       int(rects[i].y),
			Width:   int(rects[i].width),
			Height:  int(rects[i].height),
			Primary: bool(rects[i].primary),
		})
	}
	if payload, err := json.Marshal(mons); err == nil {
		_ = c.sendFrame(conn, protocol.MsgMonitors, payload)
	}
}

// ToggleGaze requests a Gaze ON/OFF toggle from the UI (e.g. menu bar).
func (c *Client) ToggleGaze() {
	select {
	case c.gazeReq <- struct{}{}:
	default:
	}
}

func (c *Client) currentTarget() string {
	if v, ok := c.activeTarget.Load().(string); ok && v != "" {
		return v
	}
	return "local"
}

func (c *Client) currentFlags() uint64 {
	var f uint64
	if c.modShift > 0 {
		f |= flagShift
	}
	if c.modCtrl > 0 {
		f |= flagControl
	}
	if c.modAlt > 0 {
		f |= flagAlternate
	}
	if c.modCmd > 0 {
		f |= flagCommand
	}
	if c.capsOn {
		f |= flagAlphaShift
	}
	return f
}

func (c *Client) releaseAll() {
	for b := 0; b < 5; b++ {
		if c.buttonsMask&(1<<uint(b)) != 0 {
			C.cg_mouse_button(C.int(b), C.bool(false), C.int(1), C.uint64_t(0))
		}
	}
	c.buttonsMask = 0
	c.busyButtons.Store(0)

	for vk := range c.heldKeys {
		C.cg_key_event(C.uint16_t(vk), C.bool(false), C.uint64_t(0))
	}
	c.heldKeys = make(map[uint16]bool)

	hadMods := c.modShift > 0 || c.modCtrl > 0 || c.modAlt > 0 || c.modCmd > 0
	c.modShift, c.modCtrl, c.modAlt, c.modCmd = 0, 0, 0, 0
	if hadMods {
		C.cg_flags_changed(C.uint16_t(vkCommand), C.uint64_t(c.currentFlags()))
	}
}

func (c *Client) handleModifier(linuxCode uint16, down bool) bool {
	delta := -1
	if down {
		delta = 1
	}

	var vk uint16
	switch linuxCode {
	case keyLeftShift:
		c.modShift = maxZero(c.modShift + delta)
		vk = vkShift
	case keyRightShift:
		c.modShift = maxZero(c.modShift + delta)
		vk = vkRightShift
	case keyLeftAlt:
		c.modAlt = maxZero(c.modAlt + delta)
		vk = vkOption
	case keyRightAlt:
		c.modAlt = maxZero(c.modAlt + delta)
		vk = vkRightOption
	case keyLeftCtrl, keyRightCtrl:
		if c.cfg.SwapCtrlCmd {
			c.modCmd = maxZero(c.modCmd + delta)
			if linuxCode == keyLeftCtrl {
				vk = vkCommand
			} else {
				vk = vkRightCommand
			}
		} else {
			c.modCtrl = maxZero(c.modCtrl + delta)
			if linuxCode == keyLeftCtrl {
				vk = vkControl
			} else {
				vk = vkRightControl
			}
		}
	case keyLeftSuper, keyRightSuper:
		if c.cfg.SwapCtrlCmd {
			c.modCtrl = maxZero(c.modCtrl + delta)
			if linuxCode == keyLeftSuper {
				vk = vkControl
			} else {
				vk = vkRightControl
			}
		} else if c.cfg.SuperIsCmd {
			c.modCmd = maxZero(c.modCmd + delta)
			if linuxCode == keyLeftSuper {
				vk = vkCommand
			} else {
				vk = vkRightCommand
			}
		} else {
			return true
		}
	case keyCapsLock:
		if down {
			c.capsOn = !c.capsOn
		}
		vk = vkCapsLock
	default:
		return false
	}

	C.cg_flags_changed(C.uint16_t(vk), C.uint64_t(c.currentFlags()))
	return true
}

func maxZero(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func (c *Client) handleMouseButton(code uint16, value int32) bool {
	var btn int
	switch code {
	case btnLeft:
		btn = 0
	case btnRight:
		btn = 1
	case btnMiddle:
		btn = 2
	case btnSide:
		btn = 3
	case btnExtra:
		btn = 4
	default:
		return false
	}

	down := value != 0
	if down {
		c.buttonsMask |= (1 << uint(btn))
		now := time.Now()
		if btn == c.lastClickBtn && now.Sub(c.lastClickTime) < 450*time.Millisecond {
			c.lastClickCount++
			if c.lastClickCount > 3 {
				c.lastClickCount = 1
			}
		} else {
			c.lastClickBtn = btn
			c.lastClickCount = 1
		}
		c.lastClickTime = now
	} else {
		c.buttonsMask &^= (1 << uint(btn))
	}
	c.busyButtons.Store(c.buttonsMask)

	C.cg_mouse_button(C.int(btn), C.bool(down), C.int(c.lastClickCount), C.uint64_t(c.currentFlags()))
	return true
}

func (c *Client) pokeUserActivity(force bool) {
	now := time.Now()
	if force || now.Sub(c.lastActivityTime) >= 15*time.Second {
		C.cg_declare_user_activity()
		c.lastActivityTime = now
	}
}

func (c *Client) checkEdgeCross(conn net.Conn, edgeCode int, isHoriz bool, delta, nx, ny float64) {
	if edgeCode == 0 {
		// Only reset edge push when moving back along the same axis (ignore perpendicular wiggle).
		if c.edgePushCode != 0 {
			sameAxis := (isHoriz && (c.edgePushCode == 1 || c.edgePushCode == 2)) ||
				(!isHoriz && (c.edgePushCode == 3 || c.edgePushCode == 4))
			if sameAxis {
				c.edgePushCode = 0
				c.edgePushAcc = 0
			}
		}
		return
	}
	c.statusMu.Lock()
	enabled := c.layoutState.EdgeEnabled
	thresh := float64(c.layoutState.EdgeResistance)
	// Map coordinates cleanly into our server-reported layout bounding box when extending
	// (the virtual display expands macOS's local union rect beyond the server's saved box).
	var maxW, maxH float64
	for _, d := range c.layoutState.Devices {
		if d.Name == c.cfg.Name {
			for _, m := range d.Monitors {
				if float64(m.X+m.Width) > maxW {
					maxW = float64(m.X + m.Width)
				}
				if float64(m.Y+m.Height) > maxH {
					maxH = float64(m.Y + m.Height)
				}
			}
			break
		}
	}
	c.statusMu.Unlock()
	if !enabled || time.Since(c.lastEdgeCross) < 350*time.Millisecond {
		return
	}
	if maxW > 0 && nx > maxW-1 {
		nx = maxW - 1
	}
	if maxH > 0 && ny > maxH-1 {
		ny = maxH - 1
	}
	if thresh <= 0 {
		thresh = 35
	}
	if c.edgePushCode != edgeCode {
		c.edgePushCode = edgeCode
		c.edgePushAcc = 0
	}
	if delta < 0 {
		c.edgePushAcc += -delta
	} else {
		c.edgePushAcc += delta
	}
	if c.edgePushAcc < thresh {
		return
	}
	c.edgePushCode = 0
	c.edgePushAcc = 0
	c.lastEdgeCross = time.Now()
	edgeName := map[int]string{1: "left", 2: "right", 3: "top", 4: "bottom"}[edgeCode]
	if edgeName != "" {
		if payload, err := json.Marshal(protocol.EdgeCrossEvent{Edge: edgeName, X: nx, Y: ny}); err == nil {
			_ = c.sendFrame(conn, protocol.MsgEdgeCross, payload)
		}
	}
}

func (c *Client) handleInput(conn net.Conn, ev protocol.InputEvent) {
	c.pokeUserActivity(false)
	switch ev.Type {
	case evRel:
		switch ev.Code {
		case relX:
			if ev.Value > 4 || ev.Value < -4 {
				c.lastClickCount = 0
			}
			dx := float64(ev.Value) * c.cfg.MouseSensitivity
			var nx, ny C.double
			hit := int(C.cg_mouse_move(C.double(dx), 0, C.uint32_t(c.buttonsMask), C.uint64_t(c.currentFlags()), &nx, &ny))
			c.checkEdgeCross(conn, hit, true, dx, float64(nx), float64(ny))
		case relY:
			if ev.Value > 4 || ev.Value < -4 {
				c.lastClickCount = 0
			}
			dy := float64(ev.Value) * c.cfg.MouseSensitivity
			var nx, ny C.double
			hit := int(C.cg_mouse_move(0, C.double(dy), C.uint32_t(c.buttonsMask), C.uint64_t(c.currentFlags()), &nx, &ny))
			c.checkEdgeCross(conn, hit, false, dy, float64(nx), float64(ny))
		case relWheel:
			dy := ev.Value * int32(c.cfg.ScrollSpeed)
			if c.cfg.NaturalScroll {
				dy = -dy
			}
			C.cg_mouse_scroll(C.int32_t(dy), 0, C.uint64_t(c.currentFlags()))
		case relHWheel:
			dx := -ev.Value * int32(c.cfg.ScrollSpeed)
			if c.cfg.NaturalScroll {
				dx = -dx
			}
			C.cg_mouse_scroll(0, C.int32_t(dx), C.uint64_t(c.currentFlags()))
		}

	case evKey:
		if c.handleMouseButton(ev.Code, ev.Value) {
			return
		}
		code := ev.Code
		if len(c.cfg.KeyRemap) > 0 {
			if mapped, ok := c.cfg.KeyRemap[code]; ok {
				code = mapped
			}
		}
		if ev.Value == 2 {
			// Key repeat: re-send keydown for regular keys and ensure it's tracked in heldKeys
			if vk, ok := linuxToMacKey[code]; ok {
				c.heldKeys[vk] = true
				C.cg_key_event(C.uint16_t(vk), C.bool(true), C.uint64_t(c.currentFlags()))
			}
			return
		}
		down := ev.Value != 0
		if c.handleModifier(code, down) {
			return
		}
		if vk, ok := linuxToMacKey[code]; ok {
			if down {
				c.heldKeys[vk] = true
			} else {
				delete(c.heldKeys, vk)
			}
			C.cg_key_event(C.uint16_t(vk), C.bool(down), C.uint64_t(c.currentFlags()))
		}
	}
}

func (c *Client) sendFrame(conn net.Conn, msgType byte, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return protocol.WriteFrame(conn, msgType, payload)
}

func (c *Client) dialServer(ctx context.Context) (net.Conn, string, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 15 * time.Second}

	autoMode := c.cfg.Server == "" || strings.EqualFold(c.cfg.Server, "auto")
	if autoMode {
		found, err := discovery.ResolveAuto(ctx, 4*time.Second, c.cfg.TLS.ServerFingerprint)
		if err != nil {
			return nil, "", err
		}
		log.Printf("mDNS discovered server %q at %s", found.Name, found.Addr)
		conn, err := dialer.DialContext(ctx, "tcp", found.Addr)
		return conn, found.Addr, err
	}

	conn, err := dialer.DialContext(ctx, "tcp", c.cfg.Server)
	if err == nil {
		return conn, c.cfg.Server, nil
	}
	// If static IP failed (e.g. DHCP IP changed), try mDNS fallback if enabled.
	if c.cfg.Discovery && ctx.Err() == nil {
		if found, derr := discovery.ResolveAuto(ctx, 3*time.Second, c.cfg.TLS.ServerFingerprint); derr == nil && found.Addr != c.cfg.Server {
			log.Printf("direct dial %s failed; mDNS fallback found %q at %s", c.cfg.Server, found.Name, found.Addr)
			if conn2, err2 := dialer.DialContext(ctx, "tcp", found.Addr); err2 == nil {
				return conn2, found.Addr, nil
			}
		}
	}
	return nil, c.cfg.Server, err
}

func (c *Client) runSession(ctx context.Context) error {
	rawConn, targetAddr, err := c.dialServer(ctx)
	if err != nil {
		return err
	}
	if tc, ok := rawConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetWriteBuffer(1 << 20)
	}

	var conn net.Conn = rawConn
	if c.cfg.TLS.Enabled {
		tlsCfg := tlsutil.ClientTLSConfig(c.cfg.TLS.ServerFingerprint, c.cfg.TLS.TrustOnFirstUse, func(fp string) error {
			log.Printf("TLS TOFU: pinning server fingerprint %s", fp)
			c.cfg.TLS.ServerFingerprint = fp
			c.cfg.TLS.TrustOnFirstUse = false
			if c.cfgPath != "" {
				return config.SaveClientConfig(c.cfgPath, c.cfg)
			}
			return nil
		})
		tlsConn := tls.Client(rawConn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = rawConn.Close()
			return fmt.Errorf("TLS handshake: %w", err)
		}
		conn = tlsConn
	}

	defer func() {
		c.isActive.Store(false)
		c.activeTarget.Store("local")
		c.statusMu.Lock()
		c.connUp = false
		c.activeConn = nil
		c.statusMu.Unlock()
		c.notifyStatus()
		c.releaseAll()
		c.StopExtendDisplay()
		display.CloseViewer()
		_ = conn.Close()
	}()

	if err := c.sendFrame(conn, protocol.MsgAuth, protocol.EncodeAuth(c.cfg.Token, c.cfg.Name)); err != nil {
		return fmt.Errorf("send auth: %w", err)
	}
	resp, err := protocol.ReadFrame(conn)
	if err != nil {
		return fmt.Errorf("read auth response: %w", err)
	}
	if resp.Type != protocol.MsgAuthOK {
		return fmt.Errorf("auth rejected: %s", string(resp.Payload))
	}

	c.statusMu.Lock()
	c.connUp = true
	c.connAddr = targetAddr
	c.lastConnErr = ""
	c.activeConn = conn
	c.statusMu.Unlock()
	c.notifyStatus()
	c.reportMonitors(conn)

	if c.cfg.TLS.Enabled {
		log.Printf("connected and authenticated to %s (TLS 1.3)", targetAddr)
	} else {
		log.Printf("connected and authenticated to %s (plaintext)", targetAddr)
	}

	// Close conn on context cancel
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	go func() {
		for {
			select {
			case <-done:
				return
			case <-c.gazeReq:
				c.toggleGaze(conn, done)
			}
		}
	}()

	if fp := c.facePrintPath(); fp != "" {
		if n := gaze.LoadFacePrints(fp, c.cfg.Presence.MatchThreshold); n > 0 {
			log.Printf("[presence] loaded %d enrolled face prints from %s", n, fp)
		}
	}

	// Always run gazeLoop so toggling Gaze or OwlWatch ON later works immediately.
	go c.gazeLoop(conn, done)

	for {
		frame, err := protocol.ReadFrame(conn)
		if err != nil {
			return err
		}
		switch frame.Type {
		case protocol.MsgInput:
			if !c.isActive.Load() {
				continue
			}
			ev, err := protocol.DecodeInputEvent(frame.Payload)
			if err == nil {
				c.handleInput(conn, ev)
			}
		case protocol.MsgGazeToggle:
			c.toggleGaze(conn, done)
		case protocol.MsgOwlToggle:
			c.ToggleOwlWatch()
		case protocol.MsgActiveTarget:
			newTarget := string(frame.Payload)
			if newTarget == "" {
				newTarget = "local"
			}
			prev := c.currentTarget()
			c.activeTarget.Store(newTarget)
			c.notifyStatus()
			if newTarget != prev && c.cfg.Gaze.Enabled && c.cfg.Gaze.ManualPauseSec > 0 {
				c.gazeMu.Lock()
				if time.Since(c.lastGazeReqTime) > 1500*time.Millisecond {
					c.gazeState.PauseFor(time.Now(), time.Duration(c.cfg.Gaze.ManualPauseSec)*time.Second)
					log.Printf("[gaze] manual switch to %q; pausing gaze auto-switch for %ds", newTarget, c.cfg.Gaze.ManualPauseSec)
				}
				c.gazeMu.Unlock()
			}
		case protocol.MsgSwitch:
			toMac := len(frame.Payload) > 0 && frame.Payload[0] == 1
			c.isActive.Store(toMac)
			if toMac {
				c.activeTarget.Store(c.cfg.Name)
				log.Printf(">>> Controlling THIS Mac now")
				C.cg_sync_cursor()
				c.pokeUserActivity(true)
			} else {
				log.Printf("<<< Control left Mac")
				c.releaseAll()
			}
		case protocol.MsgClipboard:
			if c.cfg.Clipboard && len(frame.Payload) > 0 {
				if err := c.clip.Write(frame.Payload); err != nil {
					log.Printf("clipboard write failed: %v", err)
				} else {
					log.Printf("synced text clipboard from Linux (%d bytes)", len(frame.Payload))
				}
			}
		case protocol.MsgClipboardImg:
			if c.cfg.Clipboard && len(frame.Payload) > 0 {
				if err := c.clip.WritePNG(frame.Payload); err != nil {
					log.Printf("clipboard PNG write failed: %v", err)
				} else {
					log.Printf("synced PNG clipboard from Linux (%d bytes)", len(frame.Payload))
				}
			}
		case protocol.MsgClipboardReq:
			if c.cfg.Clipboard {
				go func() {
					kind, data, err := c.clip.ReadItem()
					if err != nil || len(data) == 0 {
						return
					}
					if kind == clipboard.KindPNG {
						_ = c.sendFrame(conn, protocol.MsgClipboardImg, data)
					} else if kind == clipboard.KindText {
						_ = c.sendFrame(conn, protocol.MsgClipboard, data)
					}
				}()
			}
		case protocol.MsgClientList:
			var list []protocol.ClientStatus
			if err := json.Unmarshal(frame.Payload, &list); err == nil {
				c.statusMu.Lock()
				c.clientList = list
				c.statusMu.Unlock()
			}
		case protocol.MsgLayoutState:
			var st protocol.LayoutState
			if err := json.Unmarshal(frame.Payload, &st); err == nil {
				c.statusMu.Lock()
				c.layoutState = st
				c.statusMu.Unlock()
				c.syncCamera()
				c.notifyStatus()
			}
		case protocol.MsgWarpCursor:
			var wp protocol.WarpCursorEvent
			if err := json.Unmarshal(frame.Payload, &wp); err == nil {
				wx, wy := wp.X, wp.Y
				// When extending onto a remote display, scale warp coordinates from our saved
				// server layout box onto the full active macOS union (Built-in + Extended Display)
				// so returning from Pop!_OS lands right on the outer edge of the Extended Display!
				if c.extendActive.Load() {
					var savedW, savedH float64
					c.statusMu.Lock()
					for _, d := range c.layoutState.Devices {
						if d.Name == c.cfg.Name {
							for _, m := range d.Monitors {
								if float64(m.X+m.Width) > savedW {
									savedW = float64(m.X + m.Width)
								}
								if float64(m.Y+m.Height) > savedH {
									savedH = float64(m.Y + m.Height)
								}
							}
							break
						}
					}
					c.statusMu.Unlock()
					var rects [16]C.cg_display_rect
					n := int(C.cg_get_displays(&rects[0], 16))
					if n > 0 && savedW > 0 && savedH > 0 {
						minX, minY := int(rects[0].x), int(rects[0].y)
						maxX, maxY := int(rects[0].x+rects[0].width), int(rects[0].y+rects[0].height)
						for i := 1; i < n; i++ {
							if int(rects[i].x) < minX {
								minX = int(rects[i].x)
							}
							if int(rects[i].y) < minY {
								minY = int(rects[i].y)
							}
							if int(rects[i].x+rects[i].width) > maxX {
								maxX = int(rects[i].x + rects[i].width)
							}
							if int(rects[i].y+rects[i].height) > maxY {
								maxY = int(rects[i].y + rects[i].height)
							}
						}
						unionW := float64(maxX - minX)
						unionH := float64(maxY - minY)
						if unionW > 0 && unionH > 0 {
							wx = (wp.X / savedW) * unionW
							wy = (wp.Y / savedH) * unionH
						}
					}
				}
				C.cg_warp_cursor(C.double(wx), C.double(wy))
			}
		case protocol.MsgExtendStop:
			c.StopExtendDisplay()
			display.CloseViewer()
		case protocol.MsgVideoFrame:
			display.PushVideoFrame(frame.Payload)
		case protocol.MsgPing:
			_ = c.sendFrame(conn, protocol.MsgPong, nil)
		}
	}
}

func (c *Client) toggleGaze(conn net.Conn, done <-chan struct{}) {
	next := !c.gazeActive.Load()
	c.gazeActive.Store(next)
	c.gazeMu.Lock()
	c.cfg.Gaze.Enabled = next
	c.saveClientCfgLocked()
	c.gazeMu.Unlock()

	c.syncCamera()
	if next {
		log.Printf("[gaze] ENABLED (saved to %s)", c.cfgPath)
	} else {
		log.Printf("[gaze] DISABLED (saved to %s)", c.cfgPath)
	}
	c.notifyStatus()
}

func (c *Client) gazeLoop(conn net.Conn, done <-chan struct{}) {
	fps := c.cfg.Gaze.FPS
	if fps <= 0 {
		fps = 6
	}
	interval := time.Second / time.Duration(fps)
	if interval < 80*time.Millisecond {
		interval = 80 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var lastTs int64
	for {
		select {
		case <-done:
			return
		case now := <-ticker.C:
			if !c.cameraActive.Load() {
				continue
			}
			s := gaze.LatestSample()
			if s.TimestampMs == 0 || s.TimestampMs == lastTs {
				continue
			}
			lastTs = s.TimestampMs
			busy := c.busyButtons.Load() != 0
			c.statusMu.Lock()
			edgeEnabled := c.layoutState.EdgeEnabled
			c.statusMu.Unlock()

			gazeOn := c.gazeActive.Load()
			c.gazeMu.Lock()
			presEv := c.presenceState.Update(s, now)
			unlockLinux := c.cfg.Presence.UnlockLinux
			var shouldSwitch bool
			var target string
			// Run Gaze auto-switching only when Gaze is enabled AND Mouse Edge-Switching is off.
			if gazeOn && !edgeEnabled {
				shouldSwitch, target = c.gazeState.UpdateTarget(s, c.currentTarget(), busy, now)
				if shouldSwitch {
					c.lastGazeReqTime = now
				}
			}
			c.gazeMu.Unlock()

			if presEv == gaze.PresenceLock {
				log.Printf("[presence] owner left desk (face=%v matched=%v dist=%.2f) -> locking ALL devices!",
					s.FaceFound, s.OwnerMatched, s.FaceDistance)
				_ = c.sendFrame(conn, protocol.MsgDeskAction, []byte("lock"))
				lockMacScreen()
				continue
			} else if presEv == gaze.PresenceWake {
				log.Printf("[presence] owner returned (dist=%.2f) -> waking ALL devices!", s.FaceDistance)
				c.pokeUserActivity(true)
				if unlockLinux {
					_ = c.sendFrame(conn, protocol.MsgDeskAction, []byte("unlock"))
				} else {
					_ = c.sendFrame(conn, protocol.MsgDeskAction, []byte("wake"))
				}
			}

			if shouldSwitch {
				log.Printf("[gaze] switching -> %q (face=%v yaw=%.2f pitch=%.2f pupil=%.2f,%.2f)",
					target, s.FaceFound, s.Yaw, s.Pitch, s.PupilX, s.PupilY)
				_ = c.sendFrame(conn, protocol.MsgSwitchReq, []byte(target))
			}
		}
	}
}

func (c *Client) Run(ctx context.Context) error {
	if !bool(C.cg_prompt_accessibility()) {
		log.Printf("WARNING: macOS Accessibility permission is NOT granted for this app/binary!")
		log.Printf("Grant permission in: System Settings -> Privacy & Security -> Accessibility")
	}

	if fp := c.facePrintPath(); fp != "" {
		if n := gaze.LoadFacePrints(fp, c.cfg.Presence.MatchThreshold); n > 0 {
			log.Printf("[presence] loaded %d enrolled face prints from %s", n, fp)
		}
	}

	c.syncCamera()
	defer func() {
		if c.cameraActive.Load() {
			gaze.Stop()
			c.cameraActive.Store(false)
		}
	}()

	backoff := time.Duration(c.cfg.ReconnectMs) * time.Millisecond
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		err := c.runSession(ctx)
		if ctx.Err() != nil {
			return nil
		}
		c.statusMu.Lock()
		c.lastConnErr = err.Error()
		c.statusMu.Unlock()
		c.notifyStatus()
		log.Printf("disconnected (%v); reconnecting in %s...", err, backoff)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
	}
}
