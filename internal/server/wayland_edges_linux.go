//go:build linux

package server

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"lankvm/internal/protocol"
)

// waylandEdgeDetector creates 1px transparent zwlr_layer_shell_v1 overlay strips along
// the physical outer edges of every Wayland monitor (e.g. Pop!_OS COSMIC DP-1 & HDMI-A-1).
// cosmic-comp delivers pixel-exact wl_pointer.enter/motion/leave events whenever the real
// cursor physically touches an outer monitor edge — eliminating all DPI/acceleration drift.
type waylandEdgeDetector struct {
	mu              sync.Mutex
	connected       bool
	active          bool
	instant         bool    // true when cursor entered a borrowed Extended Display portal
	edge            string  // "left", "right", "top", "bottom"
	localX          float64 // device-local X (normalized across all local monitors)
	localY          float64 // device-local Y
	excludedMonitor string  // monitor currently hosted as a remote Extended Display
	activeRaw       *net.UnixConn
	reloadRequested bool
}

func newWaylandEdgeDetector() *waylandEdgeDetector {
	return &waylandEdgeDetector{}
}

// SetExcludedMonitor excludes a monitor currently being used as a remote Extended Display
// so pixel-exact edge barriers move to the remaining local monitor(s) immediately.
func (w *waylandEdgeDetector) SetExcludedMonitor(name string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.excludedMonitor == name {
		w.mu.Unlock()
		return
	}
	w.excludedMonitor = name
	w.reloadRequested = true
	w.active = false
	w.edge = ""
	raw := w.activeRaw
	w.mu.Unlock()
	if raw != nil {
		_ = raw.Close()
	}
}

func (w *waylandEdgeDetector) Connected() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.connected
}

func (w *waylandEdgeDetector) ActiveEdge() (edge string, x, y float64, instant bool, ok bool) {
	if w == nil {
		return "", 0, 0, false, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.connected || !w.active {
		return "", 0, 0, false, false
	}
	return w.edge, w.localX, w.localY, w.instant, true
}

func (w *waylandEdgeDetector) ClearActive() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.active = false
	w.instant = false
	w.edge = ""
	w.mu.Unlock()
}

func findWaylandSocket() string {
	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		runtimeDir = fmt.Sprintf("/run/user/%d", os.Getuid())
	}
	if disp := os.Getenv("WAYLAND_DISPLAY"); disp != "" {
		p := filepath.Join(runtimeDir, disp)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	matches, _ := filepath.Glob(filepath.Join(runtimeDir, "wayland-*"))
	for _, m := range matches {
		if !strings.HasSuffix(m, ".lock") {
			return m
		}
	}
	return ""
}

