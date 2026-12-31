//go:build darwin

package server

/*
#cgo LDFLAGS: -framework CoreGraphics -framework ApplicationServices -framework CoreFoundation
#include "tap_darwin.h"

extern bool goTapEventCallback(int kind, uint16_t code, int32_t value, int32_t dx, int32_t dy);
static int c_tap_start_bridge(void) {
    return tap_start(goTapEventCallback);
}
*/
import "C"

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lankvm/internal/clipboard"
	"lankvm/internal/config"
	"lankvm/internal/discovery"
	"lankvm/internal/protocol"
	"lankvm/internal/tlsutil"
)

const (
	evKey     = 0x01
	evRel     = 0x02
	relX      = 0x00
	relY      = 0x01
	relHWheel = 0x06
	relWheel  = 0x08
)

type remoteClient struct {
	name     string
	remoteIP string
	conn     net.Conn
	wmu      sync.Mutex
}

func (rc *remoteClient) send(msgType byte, payload []byte) error {
	rc.wmu.Lock()
	defer rc.wmu.Unlock()
	return protocol.WriteFrame(rc.conn, msgType, payload)
}

type Server struct {
	cfg     config.ServerConfig
	cfgPath string
	hotkey  *HotkeyDetector
	clip    *clipboard.DarwinClipboard

	mu           sync.Mutex
	activeTarget string
	grabbed      bool
	clients      map[string]*remoteClient
	modState     map[uint16]bool
}

var (
	activeMacServerMu sync.Mutex
	activeMacServer   *Server
)

func New(cfg config.ServerConfig, cfgPath string) (*Server, error) {
	hk, err := NewHotkeyDetector(cfg.Hotkey)
	if err != nil {
		return nil, err
	}
	if cfg.Clients == nil {
		cfg.Clients = make(map[string]config.ClientEntry)
	}
	return &Server{
		cfg:          cfg,
		cfgPath:      cfgPath,
		hotkey:       hk,
		clip:         &clipboard.DarwinClipboard{},
		activeTarget: "local",
		clients:      make(map[string]*remoteClient),
		modState:     make(map[uint16]bool),
	}, nil
}

func DiscoverDevices(patterns []string) ([]string, error) {
	return []string{"macOS CGEventTap (HID Keyboard & Mouse)"}, nil
}

func normalizeTarget(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	if t == "" || t == "mac" {
		return "local"
	}
	return t
}

func (s *Server) targetOrderLocked() []string {
	if len(s.cfg.Targets) > 0 {
		out := make([]string, 0, len(s.cfg.Targets))
		for _, t := range s.cfg.Targets {
			out = append(out, normalizeTarget(t))
		}
		return out
	}
	order := []string{"local"}
	var remotes []string
	for name := range s.clients {
		remotes = append(remotes, name)
	}
	sort.Strings(remotes)
	return append(order, remotes...)
}

func (s *Server) cycleTarget() {
	s.mu.Lock()
	order := s.targetOrderLocked()
	idx := 0
	for i, n := range order {
		if n == s.activeTarget {
			idx = i
			break
		}
	}
	var next string
	for step := 1; step <= len(order); step++ {
		cand := order[(idx+step)%len(order)]
		if cand == "local" || s.clients[cand] != nil {
			next = cand
			break
		}
	}
	s.mu.Unlock()
	if next != "" {
		s.switchTarget(next)
	}
}

func (s *Server) switchTarget(target string) {
	target = normalizeTarget(target)

	s.mu.Lock()
	if s.activeTarget == target {
		s.mu.Unlock()
		return
	}
	var prevClient, nextClient *remoteClient
	if s.activeTarget != "local" {
		prevClient = s.clients[s.activeTarget]
	}
	if target != "local" {
		nextClient = s.clients[target]
		if nextClient == nil {
			s.mu.Unlock()
			log.Printf("cannot switch to %q: client not connected", target)
			return
		}
	}
	prevTarget := s.activeTarget
	s.activeTarget = target
	needGrab := target != "local" && !s.grabbed
	needUngrab := target == "local" && s.grabbed
	if needGrab {
		s.grabbed = true
	} else if needUngrab {
		s.grabbed = false
	}
	s.mu.Unlock()

	if prevClient != nil {
		_ = prevClient.send(protocol.MsgSwitch, []byte{0})
		if target == "local" && s.cfg.Clipboard {
			go func(pc *remoteClient) {
				_ = pc.send(protocol.MsgClipboardReq, nil)
			}(prevClient)
		}
	}
	if needGrab {
		C.tap_set_grabbed(C.bool(true))
	} else if needUngrab {
		C.tap_set_grabbed(C.bool(false))
	}

	if nextClient != nil {
		log.Printf(">>> [mac-server] Switching control: %s -> %s", prevTarget, target)
		_ = nextClient.send(protocol.MsgSwitch, []byte{1})
		if prevTarget == "local" && s.cfg.Clipboard {
			go func(nc *remoteClient) {
				kind, data, err := s.clip.ReadItem()
				if err != nil || len(data) == 0 {
					return
				}
				if kind == clipboard.KindPNG {
					_ = nc.send(protocol.MsgClipboardImg, data)
				} else if kind == clipboard.KindText {
					_ = nc.send(protocol.MsgClipboard, data)
				}
			}(nextClient)
		}
	} else {
		log.Printf("<<< [mac-server] Switching control: %s -> local (macOS)", prevTarget)
	}
	s.broadcastActiveTarget(target)
}

