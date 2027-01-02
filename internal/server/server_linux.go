//go:build linux

package server

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"lankvm/internal/clipboard"
	"lankvm/internal/config"
	"lankvm/internal/discovery"
	"lankvm/internal/display"
	"lankvm/internal/layout"
	"lankvm/internal/protocol"
	"lankvm/internal/tlsutil"
)

const (
	evSyn      = 0x00
	evKey      = 0x01
	evRel      = 0x02
	relX       = 0x00
	relY       = 0x01
	eviocGrab  = 0x40044590
	eventBytes = 24
)

type rawInputEvent struct {
	Sec   int64
	Usec  int64
	Type  uint16
	Code  uint16
	Value int32
}

type evdevDevice struct {
	path string
	file *os.File
}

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
	cfg        config.ServerConfig
	cfgPath    string
	hotkey     *HotkeyDetector
	gazeHotkey *HotkeyDetector
	clip       *clipboard.LinuxClipboard

	devMu    sync.Mutex
	devices  map[string]*evdevDevice
	eventsCh chan protocol.InputEvent

	mu           sync.Mutex
	activeTarget string
	grabbed      bool
	clients      map[string]*remoteClient

	// Held physical keys/buttons on the server so gaze never switches mid-keystroke.
	heldKeys    map[uint16]bool
	lastKeyTime time.Time

	// Double-Ctrl chord state (Double-RightCtrl + 1/2/3, G, or O)
	chordActive      bool
	chordTempGrab    bool
	chordPendingSlot int
	chordPendingGaze bool
	chordPendingOwl  bool
	chordUntil       time.Time
	chordTimer       *time.Timer
	suppressedKeys   map[uint16]bool

	// 2D multi-monitor layout & mouse edge-switching state
	localMonitors        []protocol.MonitorRect
	clientMonitors       map[string][]protocol.MonitorRect
	extendedLocalMonitor string // local monitor currently lent out as remote Extended Display
	warper               *localCursorWarper
	wlEdges        *waylandEdgeDetector
	cursorX        float64
	cursorY        float64
	lastMouseEv    time.Time
	edgePushEdge   string
	edgePushAcc    float64
	edgePushStart  time.Time
	edgePushLast   time.Time
	lastEdgeSwitch time.Time
}

func New(cfg config.ServerConfig, cfgPath string) (*Server, error) {
	hk, err := NewHotkeyDetector(cfg.Hotkey)
	if err != nil {
		return nil, err
	}
	gazeHK, err := NewHotkeyDetector(config.HotkeyConfig{
		Mode: "combo",
		Keys: []string{"left_ctrl", "left_alt", "g"},
	})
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
		cfg.Layout.EdgeResistance = 90
	}
	localMons := layout.DetectLocalMonitors()
	lw, lh := layout.BoundingBox(localMons)
	log.Printf("[layout] detected %d local Linux monitor(s): %+v", len(localMons), localMons)
	return &Server{
		cfg:            cfg,
		cfgPath:        cfgPath,
		hotkey:         hk,
		gazeHotkey:     gazeHK,
		clip:           &clipboard.LinuxClipboard{TargetUser: cfg.ClipboardUser},
		devices:        make(map[string]*evdevDevice),
		eventsCh:       make(chan protocol.InputEvent, 512),
		activeTarget:   "local",
		clients:        make(map[string]*remoteClient),
		heldKeys:       make(map[uint16]bool),
		suppressedKeys: make(map[uint16]bool),
		localMonitors:  localMons,
		clientMonitors: make(map[string][]protocol.MonitorRect),
		warper:         newLocalWarper(),
		wlEdges:        newWaylandEdgeDetector(),
		cursorX:        float64(lw) / 2,
		cursorY:        float64(lh) / 2,
	}, nil
}

func DiscoverDevices(patterns []string) ([]string, error) {
	seen := make(map[string]bool)
	var result []string
	for _, pat := range patterns {
		matches, err := filepath.Glob(pat)
		if err != nil {
			return nil, fmt.Errorf("bad device glob %q: %w", pat, err)
		}
		for _, m := range matches {
			realPath, err := filepath.EvalSymlinks(m)
			if err != nil {
				continue
			}
			if !seen[realPath] {
				seen[realPath] = true
				result = append(result, realPath)
			}
		}
	}
	sort.Strings(result)
	return result, nil
}

func (s *Server) syncDevices(ctx context.Context) {
	paths, err := DiscoverDevices(s.cfg.Devices)
	if err != nil {
		log.Printf("device discovery error: %v", err)
		return
	}

	s.mu.Lock()
	currentlyGrabbed := s.grabbed
	s.mu.Unlock()

	for _, p := range paths {
		s.devMu.Lock()
		_, exists := s.devices[p]
		s.devMu.Unlock()
		if exists {
			continue
		}

		f, err := os.OpenFile(p, os.O_RDONLY, 0)
		if err != nil {
			log.Printf("warning: cannot open %s: %v", p, err)
			continue
		}
		d := &evdevDevice{path: p, file: f}
		if currentlyGrabbed {
			_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, d.file.Fd(), eviocGrab, 1)
			if errno != 0 {
				log.Printf("warning: EVIOCGRAB(true) on hotplugged %s failed: %v", d.path, errno)
			}
		}

		s.devMu.Lock()
		s.devices[p] = d
		s.devMu.Unlock()

		log.Printf("opened input device: %s", p)
		go s.readDeviceLoop(ctx, d)
	}
}

func (s *Server) watchDevicesLoop(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.syncDevices(ctx)
		}
	}
}

