//go:build darwin

package server

/*
#cgo LDFLAGS: -framework CoreGraphics -framework ApplicationServices -framework CoreFoundation
#include "tap_darwin.h"

extern bool goTapEventCallback(int kind, uint16_t code, int32_t value, int32_t dx, int32_t dy, double cx, double cy);
static int c_tap_start_bridge(void) {
    return tap_start(goTapEventCallback);
}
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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lankvm/internal/clipboard"
	"lankvm/internal/config"
	"lankvm/internal/discovery"
	"lankvm/internal/display"
	"lankvm/internal/layout"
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

	mu             sync.Mutex
	activeTarget   string
	grabbed        bool
	clients        map[string]*remoteClient
	modState       map[uint16]bool
	localMonitors  []protocol.MonitorRect
	clientMonitors map[string][]protocol.MonitorRect
	edgePushEdge   string
	edgePushAcc    float64
	lastEdgeSwitch time.Time
	statusFn       func(listenAddr, activeTarget string, edgeOn bool, clients []protocol.DeviceLayoutNode)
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
	if cfg.Layout.Devices == nil {
		cfg.Layout.Devices = make(map[string]config.LayoutDevicePos)
	}
	if cfg.Layout.EdgeResistance <= 0 {
		cfg.Layout.EdgeResistance = 35
	}
	s := &Server{
		cfg:            cfg,
		cfgPath:        cfgPath,
		hotkey:         hk,
		clip:           &clipboard.DarwinClipboard{},
		activeTarget:   "local",
		clients:        make(map[string]*remoteClient),
		modState:       make(map[uint16]bool),
		clientMonitors: make(map[string][]protocol.MonitorRect),
	}
	s.refreshLocalMonitors()
	return s, nil
}

func DiscoverDevices(patterns []string) ([]string, error) {
	return []string{"macOS CGEventTap (HID Keyboard & Mouse)"}, nil
}

func normalizeTarget(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	if t == "" {
		return "local"
	}
	return t
}

func (s *Server) SetStatusHandler(fn func(listenAddr, activeTarget string, edgeOn bool, clients []protocol.DeviceLayoutNode)) {
	s.mu.Lock()
	s.statusFn = fn
	s.mu.Unlock()
	s.notifyStatus()
}

func (s *Server) notifyStatus() {
	s.mu.Lock()
	fn := s.statusFn
	listen := s.cfg.Listen
	active := s.activeTarget
	edgeOn := s.cfg.Layout.EdgeEnabled
	st := s.buildLayoutStateLocked()
	s.mu.Unlock()
	if fn != nil {
		go fn(listen, active, edgeOn, st.Devices)
	}
}

func (s *Server) refreshLocalMonitors() {
	var rects [16]C.tap_display_rect
	n := int(C.tap_get_displays(&rects[0], 16))
	var raw []protocol.MonitorRect
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("Display %d", i+1)
		if bool(rects[i].primary) {
			name = "Built-in / Main"
		}
		raw = append(raw, protocol.MonitorRect{
			Name:    name,
			X:       int(rects[i].x),
			Y:       int(rects[i].y),
			Width:   int(rects[i].width),
			Height:  int(rects[i].height),
			Primary: bool(rects[i].primary),
		})
	}
	if len(raw) == 0 {
		raw = []protocol.MonitorRect{{Name: "Display 1", Width: 1920, Height: 1080, Primary: true}}
	}
	s.mu.Lock()
	s.localMonitors = layout.NormalizeMonitors(raw)
	s.mu.Unlock()
}

func (s *Server) monitorsForLocked(name string) []protocol.MonitorRect {
	if name == "local" {
		if len(s.localMonitors) > 0 {
			return s.localMonitors
		}
		return []protocol.MonitorRect{{Name: "Display 1", Width: 1920, Height: 1080, Primary: true}}
	}
	if m, ok := s.clientMonitors[name]; ok && len(m) > 0 {
		return m
	}
	return []protocol.MonitorRect{{Name: "Display 1", Width: 1920, Height: 1080, Primary: true}}
}

func (s *Server) buildLayoutStateLocked() protocol.LayoutState {
	seen := make(map[string]bool)
	var names []string
	add := func(n string) {
		n = normalizeTarget(n)
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	add("local")
	for _, t := range s.cfg.Targets {
		add(t)
	}
	for name := range s.cfg.Clients {
		add(name)
	}
	for name := range s.clients {
		add(name)
	}

	nodes := make([]protocol.DeviceLayoutNode, 0, len(names))
	for _, n := range names {
		mons := s.monitorsForLocked(n)
		online := n == "local"
		if !online {
			_, online = s.clients[n]
		}
		nodes = append(nodes, protocol.DeviceLayoutNode{
			Name:     n,
			Online:   online,
			Active:   s.activeTarget == n,
			IsLocal:  n == "local",
			Monitors: mons,
		})
	}
	defaults := layout.DefaultPositions(nodes)
	for i := range nodes {
		if pos, ok := s.cfg.Layout.Devices[nodes[i].Name]; ok {
			nodes[i].X = pos.X
			nodes[i].Y = pos.Y
		} else {
			d := defaults[nodes[i].Name]
			nodes[i].X = d[0]
			nodes[i].Y = d[1]
		}
	}
	return protocol.LayoutState{
		EdgeEnabled:     s.cfg.Layout.EdgeEnabled,
		EdgeResistance:  s.cfg.Layout.EdgeResistance,
		LocalMouseScale: 1.0,
		Devices:         nodes,
	}
}

func (s *Server) broadcastLayoutState() {
	s.mu.Lock()
	st := s.buildLayoutStateLocked()
	list := make([]*remoteClient, 0, len(s.clients))
	for _, rc := range s.clients {
		list = append(list, rc)
	}
	s.mu.Unlock()
	payload, err := json.Marshal(st)
	if err != nil {
		return
	}
	for _, rc := range list {
		_ = rc.send(protocol.MsgLayoutState, payload)
	}
	s.notifyStatus()
}

func (s *Server) broadcastClientList() {
	list := s.GetClients()
	payload, err := json.Marshal(list)
	if err != nil {
		return
	}
	s.mu.Lock()
	rcs := make([]*remoteClient, 0, len(s.clients))
	for _, rc := range s.clients {
		rcs = append(rcs, rc)
	}
	s.mu.Unlock()
	for _, rc := range rcs {
		_ = rc.send(protocol.MsgClientList, payload)
	}
}

func (s *Server) GetClients() []protocol.ClientStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := make(map[string]bool)
	var names []string
	add := func(n string) {
		n = normalizeTarget(n)
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	add("local")
	for _, t := range s.cfg.Targets {
		add(t)
	}
	for n := range s.cfg.Clients {
		add(n)
	}
	for n := range s.clients {
		add(n)
	}
	out := make([]protocol.ClientStatus, 0, len(names))
	for _, n := range names {
		st := protocol.ClientStatus{
			Name:    n,
			Active:  s.activeTarget == n,
			IsLocal: n == "local",
			Online:  n == "local",
		}
		if entry, ok := s.cfg.Clients[n]; ok {
			st.PinnedIP = entry.IP
			st.Shortcut = entry.Shortcut
		}
		if rc, ok := s.clients[n]; ok {
			st.Online = true
			st.IP = rc.remoteIP
		}
		out = append(out, st)
	}
	return out
}

func (s *Server) UpdateClientConfig(upd protocol.ClientConfigUpdate) error {
	name := normalizeTarget(upd.Name)
	s.mu.Lock()
	if upd.Remove && name != "local" {
		delete(s.cfg.Clients, name)
	} else {
		entry := s.cfg.Clients[name]
		entry.IP = strings.TrimSpace(upd.PinnedIP)
		entry.Shortcut = upd.Shortcut
		s.cfg.Clients[name] = entry
	}
	s.mu.Unlock()
	s.broadcastClientList()
	return nil
}

func (s *Server) GetLayout() protocol.LayoutState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buildLayoutStateLocked()
}

func (s *Server) UpdateLayout(upd protocol.LayoutUpdate) error {
	s.mu.Lock()
	s.cfg.Layout.EdgeEnabled = upd.EdgeEnabled
	if upd.EdgeResistance > 0 {
		s.cfg.Layout.EdgeResistance = upd.EdgeResistance
	}
	if s.cfg.Layout.Devices == nil {
		s.cfg.Layout.Devices = make(map[string]config.LayoutDevicePos)
	}
	for name, pos := range upd.Positions {
		s.cfg.Layout.Devices[normalizeTarget(name)] = config.LayoutDevicePos{X: pos[0], Y: pos[1]}
	}
	s.mu.Unlock()
	s.broadcastLayoutState()
	return nil
}

func (s *Server) ToggleEdgeSwitching() bool {
	s.mu.Lock()
	s.cfg.Layout.EdgeEnabled = !s.cfg.Layout.EdgeEnabled
	on := s.cfg.Layout.EdgeEnabled
	s.mu.Unlock()
	s.broadcastLayoutState()
	return on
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

func (s *Server) warpRemoteCursor(target string, x, y float64) {
	if target == "local" {
		C.tap_warp_cursor(C.double(x), C.double(y))
		return
	}
	s.mu.Lock()
	rc := s.clients[target]
	s.mu.Unlock()
	if rc == nil {
		return
	}
	if payload, err := json.Marshal(protocol.WarpCursorEvent{X: x, Y: y}); err == nil {
		_ = rc.send(protocol.MsgWarpCursor, payload)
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
	s.notifyStatus()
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

func (s *Server) checkLocalMacEdge(dx, dy int32, cx, cy float64) {
	s.mu.Lock()
	if !s.cfg.Layout.EdgeEnabled || s.grabbed || len(s.clients) == 0 || time.Since(s.lastEdgeSwitch) < 350*time.Millisecond {
		s.mu.Unlock()
		return
	}
	lw, lh := layout.BoundingBox(s.localMonitors)
	thresh := float64(s.cfg.Layout.EdgeResistance)
	if thresh <= 0 {
		thresh = 35
	}

	edge := ""
	var push float64
	if cx <= 1 && dx < 0 {
		edge = "left"
		push = float64(-dx)
	} else if cx >= float64(lw-2) && dx > 0 {
		edge = "right"
		push = float64(dx)
	} else if cy <= 1 && dy < 0 {
		edge = "top"
		push = float64(-dy)
	} else if cy >= float64(lh-2) && dy > 0 {
		edge = "bottom"
		push = float64(dy)
	}
	if edge == "" {
		s.edgePushEdge = ""
		s.edgePushAcc = 0
		s.mu.Unlock()
		return
	}
	if s.edgePushEdge != edge {
		s.edgePushEdge = edge
		s.edgePushAcc = 0
	}
	s.edgePushAcc += push
	if s.edgePushAcc < thresh {
		s.mu.Unlock()
		return
	}
	st := s.buildLayoutStateLocked()
	dest, ex, ey, ok := layout.FindNeighbor(st.Devices, "local", edge, cx, cy)
	if !ok {
		s.edgePushAcc = 0
		s.mu.Unlock()
		return
	}
	s.lastEdgeSwitch = time.Now()
	s.edgePushEdge = ""
	s.edgePushAcc = 0
	s.mu.Unlock()

	log.Printf("[mac-server] edge cross local (%s @ %.0f,%.0f) -> %s at (%.0f, %.0f)", edge, cx, cy, dest, ex, ey)
	s.switchTarget(dest)
	s.warpRemoteCursor(dest, ex, ey)
}

func (s *Server) handleClientEdgeCross(payload []byte, fromClient string) {
	var ev protocol.EdgeCrossEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		return
	}
	s.mu.Lock()
	if !s.cfg.Layout.EdgeEnabled || s.activeTarget != fromClient || time.Since(s.lastEdgeSwitch) < 350*time.Millisecond {
		s.mu.Unlock()
		return
	}
	st := s.buildLayoutStateLocked()
	dest, ex, ey, ok := layout.FindNeighbor(st.Devices, fromClient, ev.Edge, ev.X, ev.Y)
	if !ok {
		s.mu.Unlock()
		return
	}
	s.lastEdgeSwitch = time.Now()
	s.mu.Unlock()

	log.Printf("[mac-server] edge cross %s (%s) -> %s at (%.0f, %.0f)", fromClient, ev.Edge, dest, ex, ey)
	s.switchTarget(dest)
	s.warpRemoteCursor(dest, ex, ey)
}

//export goTapEventCallback
func goTapEventCallback(kind C.int, code C.uint16_t, value C.int32_t, dx C.int32_t, dy C.int32_t, cx C.double, cy C.double) C.bool {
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
		} else {
			go s.checkLocalMacEdge(int32(dx), int32(dy), float64(cx), float64(cy))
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
		clientName = "client"
	}
	if token != s.cfg.Token {
		_ = protocol.WriteFrame(conn, protocol.MsgAuthErr, []byte("invalid token"))
		_ = conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	// Dedicated low-latency TLS video stream socket (for Mac-to-Mac Extended Display!)
	if clientName == "__video__" {
		if err := protocol.WriteFrame(conn, protocol.MsgAuthOK, nil); err != nil {
			_ = conn.Close()
			return
		}
		log.Printf("[mac-server] dedicated TLS video stream connected from %s", remoteAddr)
		defer func() {
			_ = conn.Close()
			log.Printf("[mac-server] dedicated TLS video stream closed (%s)", remoteAddr)
		}()
		br := bufio.NewReaderSize(conn, 256*1024)
		for {
			frame, err := protocol.ReadFrame(br)
			if err != nil {
				return
			}
			if frame.Type == protocol.MsgVideoFrame {
				display.PushVideoFrame(frame.Payload)
			}
		}
	}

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
	s.broadcastClientList()
	s.broadcastLayoutState()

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
		s.broadcastClientList()
		s.broadcastLayoutState()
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
		case protocol.MsgMonitors:
			var mons []protocol.MonitorRect
			if err := json.Unmarshal(frame.Payload, &mons); err == nil && len(mons) > 0 {
				s.mu.Lock()
				s.clientMonitors[clientName] = layout.NormalizeMonitors(mons)
				s.mu.Unlock()
				s.broadcastLayoutState()
			}
		case protocol.MsgLayoutUpdate:
			var upd protocol.LayoutUpdate
			if err := json.Unmarshal(frame.Payload, &upd); err == nil {
				_ = s.UpdateLayout(upd)
			}
		case protocol.MsgEdgeCross:
			s.handleClientEdgeCross(frame.Payload, clientName)
		case protocol.MsgClientConfig:
			var upd protocol.ClientConfigUpdate
			if err := json.Unmarshal(frame.Payload, &upd); err == nil {
				_ = s.UpdateClientConfig(upd)
			}
		case protocol.MsgExtendStart:
			var req protocol.ExtendStartRequest
			if err := json.Unmarshal(frame.Payload, &req); err == nil {
				log.Printf("[mac-server] opening macOS hardware viewer for %s (%dx%d)", clientName, req.Width, req.Height)
				display.OpenViewer(
					fmt.Sprintf("OwlKVM — %s Extended Display", strings.ToUpper(clientName)),
					req.Width, req.Height,
					func() {
						_ = rc.send(protocol.MsgExtendStop, nil)
					},
				)
			}
		case protocol.MsgExtendStop:
			display.CloseViewer()
		case protocol.MsgVideoFrame:
			display.PushVideoFrame(frame.Payload)
		case protocol.MsgPing:
			_ = rc.send(protocol.MsgPong, nil)
		}
	}
}

func (s *Server) Run(ctx context.Context) error {
	activeMacServerMu.Lock()
	activeMacServer = s
	activeMacServerMu.Unlock()
	defer func() {
		C.tap_stop()
		display.CloseViewer()
		activeMacServerMu.Lock()
		if activeMacServer == s {
			activeMacServer = nil
		}
		activeMacServerMu.Unlock()
	}()

	if rc := int(C.c_tap_start_bridge()); rc != 0 {
		return fmt.Errorf("failed to create macOS CGEventTap (code %d) — grant Accessibility & Input Monitoring permissions in System Settings", rc)
	}
	log.Printf("[mac-server] macOS CGEventTap active (Mac-to-Mac / Mac-to-Linux Server mode)")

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
	s.notifyStatus()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
		s.mu.Lock()
		for _, rc := range s.clients {
			_ = rc.conn.Close()
		}
		s.mu.Unlock()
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