func (w *waylandEdgeDetector) Run(ctx context.Context, getMonitors func() []protocol.MonitorRect) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		sock := findWaylandSocket()
		if sock == "" {
			time.Sleep(3 * time.Second)
			continue
		}
		err := w.runOnce(ctx, sock, getMonitors)
		w.mu.Lock()
		w.connected = false
		w.active = false
		w.activeRaw = nil
		reloading := w.reloadRequested
		w.reloadRequested = false
		w.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if reloading {
			continue
		}
		log.Printf("[wayland-edges] disconnected (%v); retrying in 3s...", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

type wlConn struct {
	conn   *net.UnixConn
	nextID uint32
}

func (c *wlConn) allocID() uint32 {
	c.nextID++
	return c.nextID
}

func (c *wlConn) send(objID uint32, opcode uint16, payload []byte) error {
	size := uint32(8 + len(payload))
	buf := make([]byte, size)
	binary.LittleEndian.PutUint32(buf[0:4], objID)
	binary.LittleEndian.PutUint32(buf[4:8], (size<<16)|uint32(opcode))
	copy(buf[8:], payload)
	_, err := c.conn.Write(buf)
	return err
}

func wlPackString(s string) []byte {
	n := len(s) + 1
	padded := (n + 3) &^ 3
	b := make([]byte, 4+padded)
	binary.LittleEndian.PutUint32(b[0:4], uint32(n))
	copy(b[4:], s)
	return b
}

func wlPackU32s(vals ...uint32) []byte {
	b := make([]byte, 4*len(vals))
	for i, v := range vals {
		binary.LittleEndian.PutUint32(b[4*i:4*i+4], v)
	}
	return b
}

func (c *wlConn) bind(registryID, name uint32, iface string, ver uint32) (uint32, error) {
	id := c.allocID()
	var p []byte
	p = append(p, wlPackU32s(name)...)
	p = append(p, wlPackString(iface)...)
	p = append(p, wlPackU32s(ver, id)...)
	return id, c.send(registryID, 0, p)
}

type wlOutputInfo struct {
	globalName uint32
	objID      uint32
	xdgOutID   uint32
	name       string
	x, y       int
	w, h       int
}

type wlEdgeStrip struct {
	surfaceID      uint32
	layerSurfaceID uint32
	viewportID     uint32
	output         *wlOutputInfo
	edge           string // "left", "right", "top", "bottom"
	width          int
	height         int
	instant        bool
}

func (w *waylandEdgeDetector) runOnce(ctx context.Context, sockPath string, getMonitors func() []protocol.MonitorRect) error {
	raw, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		return err
	}
	defer raw.Close()
	w.mu.Lock()
	w.activeRaw = raw
	excludedMon := w.excludedMonitor
	w.mu.Unlock()

	go func() {
		<-ctx.Done()
		_ = raw.Close()
	}()

	wc := &wlConn{conn: raw, nextID: 1}
	registryID := wc.allocID() // 2
	sync1ID := wc.allocID()    // 3
	if err := wc.send(1, 1, wlPackU32s(registryID)); err != nil {
		return err
	}
	if err := wc.send(1, 0, wlPackU32s(sync1ID)); err != nil {
		return err
	}

	var (
		compositorID  uint32
		layerShellID  uint32
		seatID        uint32
		pointerID     uint32
		xdgOutMgrID   uint32
		singlePixID   uint32
		viewporterID  uint32
		transBufID    uint32
		outputs       = make(map[uint32]*wlOutputInfo) // objID -> info
		xdgToOut      = make(map[uint32]*wlOutputInfo) // xdgOutID -> info
		stripsBySurf  = make(map[uint32]*wlEdgeStrip)
		stripsByLayer = make(map[uint32]*wlEdgeStrip)
		sync2ID       uint32
		createdStrips bool
		minOutX       int
		minOutY       int
	)

	createStrips := func() error {
		if createdStrips || compositorID == 0 || layerShellID == 0 || singlePixID == 0 || viewporterID == 0 || len(outputs) == 0 {
			return nil
		}
		createdStrips = true

		// Compute bounding box normalization origin across ALL Wayland outputs so normal
		// outer edges keep their exact saved 2D layout coordinates.
		var allSized []*wlOutputInfo
		first := true
		for _, o := range outputs {
			if o.w <= 0 || o.h <= 0 {
				continue
			}
			allSized = append(allSized, o)
			if first {
				minOutX, minOutY = o.x, o.y
				first = false
			} else {
				if o.x < minOutX {
					minOutX = o.x
				}
				if o.y < minOutY {
					minOutY = o.y
				}
			}
		}
		if len(allSized) == 0 {
			return fmt.Errorf("no sized Wayland outputs")
		}
		var outList []*wlOutputInfo
		var borrowedOut *wlOutputInfo
		for _, o := range allSized {
			if excludedMon != "" && len(allSized) > 1 && o.name == excludedMon {
				borrowedOut = o
				continue
			}
			outList = append(outList, o)
		}
		if len(outList) == 0 {
			outList = allSized
			borrowedOut = nil
		}
		if len(outList) == 0 {
			return fmt.Errorf("no sized Wayland outputs")
		}

		// Create one shared 1x1 transparent buffer (RGBA = 0,0,0,0) via wp_single_pixel_buffer_manager_v1
		transBufID = wc.allocID()
		if err := wc.send(singlePixID, 1, wlPackU32s(transBufID, 0, 0, 0, 0)); err != nil {
			return err
		}

		// Helper: check if another local monitor touches this edge (skip shared internal seams!)
		hasInternalNeighbor := func(o *wlOutputInfo, edge string) bool {
			for _, other := range allSized {
				if other == o {
					continue
				}
				switch edge {
				case "left":
					if other.x+other.w == o.x && other.y < o.y+o.h && other.y+other.h > o.y {
						return true
					}
				case "right":
					if other.x == o.x+o.w && other.y < o.y+o.h && other.y+other.h > o.y {
						return true
					}
				case "top":
					if other.y+other.h == o.y && other.x < o.x+o.w && other.x+other.w > o.x {
						return true
					}
				case "bottom":
					if other.y == o.y+o.h && other.x < o.x+o.w && other.x+other.w > o.x {
						return true
					}
				}
			}
			return false
		}

		const (
			anchorTop    uint32 = 1
			anchorBottom uint32 = 2
			anchorLeft   uint32 = 4
			anchorRight  uint32 = 8
			layerOverlay uint32 = 3
		)

		stripCount := 0
		for _, o := range outList {
			type edgeSpec struct {
				name   string
				anchor uint32
				w, h   int
			}
			specs := []edgeSpec{
				{"left", anchorLeft | anchorTop | anchorBottom, 1, o.h},
				{"right", anchorRight | anchorTop | anchorBottom, 1, o.h},
				{"top", anchorTop | anchorLeft | anchorRight, o.w, 1},
				{"bottom", anchorBottom | anchorLeft | anchorRight, o.w, 1},
			}
			for _, sp := range specs {
				if hasInternalNeighbor(o, sp.name) {
					continue
				}
				surfID := wc.allocID()
				if err := wc.send(compositorID, 0, wlPackU32s(surfID)); err != nil {
					return err
				}
				lsID := wc.allocID()
				var lp []byte
				lp = append(lp, wlPackU32s(lsID, surfID, o.objID, layerOverlay)...)
				lp = append(lp, wlPackString("owlkvm-edge")...)
				if err := wc.send(layerShellID, 0, lp); err != nil {
					return err
				}
				// set_size, set_anchor, set_exclusive_zone(-1), set_keyboard_interactivity(0), commit
				_ = wc.send(lsID, 0, wlPackU32s(uint32(sp.w), uint32(sp.h)))
				_ = wc.send(lsID, 1, wlPackU32s(sp.anchor))
				_ = wc.send(lsID, 2, wlPackU32s(^uint32(0))) // -1 int32
				_ = wc.send(lsID, 4, wlPackU32s(0))
				_ = wc.send(surfID, 6, nil) // initial commit to trigger configure

				vpID := wc.allocID()
				_ = wc.send(viewporterID, 1, wlPackU32s(vpID, surfID))

				st := &wlEdgeStrip{
					surfaceID:      surfID,
					layerSurfaceID: lsID,
					viewportID:     vpID,
					output:         o,
					edge:           sp.name,
					width:          sp.w,
					height:         sp.h,
				}
				stripsBySurf[surfID] = st
				stripsByLayer[lsID] = st
				stripCount++
			}
		}

		// If a local monitor is currently lent out as a remote Extended Display (e.g. DP-1),
		// cover it with a full-screen transparent instant-switch portal overlay: the very
		// millisecond Pop!_OS's cursor crosses 1px from the remaining monitor (e.g. HDMI-A-1)
		// onto the borrowed display, control immediately switches back to the remote host!
		if borrowedOut != nil && len(outList) > 0 {
			ref := outList[0]
			portalEdge := "left"
			if borrowedOut.x >= ref.x+ref.w {
				portalEdge = "right"
			} else if borrowedOut.y+borrowedOut.h <= ref.y {
				portalEdge = "top"
			} else if borrowedOut.y >= ref.y+ref.h {
				portalEdge = "bottom"
			}
			surfID := wc.allocID()
			if err := wc.send(compositorID, 0, wlPackU32s(surfID)); err != nil {
				return err
			}
			lsID := wc.allocID()
			var lp []byte
			lp = append(lp, wlPackU32s(lsID, surfID, borrowedOut.objID, layerOverlay)...)
			lp = append(lp, wlPackString("owlkvm-extend-portal")...)
			if err := wc.send(layerShellID, 0, lp); err != nil {
				return err
			}
			_ = wc.send(lsID, 0, wlPackU32s(uint32(borrowedOut.w), uint32(borrowedOut.h)))
			_ = wc.send(lsID, 1, wlPackU32s(anchorTop|anchorBottom|anchorLeft|anchorRight))
			_ = wc.send(lsID, 2, wlPackU32s(^uint32(0))) // -1 int32
			_ = wc.send(lsID, 4, wlPackU32s(0))
			_ = wc.send(surfID, 6, nil)

			vpID := wc.allocID()
			_ = wc.send(viewporterID, 1, wlPackU32s(vpID, surfID))

			st := &wlEdgeStrip{
				surfaceID:      surfID,
				layerSurfaceID: lsID,
				viewportID:     vpID,
				output:         borrowedOut,
				edge:           portalEdge,
				width:          borrowedOut.w,
				height:         borrowedOut.h,
				instant:        true,
			}
			stripsBySurf[surfID] = st
			stripsByLayer[lsID] = st
			stripCount++
		}

		w.mu.Lock()
		w.connected = true
		w.mu.Unlock()
		log.Printf("[wayland-edges] active on %s with %d pixel-exact edge barrier(s) across %d monitor(s)",
			filepath.Base(sockPath), stripCount, len(outList))
		return nil
	}

	hdr := make([]byte, 8)
	for {
		if _, err := io.ReadFull(raw, hdr); err != nil {
			return err
		}
		objID := binary.LittleEndian.Uint32(hdr[0:4])
		sizeOp := binary.LittleEndian.Uint32(hdr[4:8])
		size := int(sizeOp >> 16)
		op := uint16(sizeOp & 0xffff)
		if size < 8 || size > 65536 {
			return fmt.Errorf("invalid wayland msg size %d", size)
		}
		body := make([]byte, size-8)
		if len(body) > 0 {
			if _, err := io.ReadFull(raw, body); err != nil {
				return err
			}
		}

		// wl_display.error
		if objID == 1 && op == 0 && len(body) >= 12 {
			errObj := binary.LittleEndian.Uint32(body[0:4])
			errCode := binary.LittleEndian.Uint32(body[4:8])
			slen := binary.LittleEndian.Uint32(body[8:12])
			msg := ""
			if int(12+slen) <= len(body) && slen > 0 {
				msg = string(body[12 : 12+slen-1])
			}
			return fmt.Errorf("wayland protocol error obj=%d code=%d: %s", errObj, errCode, msg)
		}

		// wl_registry.global
		if objID == registryID && op == 0 && len(body) >= 12 {
			gName := binary.LittleEndian.Uint32(body[0:4])
			slen := binary.LittleEndian.Uint32(body[4:8])
			if int(8+slen) > len(body) || slen == 0 {
				continue
			}
			iface := string(body[8 : 8+slen-1])
			verOff := 8 + ((int(slen) + 3) &^ 3)
			if verOff+4 > len(body) {
				continue
			}
			gVer := binary.LittleEndian.Uint32(body[verOff : verOff+4])

			switch iface {
			case "wl_compositor":
				v := minU32(gVer, 4)
				compositorID, _ = wc.bind(registryID, gName, iface, v)
			case "zwlr_layer_shell_v1":
				v := minU32(gVer, 4)
				layerShellID, _ = wc.bind(registryID, gName, iface, v)
			case "wl_seat":
				v := minU32(gVer, 5)
				seatID, _ = wc.bind(registryID, gName, iface, v)
			case "zxdg_output_manager_v1":
				v := minU32(gVer, 3)
				xdgOutMgrID, _ = wc.bind(registryID, gName, iface, v)
			case "wp_single_pixel_buffer_manager_v1":
				singlePixID, _ = wc.bind(registryID, gName, iface, 1)
			case "wp_viewporter":
				viewporterID, _ = wc.bind(registryID, gName, iface, 1)
			case "wl_output":
				v := minU32(gVer, 4)
				oid, err := wc.bind(registryID, gName, iface, v)
				if err == nil {
					outputs[oid] = &wlOutputInfo{globalName: gName, objID: oid}
				}
			}
			continue
		}

		// First sync done: request pointer + xdg_output geometry for every output
		if objID == sync1ID && op == 0 {
			if seatID != 0 && pointerID == 0 {
				pointerID = wc.allocID()
				_ = wc.send(seatID, 0, wlPackU32s(pointerID))
			}
			if xdgOutMgrID != 0 {
				for _, o := range outputs {
					xid := wc.allocID()
					o.xdgOutID = xid
					xdgToOut[xid] = o
					_ = wc.send(xdgOutMgrID, 1, wlPackU32s(xid, o.objID))
				}
			}
			sync2ID = wc.allocID()
			_ = wc.send(1, 0, wlPackU32s(sync2ID))
			continue
		}

		// Second sync done: all xdg_output positions/sizes received -> create 1px edge strips!
		if objID == sync2ID && op == 0 {
			if err := createStrips(); err != nil {
				return err
			}
			continue
		}

		// zxdg_output_v1 events: 0=logical_position, 1=logical_size, 3=name
		if out, ok := xdgToOut[objID]; ok {
			switch op {
			case 0:
				if len(body) >= 8 {
					out.x = int(int32(binary.LittleEndian.Uint32(body[0:4])))
					out.y = int(int32(binary.LittleEndian.Uint32(body[4:8])))
				}
			case 1:
				if len(body) >= 8 {
					out.w = int(int32(binary.LittleEndian.Uint32(body[0:4])))
					out.h = int(int32(binary.LittleEndian.Uint32(body[4:8])))
				}
			case 3:
				if len(body) >= 4 {
					slen := binary.LittleEndian.Uint32(body[0:4])
					if slen > 0 && int(4+slen) <= len(body) {
						out.name = string(body[4 : 4+slen-1])
					}
				}
			}
			continue
		}

		// zwlr_layer_surface_v1.configure(serial, width, height) -> ack + attach 1x1 transparent buffer scaled via viewport!
		if st, ok := stripsByLayer[objID]; ok && op == 0 && len(body) >= 12 {
			serial := binary.LittleEndian.Uint32(body[0:4])
			cw := int(binary.LittleEndian.Uint32(body[4:8]))
			ch := int(binary.LittleEndian.Uint32(body[8:12]))
			if cw > 0 {
				st.width = cw
			}
			if ch > 0 {
				st.height = ch
			}
			_ = wc.send(st.layerSurfaceID, 6, wlPackU32s(serial)) // ack_configure
			_ = wc.send(st.viewportID, 2, wlPackU32s(uint32(st.width), uint32(st.height)))
			_ = wc.send(st.surfaceID, 1, wlPackU32s(transBufID, 0, 0)) // attach
			_ = wc.send(st.surfaceID, 9, wlPackU32s(0, 0, uint32(st.width), uint32(st.height)))
			_ = wc.send(st.surfaceID, 6, nil) // commit
			continue
		}

		// wl_pointer events: 0=enter(serial, surface, sx, sy), 1=leave(serial, surface), 2=motion(time, sx, sy)
		if objID == pointerID {
			switch op {
			case 0: // enter
				if len(body) >= 16 {
					surfID := binary.LittleEndian.Uint32(body[4:8])
					sx := float64(int32(binary.LittleEndian.Uint32(body[8:12]))) / 256.0
					sy := float64(int32(binary.LittleEndian.Uint32(body[12:16]))) / 256.0
					if st, ok := stripsBySurf[surfID]; ok {
						lx, ly := stripToLocal(st, sx, sy, minOutX, minOutY)
						w.mu.Lock()
						w.active = true
						w.instant = st.instant
						w.edge = st.edge
						w.localX = lx
						w.localY = ly
						w.mu.Unlock()
					}
				}
			case 1: // leave
				w.mu.Lock()
				w.active = false
				w.instant = false
				w.edge = ""
				w.mu.Unlock()
			case 2: // motion along the 1px edge strip
				if len(body) >= 12 {
					sx := float64(int32(binary.LittleEndian.Uint32(body[4:8]))) / 256.0
					sy := float64(int32(binary.LittleEndian.Uint32(body[8:12]))) / 256.0
					w.mu.Lock()
					if w.active {
						// Update coordinate along the active edge
						if w.edge == "left" || w.edge == "right" {
							for _, st := range stripsBySurf {
								if st.edge == w.edge {
									_, ly := stripToLocal(st, sx, sy, minOutX, minOutY)
									w.localY = ly
									break
								}
							}
						} else {
							for _, st := range stripsBySurf {
								if st.edge == w.edge {
									lx, _ := stripToLocal(st, sx, sy, minOutX, minOutY)
									w.localX = lx
									break
								}
							}
						}
					}
					w.mu.Unlock()
				}
			}
		}
	}
}

func stripToLocal(st *wlEdgeStrip, sx, sy float64, minX, minY int) (float64, float64) {
	ox := float64(st.output.x - minX)
	oy := float64(st.output.y - minY)
	switch st.edge {
	case "left":
		return ox, oy + sy
	case "right":
		return ox + float64(st.output.w-1), oy + sy
	case "top":
		return ox + sx, oy
	case "bottom":
		return ox + sx, oy + float64(st.output.h-1)
	default:
		return ox + sx, oy + sy
	}
}

func minU32(a, b uint32) uint32 {
	if a < b {
		return a
	}
	return b
}