func (s *Server) closeDevices() {
	s.setGrab(false)
	if s.warper != nil {
		s.warper.Close()
	}
	s.devMu.Lock()
	defer s.devMu.Unlock()
	for p, d := range s.devices {
		_ = d.file.Close()
		delete(s.devices, p)
	}
}

func (s *Server) setGrab(grab bool) {
	var val uintptr
	if grab {
		val = 1
	}
	s.devMu.Lock()
	list := make([]*evdevDevice, 0, len(s.devices))
	for _, d := range s.devices {
		list = append(list, d)
	}
	s.devMu.Unlock()

	for _, d := range list {
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, d.file.Fd(), eviocGrab, val)
		if errno != 0 && errno != syscall.ENODEV {
			log.Printf("warning: EVIOCGRAB(%v) on %s failed: %v", grab, d.path, errno)
		}
	}
}

func normalizeTarget(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	if t == "" || t == "linux" {
		return "local"
	}
	return t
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
	s.broadcastClientList()
	s.broadcastLayoutState()
}

func (s *Server) monitorsForLocked(name string) []protocol.MonitorRect {
	if name == "local" {
		if len(s.localMonitors) > 0 {
			return s.localMonitors
		}
		return layout.NormalizeMonitors(nil)
	}
	if mons, ok := s.clientMonitors[name]; ok && len(mons) > 0 {
		return mons
	}
	return layout.NormalizeMonitors(nil)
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

	// Fill positions from saved config or auto-place cleanly side-by-side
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

	res := s.cfg.Layout.EdgeResistance
	if res <= 0 {
		res = 70
	}
	scale := s.cfg.Layout.LocalMouseScale
	if scale <= 0 {
		scale = 0.45
	}
	return protocol.LayoutState{
		EdgeEnabled:     s.cfg.Layout.EdgeEnabled,
		EdgeResistance:  res,
		LocalMouseScale: scale,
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
}

func (s *Server) handleLayoutUpdate(payload []byte, fromClient string) {
	var req protocol.LayoutUpdate
	if err := json.Unmarshal(payload, &req); err != nil {
		log.Printf("[layout] bad update from %q: %v", fromClient, err)
		return
	}
	s.mu.Lock()
	s.cfg.Layout.EdgeEnabled = req.EdgeEnabled
	if req.EdgeResistance >= 10 && req.EdgeResistance <= 300 {
		s.cfg.Layout.EdgeResistance = req.EdgeResistance
	}
	if req.LocalMouseScale >= 0.15 && req.LocalMouseScale <= 1.50 {
		s.cfg.Layout.LocalMouseScale = req.LocalMouseScale
	}
	if s.cfg.Layout.Devices == nil {
		s.cfg.Layout.Devices = make(map[string]config.LayoutDevicePos)
	}
	for name, pos := range req.Positions {
		s.cfg.Layout.Devices[normalizeTarget(name)] = config.LayoutDevicePos{X: pos[0], Y: pos[1]}
	}
	cfgCopy := s.cfg
	cfgPath := s.cfgPath
	s.mu.Unlock()

	if cfgPath != "" {
		if err := config.SaveServerConfig(cfgPath, cfgCopy); err != nil {
			log.Printf("[layout] failed to save %s: %v", cfgPath, err)
		} else {
			log.Printf("[layout] saved 2D layout (edge_enabled=%v resistance=%d) to %s",
				cfgCopy.Layout.EdgeEnabled, cfgCopy.Layout.EdgeResistance, cfgPath)
		}
	}
	s.broadcastLayoutState()
}

func (s *Server) warpRemoteCursor(target string, x, y float64) {
	if target == "local" {
		s.mu.Lock()
		mons := s.monitorsForLocked("local")
		extMon := s.extendedLocalMonitor
		s.mu.Unlock()
		lw, lh := layout.BoundingBox(mons)
		// If a local monitor is currently hosting a remote Extended Display (e.g. DP-1)
		// and Pop!_OS has another monitor (e.g. HDMI-A-1), land the cursor directly on
		// the remaining Pop!_OS monitor instead of behind the fullscreen extended display!
		if extMon != "" && len(mons) > 1 {
			inExt := false
			var other *protocol.MonitorRect
			for i := range mons {
				m := &mons[i]
				if m.Name == extMon {
					if x >= float64(m.X) && x < float64(m.X+m.Width) {
						inExt = true
					}
				} else if other == nil {
					other = m
				}
			}
			if inExt && other != nil {
				if x < float64(other.X) {
					x = float64(other.X) + 6
				} else {
					x = float64(other.X+other.Width) - 6
				}
				if y < float64(other.Y) {
					y = float64(other.Y) + 6
				} else if y >= float64(other.Y+other.Height) {
					y = float64(other.Y+other.Height) - 6
				}
			}
		}
		s.warper.WarpTo(x, y, lw, lh)
		return
	}
	s.mu.Lock()
	rc := s.clients[target]
	s.mu.Unlock()
	if rc == nil {
		return
	}
	payload, err := json.Marshal(protocol.WarpCursorEvent{X: x, Y: y})
	if err == nil {
		_ = rc.send(protocol.MsgWarpCursor, payload)
	}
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
	s.cursorX = ex
	s.cursorY = ey
	s.edgePushEdge = ""
	s.edgePushAcc = 0
	s.mu.Unlock()

	log.Printf("[layout] edge cross %s (%s) -> %s at (%.0f, %.0f)", fromClient, ev.Edge, dest, ex, ey)
	s.switchTarget(dest)
	s.warpRemoteCursor(dest, ex, ey)
}

// scaleLibinputDelta approximates libinput's adaptive pointer acceleration curve
// so the server's virtual cursor tracks the real Wayland/COSMIC cursor closely
// across both slow precision moves and fast flicks across ultrawide monitors.
func scaleLibinputDelta(delta float64, dt time.Duration) float64 {
	dtMs := float64(dt.Microseconds()) / 1000.0
	if dtMs < 1.0 {
		dtMs = 1.0
	} else if dtMs > 40.0 {
		dtMs = 40.0
	}
	ad := delta
	if ad < 0 {
		ad = -ad
	}
	// Speed in counts/ms
	speed := ad / dtMs
	gain := 0.65
	if speed > 0.35 {
		gain = 0.65 + (speed-0.35)*0.42
		if gain > 1.85 {
			gain = 1.85
		}
	}
	return delta * gain
}

func (s *Server) checkServerEdgeCrossing(dx, dy float64) bool {
	now := time.Now()
	s.mu.Lock()
	if !s.cfg.Layout.EdgeEnabled || time.Since(s.lastEdgeSwitch) < 350*time.Millisecond {
		s.lastMouseEv = now
		s.mu.Unlock()
		return false
	}
	cur := s.activeTarget
	// macOS reports its own exact native cursor edge crossings via MsgEdgeCross.
	// Server tracks virtual cursor for local Linux and non-macOS clients (e.g. Raspberry Pi).
	if cur != "local" && cur != "pi" {
		s.lastMouseEv = now
		s.mu.Unlock()
		return false
	}

	dt := now.Sub(s.lastMouseEv)
	s.lastMouseEv = now
	_ = dt

	// If connected to Wayland compositor (COSMIC/wlroots), use pixel-exact 1px edge barriers
	// instead of dead-reckoning — eliminates all DPI/acceleration drift completely!
	if cur == "local" && s.wlEdges.Connected() {
		edge, lx, ly, instant, active := s.wlEdges.ActiveEdge()
		if !active {
			s.edgePushEdge = ""
			s.edgePushAcc = 0
			s.mu.Unlock()
			return false
		}
		if !instant {
			var push float64
			switch edge {
			case "left":
				if dx < 0 {
					push = -dx
				} else if dx > 0 {
					s.edgePushAcc = 0
				}
			case "right":
				if dx > 0 {
					push = dx
				} else if dx < 0 {
					s.edgePushAcc = 0
				}
			case "top":
				if dy < 0 {
					push = -dy
				} else if dy > 0 {
					s.edgePushAcc = 0
				}
			case "bottom":
				if dy > 0 {
					push = dy
				} else if dy < 0 {
					s.edgePushAcc = 0
				}
			}
			if push <= 0 {
				s.mu.Unlock()
				return false
			}
			if s.edgePushEdge != edge || now.Sub(s.edgePushLast) > 220*time.Millisecond {
				s.edgePushEdge = edge
				s.edgePushAcc = 0
				s.edgePushStart = now
			}
			s.edgePushLast = now
			s.edgePushAcc += push
			thresh := float64(s.cfg.Layout.EdgeResistance)
			if thresh <= 0 {
				thresh = 45
			}
			if s.edgePushAcc < thresh {
				s.mu.Unlock()
				return false
			}
		}
		st := s.buildLayoutStateLocked()
		dest, ex, ey, ok := layout.FindNeighbor(st.Devices, cur, edge, lx, ly)
		if !ok {
			s.edgePushAcc = 0
			s.mu.Unlock()
			return false
		}
		s.lastEdgeSwitch = now
		s.cursorX = ex
		s.cursorY = ey
		s.edgePushEdge = ""
		s.edgePushAcc = 0
		s.mu.Unlock()

		s.wlEdges.ClearActive()
		log.Printf("[layout] wayland-exact edge cross %s (%s @ %.0f,%.0f) -> %s at (%.0f, %.0f)", cur, edge, lx, ly, dest, ex, ey)
		s.switchTarget(dest)
		s.warpRemoteCursor(dest, ex, ey)
		return true
	}

	if cur == "local" {
		scale := s.cfg.Layout.LocalMouseScale
		if scale <= 0 {
			scale = 0.45
		}
		dx *= scale
		dy *= scale
	}

	mons := s.monitorsForLocked(cur)
	nx := s.cursorX + dx
	ny := s.cursorY + dy
	if layout.ContainsPoint(mons, nx, ny) {
		s.cursorX = nx
		s.cursorY = ny
		// Only reset edge push when moving AWAY from the pushed edge (ignore perpendicular Y wiggle on left/right edges, and X wiggle on top/bottom edges).
		if s.edgePushEdge != "" {
			movedAway := (s.edgePushEdge == "left" && dx > 0) ||
				(s.edgePushEdge == "right" && dx < 0) ||
				(s.edgePushEdge == "top" && dy > 0) ||
				(s.edgePushEdge == "bottom" && dy < 0)
			if movedAway {
				s.edgePushEdge = ""
				s.edgePushAcc = 0
			}
		}
		s.mu.Unlock()
		return false
	}

	edge := layout.DetectOuterEdge(mons, s.cursorX, s.cursorY, dx, dy)
	s.cursorX, s.cursorY = layout.ClampToMonitors(mons, nx, ny)
	if edge == "" {
		s.mu.Unlock()
		return false
	}
	// Reset push accumulator if switching edges or after a pause (>220ms).
	if s.edgePushEdge != edge || now.Sub(s.edgePushLast) > 220*time.Millisecond {
		s.edgePushEdge = edge
		s.edgePushAcc = 0
		s.edgePushStart = now
	}
	s.edgePushLast = now
	if edge == "left" || edge == "right" {
		if dx < 0 {
			s.edgePushAcc += -dx
		} else {
			s.edgePushAcc += dx
		}
	} else {
		if dy < 0 {
			s.edgePushAcc += -dy
		} else {
			s.edgePushAcc += dy
		}
	}
	thresh := float64(s.cfg.Layout.EdgeResistance)
	if thresh <= 0 {
		thresh = 70
	}
	// Require BOTH distance resistance AND brief sustained push dwell (60ms).
	if s.edgePushAcc < thresh || now.Sub(s.edgePushStart) < 60*time.Millisecond {
		s.mu.Unlock()
		return false
	}

	st := s.buildLayoutStateLocked()
	dest, ex, ey, ok := layout.FindNeighbor(st.Devices, cur, edge, s.cursorX, s.cursorY)
	if !ok {
		s.edgePushAcc = 0
		s.mu.Unlock()
		return false
	}
	s.lastEdgeSwitch = now
	s.cursorX = ex
	s.cursorY = ey
	s.edgePushEdge = ""
	s.edgePushAcc = 0
	s.mu.Unlock()

	log.Printf("[layout] edge cross %s (%s) -> %s at (%.0f, %.0f)", cur, edge, dest, ex, ey)
	s.switchTarget(dest)
	s.warpRemoteCursor(dest, ex, ey)
	return true
}

func (s *Server) buildClientListLocked() []protocol.ClientStatus {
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

	// Build effective slot map for display (explicit Clients.Shortcut -> TargetShortcuts -> default order)
	shortcutFor := make(map[string]int)
	usedSlots := make(map[int]bool)
	for name, entry := range s.cfg.Clients {
		if entry.Shortcut >= 1 && entry.Shortcut <= 9 {
			n := normalizeTarget(name)
			shortcutFor[n] = entry.Shortcut
			usedSlots[entry.Shortcut] = true
		}
	}
	for slot, name := range s.cfg.TargetShortcuts {
		n := normalizeTarget(name)
		if _, ok := shortcutFor[n]; !ok && slot >= 1 && slot <= 9 && !usedSlots[slot] {
			shortcutFor[n] = slot
			usedSlots[slot] = true
		}
	}
	// Default fallback slots from target order for targets without an explicit shortcut
	order := s.targetOrderLocked()
	for idx, n := range order {
		slot := idx + 1
		if _, ok := shortcutFor[n]; !ok && slot <= 9 && !usedSlots[slot] {
			shortcutFor[n] = slot
			usedSlots[slot] = true
		}
	}

	out := make([]protocol.ClientStatus, 0, len(names))
	for _, n := range names {
		entry := s.cfg.Clients[n]
		st := protocol.ClientStatus{
			Name:     n,
			PinnedIP: entry.IP,
			Shortcut: shortcutFor[n],
			Active:   s.activeTarget == n,
			IsLocal:  n == "local",
		}
		if n == "local" {
			st.Online = true
			st.IP = "127.0.0.1 (server)"
		} else if rc, ok := s.clients[n]; ok {
			st.Online = true
			st.IP = rc.remoteIP
		}
		out = append(out, st)
	}
	return out
}

func (s *Server) broadcastClientList() {
	s.mu.Lock()
	items := s.buildClientListLocked()
	list := make([]*remoteClient, 0, len(s.clients))
	for _, rc := range s.clients {
		list = append(list, rc)
	}
	s.mu.Unlock()

	payload, err := json.Marshal(items)
	if err != nil {
		return
	}
	for _, rc := range list {
		_ = rc.send(protocol.MsgClientList, payload)
	}
}

func (s *Server) handleClientConfigUpdate(payload []byte, fromClient string) {
	var req protocol.ClientConfigUpdate
	if err := json.Unmarshal(payload, &req); err != nil {
		log.Printf("[clients] bad config update from %q: %v", fromClient, err)
		return
	}
	name := normalizeTarget(req.Name)
	pinnedIP := strings.TrimSpace(req.PinnedIP)
	if pinnedIP != "" && net.ParseIP(pinnedIP) == nil {
		log.Printf("[clients] rejected invalid pinned IP %q for %q", pinnedIP, name)
		return
	}

	s.mu.Lock()
	if s.cfg.Clients == nil {
		s.cfg.Clients = make(map[string]config.ClientEntry)
	}
	if req.Remove && name != "local" {
		delete(s.cfg.Clients, name)
	} else {
		// If assigning a shortcut 1..9, clear that slot from any other client so shortcuts never collide.
		if req.Shortcut >= 1 && req.Shortcut <= 9 {
			for otherName, other := range s.cfg.Clients {
				if normalizeTarget(otherName) != name && other.Shortcut == req.Shortcut {
					other.Shortcut = 0
					s.cfg.Clients[otherName] = other
				}
			}
			if s.cfg.TargetShortcuts != nil {
				delete(s.cfg.TargetShortcuts, req.Shortcut)
			}
		}
		entry := config.ClientEntry{
			IP:       pinnedIP,
			Shortcut: req.Shortcut,
		}
		if name == "local" {
			entry.IP = ""
		}
		s.cfg.Clients[name] = entry
		// Ensure name is included in Targets if not already present.
		found := false
		for _, t := range s.cfg.Targets {
			if normalizeTarget(t) == name {
				found = true
				break
			}
		}
		if !found && len(s.cfg.Targets) > 0 {
			s.cfg.Targets = append(s.cfg.Targets, name)
		}
	}
	cfgCopy := s.cfg
	cfgPath := s.cfgPath
	s.mu.Unlock()

	if cfgPath != "" {
		if err := config.SaveServerConfig(cfgPath, cfgCopy); err != nil {
			log.Printf("[clients] failed to save %s: %v", cfgPath, err)
		} else {
			log.Printf("[clients] updated %q (shortcut=%d pinned_ip=%q) and saved %s", name, req.Shortcut, pinnedIP, cfgPath)
		}
	}
	s.broadcastClientList()
	s.broadcastLayoutState()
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

	// Deactivate previous remote client if any
	if prevClient != nil {
		_ = prevClient.send(protocol.MsgSwitch, []byte{0})
		if target == "local" && s.cfg.Clipboard {
			go func(pc *remoteClient) {
				_ = pc.send(protocol.MsgClipboardReq, nil)
			}(prevClient)
		}
	}

	if needGrab {
		s.setGrab(true)
	} else if needUngrab {
		s.setGrab(false)
	}

	if nextClient != nil {
		log.Printf(">>> Switching control: %s -> %s", prevTarget, target)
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
		log.Printf("<<< Switching control: %s -> local (Linux)", prevTarget)
	}

	s.broadcastActiveTarget(target)
}

func (s *Server) cycleTarget() {
	s.mu.Lock()
	order := []string{"local"}
	var remoteNames []string
	for name := range s.clients {
		remoteNames = append(remoteNames, name)
	}
	sort.Strings(remoteNames)
	order = append(order, remoteNames...)
	cur := s.activeTarget
	s.mu.Unlock()

	if len(order) == 1 {
		log.Printf("hotkey pressed, but no remote clients are connected")
		return
	}
	nextIdx := 0
	for i, name := range order {
		if name == cur {
			nextIdx = (i + 1) % len(order)
			break
		}
	}
	s.switchTarget(order[nextIdx])
}

func (s *Server) readDeviceLoop(ctx context.Context, d *evdevDevice) {
	defer func() {
		s.devMu.Lock()
		if s.devices[d.path] == d {
			delete(s.devices, d.path)
		}
		s.devMu.Unlock()
		_ = d.file.Close()
	}()

	buf := make([]byte, eventBytes)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		n, err := d.file.Read(buf)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
				if errors.Is(err, syscall.ENODEV) || errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) {
					log.Printf("input device disconnected: %s (waiting for hotplug)", d.path)
					return
				}
				log.Printf("read error on %s: %v", d.path, err)
				time.Sleep(500 * time.Millisecond)
				continue
			}
		}
		if n != eventBytes {
			continue
		}
		raw := *(*rawInputEvent)(unsafe.Pointer(&buf[0]))
		if raw.Type == evSyn {
			continue
		}
		ev := protocol.InputEvent{
			Type:  raw.Type,
			Code:  raw.Code,
			Value: raw.Value,
		}
		select {
		case s.eventsCh <- ev:
		default:
		}
	}
}

