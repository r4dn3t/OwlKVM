//go:build linux

package client

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"lankvm/internal/config"
	"lankvm/internal/discovery"
	"lankvm/internal/layout"
	"lankvm/internal/protocol"
	"lankvm/internal/tlsutil"
)

const (
	evSyn = 0x00
	evKey = 0x01
	evRel = 0x02

	relX      = 0x00
	relY      = 0x01
	relHWheel = 0x06
	relWheel  = 0x08

	uiDevCreate  = 0x5501
	uiDevDestroy = 0x5502
	uiDevSetup   = 0x405c5503
	uiSetEvBit   = 0x40045564
	uiSetKeyBit  = 0x40045565
	uiSetRelBit  = 0x40045566

	busVirtual = 0x06
)

type inputID struct {
	Bustype uint16
	Vendor  uint16
	Product uint16
	Version uint16
}

type uinputSetup struct {
	ID           inputID
	Name         [80]byte
	FFEffectsMax uint32
}

type rawInputEvent struct {
	Sec   int64
	Usec  int64
	Type  uint16
	Code  uint16
	Value int32
}

type StatusFunc func(connected bool, serverAddr, activeTarget string, gazeOn, edgeOn, owlWatchOn bool)

type Client struct {
	cfg     config.ClientConfig
	cfgPath string
	wmu     sync.Mutex

	uinputFile *os.File
	heldKeys   map[uint16]bool
	isActive   bool
}

func IsAccessibilityTrusted() bool               { return true }
func (c *Client) SetStatusHandler(fn StatusFunc) {}
func (c *Client) ToggleGaze()                    {}
func (c *Client) ToggleOwlWatch()                {}
func (c *Client) ToggleEdgeSwitching()           {}
func (c *Client) PauseGaze(d time.Duration)      {}
func (c *Client) GetGazeConfig() config.GazeConfig {
	return c.cfg.Gaze
}
func (c *Client) GetPresenceConfig() config.PresenceConfig {
	return c.cfg.Presence
}
func (c *Client) UpdatePresenceConfig(p config.PresenceConfig) {
	c.cfg.Presence = p
}
func (c *Client) GetClients() []protocol.ClientStatus { return nil }
func (c *Client) UpdateClientConfig(req protocol.ClientConfigUpdate) error {
	return nil
}
func (c *Client) GetLayout() protocol.LayoutState            { return protocol.LayoutState{} }
func (c *Client) UpdateLayout(req protocol.LayoutUpdate) error { return nil }
func (c *Client) StartExtendDisplay(targetDevice, targetMonitor string) error {
	return fmt.Errorf("extend display host not implemented on Linux client")
}
func (c *Client) StopExtendDisplay()  {}
func (c *Client) IsExtending() bool   { return false }

func (c *Client) handleDeskAction(action string) {
	log.Printf("[presence] desk action on %s: %s", c.cfg.Name, action)
	switch action {
	case "lock":
		c.releaseAll()
		_ = os.WriteFile("/sys/class/graphics/fb0/blank", []byte("1\n"), 0644)
	case "wake", "unlock":
		_ = os.WriteFile("/sys/class/graphics/fb0/blank", []byte("0\n"), 0644)
		// Send a harmless Left-Shift tap via uinput to wake TTY console blanking immediately.
		c.emitEvent(evKey, 42, 1)
		c.emitEvent(evKey, 42, 0)
	}
}

func (c *Client) UpdateGazeConfig(g config.GazeConfig) {
	c.cfg.Gaze = g
}

func New(cfg config.ClientConfig, cfgPath string) (*Client, error) {
	if cfg.Name == "" {
		h, _ := os.Hostname()
		if h != "" {
			cfg.Name = strings.ToLower(h)
		} else {
			cfg.Name = "linux-client"
		}
	}
	return &Client{
		cfg:      cfg,
		cfgPath:  cfgPath,
		heldKeys: make(map[uint16]bool),
	}, nil
}

func ioctl(fd uintptr, req uintptr, arg uintptr) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, arg)
	if errno != 0 {
		return errno
	}
	return nil
}