func (s *Server) broadcastActiveTarget(target string) {
	s.mu.Lock()
	list := make([]*remoteClient, 0, len(s.clients))
	for _, rc := range s.clients {
		list = append(list, rc)
	}
	s.mu.Unlock()
	for _, rc := range list {
		_ = rc.send(protocol.MsgActiveTarget, []byte(target))
	}
}

func (s *Server) sendInputToActive(ev protocol.InputEvent) {
	s.mu.Lock()
	target := s.activeTarget
	var dest *remoteClient
	if target != "local" {
		dest = s.clients[target]
	}
	s.mu.Unlock()
	if dest == nil {
		return
	}
	if err := dest.send(protocol.MsgInput, protocol.EncodeInputEvent(ev)); err != nil {
		log.Printf("send input to %q failed (%v); returning to local macOS", target, err)
		s.switchTarget("local")
	}
}

//export goTapEventCallback
func goTapEventCallback(kind C.int, code C.uint16_t, value C.int32_t, dx C.int32_t, dy C.int32_t) C.bool {
	activeMacServerMu.Lock()
	s := activeMacServer
	activeMacServerMu.Unlock()
	if s == nil {
		return C.bool(false)
	}

	now := time.Now()
	switch int(kind) {
	case C.TAP_EV_KEY_DOWN, C.TAP_EV_KEY_UP:
		linuxCode, ok := macToLinuxKey[uint16(code)]
		if !ok {
			s.mu.Lock()
			grabbed := s.grabbed
			s.mu.Unlock()
			return C.bool(grabbed)
		}
		if s.hotkey.Feed(linuxCode, int32(value), now) {
			go s.cycleTarget()
			return C.bool(true)
		}
		s.mu.Lock()
		grabbed := s.grabbed
		s.mu.Unlock()
		if grabbed {
			s.sendInputToActive(protocol.InputEvent{Type: evKey, Code: linuxCode, Value: int32(value)})
		}
		return C.bool(grabbed)

	case C.TAP_EV_FLAGS:
		vk := uint16(code)
		linuxCode, ok := macToLinuxKey[vk]
		if !ok {
			return C.bool(false)
		}
		mask := modifierFlagForVK(vk)
		down := (uint32(value) & mask) != 0
		s.mu.Lock()
		prev := s.modState[vk]
		s.modState[vk] = down
		grabbed := s.grabbed
		s.mu.Unlock()
		if prev == down {
			return C.bool(grabbed)
		}
		val := int32(0)
		if down {
			val = 1
		}
		if s.hotkey.Feed(linuxCode, val, now) {
			go s.cycleTarget()
			return C.bool(true)
		}
		if grabbed {
			s.sendInputToActive(protocol.InputEvent{Type: evKey, Code: linuxCode, Value: val})
		}
		return C.bool(grabbed)

	case C.TAP_EV_MOUSE_MOVE:
		s.mu.Lock()
		grabbed := s.grabbed
		s.mu.Unlock()
		if grabbed {
			if dx != 0 {
				s.sendInputToActive(protocol.InputEvent{Type: evRel, Code: relX, Value: int32(dx)})
			}
			if dy != 0 {
				s.sendInputToActive(protocol.InputEvent{Type: evRel, Code: relY, Value: int32(dy)})
			}
		}
		return C.bool(grabbed)

	case C.TAP_EV_MOUSE_BTN:
		s.mu.Lock()
		grabbed := s.grabbed
		s.mu.Unlock()
		if grabbed {
			s.sendInputToActive(protocol.InputEvent{Type: evKey, Code: uint16(code), Value: int32(value)})
		}
		return C.bool(grabbed)

	case C.TAP_EV_SCROLL:
		s.mu.Lock()
		grabbed := s.grabbed
		s.mu.Unlock()
		if grabbed {
			if dy != 0 {
				s.sendInputToActive(protocol.InputEvent{Type: evRel, Code: relWheel, Value: int32(dy)})
			}
			if dx != 0 {
				s.sendInputToActive(protocol.InputEvent{Type: evRel, Code: relHWheel, Value: int32(dx)})
			}
		}
		return C.bool(grabbed)
	}
	return C.bool(false)
}