func (s *Server) broadcastDeskAction(action string, exclude string) {
	s.mu.Lock()
	list := make([]*remoteClient, 0, len(s.clients))
	for name, rc := range s.clients {
		if name != exclude {
			list = append(list, rc)
		}
	}
	s.mu.Unlock()
	for _, rc := range list {
		_ = rc.send(protocol.MsgDeskAction, []byte(action))
	}
}

func (s *Server) findGraphicalSessions() []string {
	uid := fmt.Sprintf("%d", os.Getuid())
	seen := make(map[string]bool)
	var ids []string

	// 1. Primary graphical display session for current user (works inside systemd services).
	if out, err := exec.Command("loginctl", "show-user", uid, "-p", "Display", "--value").Output(); err == nil {
		if id := strings.TrimSpace(string(out)); id != "" {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	// 2. Any seat-attached sessions for current user.
	if out, err := exec.Command("loginctl", "list-sessions", "--no-legend").Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 4 && fields[1] == uid && strings.HasPrefix(fields[3], "seat") {
				id := fields[0]
				if !seen[id] {
					seen[id] = true
					ids = append(ids, id)
				}
			}
		}
	}
	return ids
}

func (s *Server) runLoginctlSessionAction(verb string) {
	sessions := s.findGraphicalSessions()
	if len(sessions) == 0 {
		if out, err := exec.Command("loginctl", verb+"-sessions").CombinedOutput(); err != nil {
			log.Printf("[presence] loginctl %s-sessions failed: %v (%s)", verb, err, strings.TrimSpace(string(out)))
		}
		return
	}
	for _, id := range sessions {
		if out, err := exec.Command("loginctl", verb+"-session", id).CombinedOutput(); err != nil {
			log.Printf("[presence] loginctl %s-session %s failed: %v (%s)", verb, id, err, strings.TrimSpace(string(out)))
		} else {
			log.Printf("[presence] loginctl %s-session %s succeeded", verb, id)
		}
	}
}