func (c *Client) openUInput() error {
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("open /dev/uinput (run as root or add uinput permission): %w", err)
	}
	fd := f.Fd()

	// Enable EV_KEY and EV_REL
	if err := ioctl(fd, uiSetEvBit, evKey); err != nil {
		_ = f.Close()
		return fmt.Errorf("UI_SET_EVBIT(EV_KEY): %w", err)
	}
	if err := ioctl(fd, uiSetEvBit, evRel); err != nil {
		_ = f.Close()
		return fmt.Errorf("UI_SET_EVBIT(EV_REL): %w", err)
	}

	// Register standard keyboard keys (1..248) and mouse buttons (272..276)
	for k := uintptr(1); k <= 248; k++ {
		_ = ioctl(fd, uiSetKeyBit, k)
	}
	for b := uintptr(272); b <= 276; b++ {
		_ = ioctl(fd, uiSetKeyBit, b)
	}
	for _, r := range []uintptr{relX, relY, relWheel, relHWheel} {
		_ = ioctl(fd, uiSetRelBit, r)
	}

	var setup uinputSetup
	setup.ID = inputID{Bustype: busVirtual, Vendor: 0x1234, Product: 0x5678, Version: 1}
	copy(setup.Name[:], "OwlKVM virtual keyboard/mouse")

	if err := ioctl(fd, uiDevSetup, uintptr(unsafe.Pointer(&setup))); err != nil {
		_ = f.Close()
		return fmt.Errorf("UI_DEV_SETUP: %w", err)
	}
	if err := ioctl(fd, uiDevCreate, 0); err != nil {
		_ = f.Close()
		return fmt.Errorf("UI_DEV_CREATE: %w", err)
	}

	c.uinputFile = f
	log.Printf("created virtual /dev/uinput keyboard & mouse device")
	return nil
}

func (c *Client) closeUInput() {
	if c.uinputFile == nil {
		return
	}
	c.releaseAll()
	_ = ioctl(c.uinputFile.Fd(), uiDevDestroy, 0)
	_ = c.uinputFile.Close()
	c.uinputFile = nil
}

func (c *Client) emitEvent(evType, code uint16, value int32) {
	if c.uinputFile == nil {
		return
	}
	ev := rawInputEvent{Type: evType, Code: code, Value: value}
	syn := rawInputEvent{Type: evSyn, Code: 0, Value: 0}
	buf := (*[24]byte)(unsafe.Pointer(&ev))[:]
	synBuf := (*[24]byte)(unsafe.Pointer(&syn))[:]
	_, _ = c.uinputFile.Write(buf)
	_, _ = c.uinputFile.Write(synBuf)
}

func (c *Client) releaseAll() {
	for code := range c.heldKeys {
		c.emitEvent(evKey, code, 0)
	}
	c.heldKeys = make(map[uint16]bool)
}

func (c *Client) handleInput(ev protocol.InputEvent) {
	switch ev.Type {
	case evKey:
		if ev.Value == 1 || ev.Value == 2 {
			c.heldKeys[ev.Code] = true
		} else if ev.Value == 0 {
			delete(c.heldKeys, ev.Code)
		}
		c.emitEvent(ev.Type, ev.Code, ev.Value)
	case evRel:
		c.emitEvent(ev.Type, ev.Code, ev.Value)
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
		c.releaseAll()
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

	log.Printf("connected as %q to %s (TLS=%v)", c.cfg.Name, targetAddr, c.cfg.TLS.Enabled)
	if mons := layout.DetectLocalMonitors(); len(mons) > 0 {
		if payload, err := json.Marshal(mons); err == nil {
			_ = c.sendFrame(conn, protocol.MsgMonitors, payload)
		}
	}

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	for {
		frame, err := protocol.ReadFrame(conn)
		if err != nil {
			return err
		}
		switch frame.Type {
		case protocol.MsgInput:
			if !c.isActive {
				continue
			}
			ev, err := protocol.DecodeInputEvent(frame.Payload)
			if err == nil {
				c.handleInput(ev)
			}
		case protocol.MsgSwitch:
			if len(frame.Payload) > 0 && frame.Payload[0] == 1 {
				c.isActive = true
				log.Printf(">>> Controlling THIS Linux device (%s) now", c.cfg.Name)
			} else {
				c.isActive = false
				log.Printf("<<< Control left %s", c.cfg.Name)
				c.releaseAll()
			}
		case protocol.MsgDeskAction:
			c.handleDeskAction(string(frame.Payload))
		case protocol.MsgPing:
			_ = c.sendFrame(conn, protocol.MsgPong, nil)
		}
	}
}

func (c *Client) Run(ctx context.Context) error {
	if err := c.openUInput(); err != nil {
		return err
	}
	defer c.closeUInput()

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
		log.Printf("disconnected (%v); reconnecting in %s...", err, backoff)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
	}
}