func (s *Server) handleClient(conn net.Conn) {
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(15 * time.Second)
	} else if tlsConn, ok := conn.(*tls.Conn); ok {
		if raw, ok := tlsConn.NetConn().(*net.TCPConn); ok {
			_ = raw.SetNoDelay(true)
			_ = raw.SetKeepAlive(true)
			_ = raw.SetKeepAlivePeriod(15 * time.Second)
		}
	}
	remoteAddr := conn.RemoteAddr().String()
	remoteIP, _, _ := net.SplitHostPort(remoteAddr)

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	f, err := protocol.ReadFrame(conn)
	if err != nil || f.Type != protocol.MsgAuth {
		_ = protocol.WriteFrame(conn, protocol.MsgAuthErr, []byte("invalid auth"))
		_ = conn.Close()
		return
	}
	token, clientName := protocol.DecodeAuth(f.Payload)
	clientName = strings.ToLower(strings.TrimSpace(clientName))
	if clientName == "" || clientName == "local" {
		clientName = "linux"
	}
	if token != s.cfg.Token {
		_ = protocol.WriteFrame(conn, protocol.MsgAuthErr, []byte("invalid token"))
		_ = conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	rc := &remoteClient{name: clientName, remoteIP: remoteIP, conn: conn}
	if err := rc.send(protocol.MsgAuthOK, nil); err != nil {
		_ = conn.Close()
		return
	}

	s.mu.Lock()
	if old, exists := s.clients[clientName]; exists {
		_ = old.conn.Close()
	}
	s.clients[clientName] = rc
	curActive := s.activeTarget
	s.mu.Unlock()

	log.Printf("[mac-server] client authenticated: %q (%s)", clientName, remoteAddr)
	_ = rc.send(protocol.MsgActiveTarget, []byte(curActive))

	defer func() {
		var wasActive bool
		s.mu.Lock()
		if s.clients[clientName] == rc {
			delete(s.clients, clientName)
			if s.activeTarget == clientName {
				s.activeTarget = "local"
				if s.grabbed {
					s.grabbed = false
					wasActive = true
				}
			}
		}
		s.mu.Unlock()
		if wasActive {
			C.tap_set_grabbed(C.bool(false))
			s.broadcastActiveTarget("local")
		}
		_ = conn.Close()
		log.Printf("[mac-server] client disconnected: %q (%s)", clientName, remoteAddr)
	}()

	for {
		frame, err := protocol.ReadFrame(conn)
		if err != nil {
			return
		}
		switch frame.Type {
		case protocol.MsgClipboard:
			if s.cfg.Clipboard && len(frame.Payload) > 0 {
				_ = s.clip.Write(frame.Payload)
			}
		case protocol.MsgClipboardImg:
			if s.cfg.Clipboard && len(frame.Payload) > 0 {
				_ = s.clip.WritePNG(frame.Payload)
			}
		case protocol.MsgSwitchReq:
			target := protocol.DecodeSwitchTarget(frame.Payload, clientName)
			s.switchTarget(target)
		case protocol.MsgPing:
			_ = rc.send(protocol.MsgPong, nil)
		case protocol.MsgClientList:
			var ignored []protocol.ClientStatus
			_ = json.Unmarshal(frame.Payload, &ignored)
		}
	}
}

func (s *Server) Run(ctx context.Context) error {
	activeMacServerMu.Lock()
	activeMacServer = s
	activeMacServerMu.Unlock()
	defer func() {
		C.tap_stop()
		activeMacServerMu.Lock()
		if activeMacServer == s {
			activeMacServer = nil
		}
		activeMacServerMu.Unlock()
	}()

	if rc := int(C.c_tap_start_bridge()); rc != 0 {
		return fmt.Errorf("failed to create macOS CGEventTap (code %d) — grant Accessibility & Input Monitoring permissions in System Settings", rc)
	}
	log.Printf("[mac-server] macOS CGEventTap active (bidirectional Mac -> Linux/Pi server mode)")

	var ln net.Listener
	var err error
	var certFP string
	if s.cfg.TLS.Enabled {
		cert, fp, certErr := tlsutil.EnsureServerCert(s.cfg.TLS.CertFile, s.cfg.TLS.KeyFile)
		if certErr != nil {
			return fmt.Errorf("TLS cert setup: %w", certErr)
		}
		certFP = fp
		ln, err = tls.Listen("tcp", s.cfg.Listen, tlsutil.ServerTLSConfig(cert))
	} else {
		ln, err = net.Listen("tcp", s.cfg.Listen)
	}
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.cfg.Listen, err)
	}
	defer ln.Close()

	if s.cfg.Discovery {
		_, portStr, _ := net.SplitHostPort(s.cfg.Listen)
		port, _ := strconv.Atoi(portStr)
		if port <= 0 {
			port = 24800
		}
		adv, err := discovery.Advertise("", port, certFP)
		if err != nil {
			log.Printf("warning: mDNS advertisement failed: %v", err)
		} else {
			defer adv.Close()
			log.Printf("mDNS advertising %s on port %d", discovery.ServiceType, port)
		}
	}

	log.Printf("[mac-server] listening on %s (TLS=%v, hotkey=%s)", s.cfg.Listen, s.cfg.TLS.Enabled, s.cfg.Hotkey.Mode)
	if certFP != "" {
		log.Printf("[mac-server] TLS fingerprint: %s", certFP)
	}

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return nil
			default:
				log.Printf("accept error: %v", err)
				continue
			}
		}
		go s.handleClient(conn)
	}
}