func (s *Server) handleDeskAction(action string, fromClient string) {
	log.Printf("[presence] desk action %q requested by %q", action, fromClient)
	switch action {
	case "lock":
		s.switchTarget("local")
		s.broadcastDeskAction("lock", fromClient)
		go s.runLoginctlSessionAction("lock")
	case "wake":
		s.broadcastDeskAction("wake", fromClient)
	case "unlock":
		s.broadcastDeskAction("wake", fromClient)
		go s.runLoginctlSessionAction("unlock")
	}
}

func (s *Server) broadcastGazeToggle() {
	s.mu.Lock()
	list := make([]*remoteClient, 0, len(s.clients))
	for _, rc := range s.clients {
		list = append(list, rc)
	}
	s.mu.Unlock()
	log.Printf(">>> Broadcasting Gaze ON/OFF toggle to clients")
	for _, rc := range list {
		_ = rc.send(protocol.MsgGazeToggle, nil)
	}
}

func (s *Server) broadcastOwlToggle() {
	s.mu.Lock()
	list := make([]*remoteClient, 0, len(s.clients))
	for _, rc := range s.clients {
		list = append(list, rc)
	}
	s.mu.Unlock()
	log.Printf(">>> Broadcasting OwlWatch ON/OFF toggle to clients")
	for _, rc := range list {
		_ = rc.send(protocol.MsgOwlToggle, nil)
	}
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
	var remoteNames []string
	for name := range s.clients {
		remoteNames = append(remoteNames, name)
	}
	sort.Strings(remoteNames)
	return append(order, remoteNames...)
}

func (s *Server) targetOrder() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.targetOrderLocked()
}

func (s *Server) resolveSlotTarget(slot int) (string, bool) {
	s.mu.Lock()
	for name, entry := range s.cfg.Clients {
		if entry.Shortcut == slot {
			s.mu.Unlock()
			return normalizeTarget(name), true
		}
	}
	if len(s.cfg.TargetShortcuts) > 0 {
		if t, ok := s.cfg.TargetShortcuts[slot]; ok && strings.TrimSpace(t) != "" {
			s.mu.Unlock()
			return normalizeTarget(t), true
		}
	}
	s.mu.Unlock()

	order := s.targetOrder()
	if slot < 1 || slot > len(order) {
		return "", false
	}
	return order[slot-1], true
}

func (s *Server) switchBySlot(slot int) {
	target, ok := s.resolveSlotTarget(slot)
	if !ok {
		log.Printf("target slot %d out of range (configured targets: %v)", slot, s.targetOrder())
		return
	}
	s.switchTarget(target)
}

func (s *Server) isTypingBusy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.heldKeys) > 0 {
		return true
	}
	return time.Since(s.lastKeyTime) < 300*time.Millisecond
}

func (s *Server) processEventsLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-s.eventsCh:
			now := time.Now()
			if ev.Type == evKey {
				// Track physically held keys/buttons to prevent mid-keystroke gaze switches.
				s.mu.Lock()
				if ev.Value == 1 || ev.Value == 2 {
					s.heldKeys[ev.Code] = true
					s.lastKeyTime = now
				} else if ev.Value == 0 {
					delete(s.heldKeys, ev.Code)
				}
				s.mu.Unlock()

				// Suppress key-up for chord command keys we consumed on key-down.
				if s.suppressedKeys[ev.Code] {
					if ev.Value == 0 {
						delete(s.suppressedKeys, ev.Code)
					}
					continue
				}

				// Handle active Double-RightCtrl chord window: 1..9 switches target, G toggles Gaze.
				s.mu.Lock()
				inChord := s.chordActive
				chordExpired := inChord && now.After(s.chordUntil)
				var releaseTempGrab bool
				if chordExpired {
					s.chordActive = false
					inChord = false
					if s.chordTempGrab && s.activeTarget == "local" {
						s.chordTempGrab = false
						s.grabbed = false
						releaseTempGrab = true
					}
				}
				s.mu.Unlock()
				if releaseTempGrab {
					s.setGrab(false)
				}

				if inChord {
					if ev.Value == 2 {
						continue
					}
					if ev.Value == 1 {
						if ev.Code >= 2 && ev.Code <= 10 { // KEY_1..KEY_9
							s.mu.Lock()
							s.chordPendingSlot = int(ev.Code - 1)
							if s.chordTimer != nil {
								s.chordTimer.Stop()
							}
							s.mu.Unlock()
							continue
						}
						if ev.Code == 34 { // KEY_G
							s.mu.Lock()
							s.chordPendingGaze = true
							if s.chordTimer != nil {
								s.chordTimer.Stop()
							}
							s.mu.Unlock()
							continue
						}
						if ev.Code == 24 { // KEY_O
							s.mu.Lock()
							s.chordPendingOwl = true
							if s.chordTimer != nil {
								s.chordTimer.Stop()
							}
							s.mu.Unlock()
							continue
						}
						// Any other key cancels chord and releases temporary grab if on local.
						s.mu.Lock()
						s.chordActive = false
						s.chordPendingSlot = 0
						s.chordPendingGaze = false
						s.chordPendingOwl = false
						if s.chordTimer != nil {
							s.chordTimer.Stop()
						}
						ungrab := false
						if s.chordTempGrab && s.activeTarget == "local" {
							s.chordTempGrab = false
							s.grabbed = false
							ungrab = true
						}
						s.mu.Unlock()
						if ungrab {
							s.setGrab(false)
						}
					} else if ev.Value == 0 && (s.chordPendingSlot > 0 || s.chordPendingGaze || s.chordPendingOwl) {
						s.mu.Lock()
						slot := s.chordPendingSlot
						doGaze := s.chordPendingGaze
						doOwl := s.chordPendingOwl
						s.chordActive = false
						s.chordPendingSlot = 0
						s.chordPendingGaze = false
						s.chordPendingOwl = false
						wasTemp := s.chordTempGrab
						s.chordTempGrab = false
						curTarget := s.activeTarget
						s.mu.Unlock()

						if doGaze || doOwl {
							if wasTemp && curTarget == "local" {
								s.mu.Lock()
								s.grabbed = false
								s.mu.Unlock()
								s.setGrab(false)
							}
							if doGaze {
								s.broadcastGazeToggle()
							} else {
								s.broadcastOwlToggle()
							}
						} else if slot > 0 {
							if target, ok := s.resolveSlotTarget(slot); ok && target == "local" {
								if wasTemp && curTarget == "local" {
									s.mu.Lock()
									s.grabbed = false
									s.mu.Unlock()
									s.setGrab(false)
								}
							}
							s.switchBySlot(slot)
							// If switchBySlot was a no-op (e.g. target disconnected) and we were local, release temp grab.
							s.mu.Lock()
							stillLocal := s.activeTarget == "local" && s.grabbed
							if stillLocal {
								s.grabbed = false
							}
							s.mu.Unlock()
							if stillLocal {
								s.setGrab(false)
							}
						}
						delete(s.suppressedKeys, ev.Code)
						continue
					}
				}

				// Ctrl+Alt+G toggles Gaze tracking ON/OFF directly.
				if s.gazeHotkey.Feed(ev.Code, ev.Value, now) {
					s.broadcastGazeToggle()
					continue
				}

				// Double-tap Right Ctrl grabs briefly during the 650ms chord window so 1/2/3/G/O never leak to local apps.
				if s.hotkey.Feed(ev.Code, ev.Value, now) {
					s.mu.Lock()
					s.chordActive = true
					s.chordPendingSlot = 0
					s.chordPendingGaze = false
					s.chordPendingOwl = false
					s.chordUntil = now.Add(900 * time.Millisecond)
					needTempGrab := !s.grabbed
					if needTempGrab {
						s.grabbed = true
						s.chordTempGrab = true
					}
					if s.chordTimer != nil {
						s.chordTimer.Stop()
					}
					s.chordTimer = time.AfterFunc(650*time.Millisecond, func() {
						s.mu.Lock()
						active := s.chordActive && s.chordPendingSlot == 0 && !s.chordPendingGaze && !s.chordPendingOwl
						s.chordActive = false
						s.chordTempGrab = false
						s.mu.Unlock()
						if active {
							s.cycleTarget()
							// If cycleTarget stayed local (no clients connected), ensure grab is released.
							s.mu.Lock()
							stillLocal := s.activeTarget == "local" && s.grabbed
							if stillLocal {
								s.grabbed = false
							}
							s.mu.Unlock()
							if stillLocal {
								s.setGrab(false)
							}
						}
					})
					s.mu.Unlock()
					if needTempGrab {
						s.setGrab(true)
					}
					continue
				}
			}
			// Track virtual cursor & mouse edge-switching on local Linux (and Pi) when enabled.
			if ev.Type == evRel && (ev.Code == relX || ev.Code == relY) {
				var dx, dy float64
				if ev.Code == relX {
					dx = float64(ev.Value)
				} else {
					dy = float64(ev.Value)
				}
				if s.checkServerEdgeCrossing(dx, dy) {
					continue
				}
			}

			s.mu.Lock()
			target := s.activeTarget
			var dest *remoteClient
			if target != "local" {
				dest = s.clients[target]
			}
			s.mu.Unlock()

			if dest == nil {
				continue
			}
			if ev.Type == evKey || ev.Type == evRel {
				if err := dest.send(protocol.MsgInput, protocol.EncodeInputEvent(ev)); err != nil {
					log.Printf("send input to %q failed (%v); returning to local", target, err)
					s.switchTarget("local")
				}
			}
		}
	}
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

	// Authenticate within 5 seconds
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	f, err := protocol.ReadFrame(conn)
	if err != nil || f.Type != protocol.MsgAuth {
		_ = protocol.WriteFrame(conn, protocol.MsgAuthErr, []byte("invalid auth"))
		_ = conn.Close()
		log.Printf("rejected client %s: auth failed", remoteAddr)
		return
	}
	token, clientName := protocol.DecodeAuth(f.Payload)
	clientName = normalizeTarget(clientName)
	if clientName == "local" {
		clientName = "mac"
	}
	if token != s.cfg.Token {
		_ = protocol.WriteFrame(conn, protocol.MsgAuthErr, []byte("invalid token"))
		_ = conn.Close()
		log.Printf("rejected client %s (%s): bad token", remoteAddr, clientName)
		return
	}

	// Dedicated low-latency video stream connection (keeps keyboard/mouse TCP socket 100% uncongested!)
	if clientName == "__video__" {
		_ = conn.SetReadDeadline(time.Time{})
		if err := protocol.WriteFrame(conn, protocol.MsgAuthOK, nil); err != nil {
			_ = conn.Close()
			return
		}
		log.Printf("[extend] dedicated TLS video stream connected from %s", remoteAddr)
		defer func() {
			_ = conn.Close()
			log.Printf("[extend] dedicated TLS video stream closed (%s)", remoteAddr)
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

	// Enforce optional server-side IP pinning & auto-match by pinned IP
	s.mu.Lock()
	if entry, ok := s.cfg.Clients[clientName]; ok && entry.IP != "" && entry.IP != remoteIP {
		s.mu.Unlock()
		_ = protocol.WriteFrame(conn, protocol.MsgAuthErr, []byte("ip mismatch"))
		_ = conn.Close()
		log.Printf("rejected client %q from %s: pinned to IP %s", clientName, remoteIP, entry.IP)
		return
	}
	for cfgName, entry := range s.cfg.Clients {
		if entry.IP != "" && entry.IP == remoteIP {
			clientName = normalizeTarget(cfgName)
			break
		}
	}
	s.mu.Unlock()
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

	log.Printf("client authenticated: %q (%s)", clientName, remoteAddr)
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
			log.Printf("active client %q disconnected; releasing input grab", clientName)
			s.setGrab(false)
			s.broadcastActiveTarget("local")
		} else {
			s.broadcastClientList()
		}
		display.CloseViewer()
		_ = conn.Close()
		log.Printf("client disconnected: %q (%s)", clientName, remoteAddr)
	}()

	for {
		frame, err := protocol.ReadFrame(conn)
		if err != nil {
			return
		}
		switch frame.Type {
		case protocol.MsgClipboard:
			if s.cfg.Clipboard && len(frame.Payload) > 0 {
				if err := s.clip.Write(frame.Payload); err != nil {
					log.Printf("clipboard write failed: %v", err)
				} else {
					log.Printf("synced text clipboard from %q (%d bytes)", clientName, len(frame.Payload))
				}
			}
		case protocol.MsgClipboardImg:
			if s.cfg.Clipboard && len(frame.Payload) > 0 {
				if err := s.clip.WritePNG(frame.Payload); err != nil {
					log.Printf("clipboard PNG write failed: %v", err)
				} else {
					log.Printf("synced PNG clipboard from %q (%d bytes)", clientName, len(frame.Payload))
				}
			}
		case protocol.MsgSwitchReq:
			target := protocol.DecodeSwitchTarget(frame.Payload, clientName)
			if s.isTypingBusy() {
				// Never interrupt an active keystroke or mouse press — prevents stuck repeating keys!
				continue
			}
			log.Printf("switch request from %q -> %q", clientName, target)
			s.switchTarget(target)
		case protocol.MsgDeskAction:
			s.handleDeskAction(string(frame.Payload), clientName)
		case protocol.MsgClientConfig:
			s.handleClientConfigUpdate(frame.Payload, clientName)
		case protocol.MsgMonitors:
			var mons []protocol.MonitorRect
			if err := json.Unmarshal(frame.Payload, &mons); err == nil && len(mons) > 0 {
				norm := layout.NormalizeMonitors(mons)
				s.mu.Lock()
				s.clientMonitors[clientName] = norm
				s.mu.Unlock()
				log.Printf("[layout] client %q reported %d monitor(s): %+v", clientName, len(norm), norm)
				s.broadcastLayoutState()
			}
		case protocol.MsgLayoutUpdate:
			s.handleLayoutUpdate(frame.Payload, clientName)
		case protocol.MsgEdgeCross:
			s.handleClientEdgeCross(frame.Payload, clientName)
		case protocol.MsgExtendStart:
			var req protocol.ExtendStartRequest
			if err := json.Unmarshal(frame.Payload, &req); err == nil {
				monX, monY := 0, 0
				s.mu.Lock()
				s.extendedLocalMonitor = req.TargetMonitor
				for _, m := range s.localMonitors {
					if m.Name == req.TargetMonitor {
						monX, monY = m.X, m.Y
						break
					}
				}
				s.mu.Unlock()
				s.wlEdges.SetExcludedMonitor(req.TargetMonitor)
				log.Printf("[extend] starting viewer on Linux for %s -> %s (%dx%d @ %d,%d %dfps)",
					clientName, req.TargetMonitor, req.Width, req.Height, monX, monY, req.FPS)
				display.OpenViewerOnMonitor(
					fmt.Sprintf("OwlKVM — %s Extended Display (%s)", strings.ToUpper(clientName), req.TargetMonitor),
					monX, monY, req.Width, req.Height,
					func() {
						s.mu.Lock()
						s.extendedLocalMonitor = ""
						s.mu.Unlock()
						s.wlEdges.SetExcludedMonitor("")
						log.Printf("[extend] Linux viewer closed; notifying %q to stop virtual display", clientName)
						_ = rc.send(protocol.MsgExtendStop, nil)
					},
				)
			}
		case protocol.MsgExtendStop:
			log.Printf("[extend] stop requested by %q", clientName)
			s.mu.Lock()
			s.extendedLocalMonitor = ""
			s.mu.Unlock()
			s.wlEdges.SetExcludedMonitor("")
			display.CloseViewer()
		case protocol.MsgVideoFrame:
			display.PushVideoFrame(frame.Payload)
		case protocol.MsgPing:
			_ = rc.send(protocol.MsgPong, nil)
		}
	}
}

func (s *Server) Run(ctx context.Context) error {
	s.syncDevices(ctx)
	s.devMu.Lock()
	devCount := len(s.devices)
	s.devMu.Unlock()
	if devCount == 0 {
		log.Printf("warning: no input devices open yet (patterns: %v); watching for hotplug...", s.cfg.Devices)
	}
	defer s.closeDevices()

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
		if err != nil {
			return fmt.Errorf("TLS listen %s: %w", s.cfg.Listen, err)
		}
		log.Printf("TLS 1.3 enabled (fingerprint: %s)", fp)
	} else {
		ln, err = net.Listen("tcp", s.cfg.Listen)
		if err != nil {
			return fmt.Errorf("listen %s: %w", s.cfg.Listen, err)
		}
		log.Printf("WARNING: TLS is disabled (plaintext TCP)")
	}
	defer ln.Close()

	if s.cfg.Discovery {
		if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
			adv, advErr := discovery.Advertise("", tcpAddr.Port, certFP)
			if advErr != nil {
				log.Printf("warning: mDNS advertise failed: %v", advErr)
			} else {
				defer adv.Close()
				log.Printf("mDNS advertising %s on port %d", discovery.ServiceType, tcpAddr.Port)
			}
		}
	}

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	go s.watchDevicesLoop(ctx)
	go s.processEventsLoop(ctx)
	go s.runControlHTTP(ctx)
	go s.wlEdges.Run(ctx, func() []protocol.MonitorRect {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.monitorsForLocked("local")
	})

	log.Printf("lankvm server listening on %s (hotkey: %s)", s.cfg.Listen, s.cfg.Hotkey.Mode)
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
