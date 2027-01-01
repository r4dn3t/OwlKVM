//go:build linux

package tray

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"

	"lankvm/internal/protocol"
)

const (
	sniPath   = dbus.ObjectPath("/StatusNotifierItem")
	menuPath  = dbus.ObjectPath("/MenuBar")
	sniIface  = "org.kde.StatusNotifierItem"
	menuIface = "com.canonical.dbusmenu"
)

type apiStatus struct {
	ActiveTarget string                  `json:"active_target"`
	EdgeEnabled  bool                    `json:"edge_enabled"`
	Clients      []protocol.ClientStatus `json:"clients"`
	Layout       protocol.LayoutState    `json:"layout"`
}

type iconPixmap struct {
	Width  int32
	Height int32
	Data   []byte // network byte order ARGB32
}

type menuItem struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

type actionFunc func()

type App struct {
	controlURL string
	httpClient *http.Client
	conn       *dbus.Conn
	props      *prop.Properties
	cancel     context.CancelFunc

	mu       sync.Mutex
	revision uint32
	status   apiStatus
	connected bool
	actions  map[int32]actionFunc
	rootMenu menuItem
	lastSig  string
	lastDir  int
}

func Run(ctx context.Context, controlAddr string) error {
	if controlAddr == "" {
		controlAddr = "127.0.0.1:24801"
	}
	if !strings.HasPrefix(controlAddr, "http://") && !strings.HasPrefix(controlAddr, "https://") {
		controlAddr = "http://" + controlAddr
	}

	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return fmt.Errorf("connect session D-Bus: %w", err)
	}
	defer conn.Close()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	app := &App{
		controlURL: strings.TrimRight(controlAddr, "/"),
		httpClient: &http.Client{Timeout: 1500 * time.Millisecond},
		conn:       conn,
		cancel:     cancel,
		revision:   1,
		actions:    make(map[int32]actionFunc),
	}
	app.rebuildMenuLocked()

	busName := fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid())
	reply, err := conn.RequestName(busName, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		return fmt.Errorf("request D-Bus name %s failed: %v", busName, err)
	}

	// Export StatusNotifierItem methods & properties
	if err := conn.Export(&sniObject{app: app}, sniPath, sniIface); err != nil {
		return err
	}
	sniPropsSpec := map[string]map[string]*prop.Prop{
		sniIface: {
			"Category":   {Value: "ApplicationStatus", Writable: false, Emit: prop.EmitTrue},
			"Id":         {Value: "owlkvm", Writable: false, Emit: prop.EmitTrue},
			"Title":      {Value: "OwlKVM", Writable: false, Emit: prop.EmitTrue},
			"Status":     {Value: "Active", Writable: false, Emit: prop.EmitTrue},
			"WindowId":   {Value: uint32(0), Writable: false, Emit: prop.EmitTrue},
			"IconName":   {Value: "", Writable: false, Emit: prop.EmitTrue},
			"IconPixmap": {Value: []iconPixmap{renderOwlPixmap(0)}, Writable: false, Emit: prop.EmitTrue},
			"ItemIsMenu": {Value: true, Writable: false, Emit: prop.EmitTrue},
			"Menu":       {Value: menuPath, Writable: false, Emit: prop.EmitTrue},
			"ToolTip": {
				Value: []any{"", []iconPixmap{}, "OwlKVM", "Connecting to OwlKVM server..."},
				Writable: false, Emit: prop.EmitTrue,
			},
		},
	}
	props, err := prop.Export(conn, sniPath, sniPropsSpec)
	if err != nil {
		return err
	}
	app.props = props

	// Export com.canonical.dbusmenu
	if err := conn.Export(&dbusMenuObject{app: app}, menuPath, menuIface); err != nil {
		return err
	}
	menuPropsSpec := map[string]map[string]*prop.Prop{
		menuIface: {
			"Version":       {Value: uint32(3), Writable: false, Emit: prop.EmitFalse},
			"TextDirection": {Value: "ltr", Writable: false, Emit: prop.EmitFalse},
			"Status":        {Value: "normal", Writable: false, Emit: prop.EmitFalse},
			"IconThemePath": {Value: []string{}, Writable: false, Emit: prop.EmitFalse},
		},
	}
	if _, err := prop.Export(conn, menuPath, menuPropsSpec); err != nil {
		return err
	}

	// Introspection for both objects
	_ = conn.Export(introspect.NewIntrospectable(&introspect.Node{
		Name: string(sniPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{Name: sniIface, Methods: introspect.Methods(&sniObject{app: app})},
		},
	}), sniPath, "org.freedesktop.DBus.Introspectable")

	_ = conn.Export(introspect.NewIntrospectable(&introspect.Node{
		Name: string(menuPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{Name: menuIface, Methods: introspect.Methods(&dbusMenuObject{app: app})},
		},
	}), menuPath, "org.freedesktop.DBus.Introspectable")

	// Register with COSMIC / KDE StatusNotifierWatcher
	watcher := conn.Object("org.kde.StatusNotifierWatcher", "/StatusNotifierWatcher")
	if err := watcher.Call("org.kde.StatusNotifierWatcher.RegisterStatusNotifierItem", 0, busName).Err; err != nil {
		log.Printf("[tray] warning: StatusNotifierWatcher registration failed (%v); retrying in background", err)
	} else {
		log.Printf("[tray] OwlKVM tray registered in desktop panel (%s)", busName)
	}

	// Poll local OwlKVM server status and refresh menu + Owl eye direction
	go app.pollLoop(runCtx, busName)

	<-runCtx.Done()
	return nil
}

func (a *App) pollLoop(ctx context.Context, busName string) {
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	a.refreshOnce()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.refreshOnce()
		}
	}
}

func (a *App) refreshOnce() {
	resp, err := a.httpClient.Get(a.controlURL + "/api/status")
	if err != nil {
		a.mu.Lock()
		changed := a.connected
		a.connected = false
		if changed {
			a.rebuildMenuLocked()
		}
		rev := a.revision
		a.mu.Unlock()
		if changed {
			_ = a.conn.Emit(menuPath, menuIface+".LayoutUpdated", rev, int32(0))
		}
		return
	}
	defer resp.Body.Close()
	var st apiStatus
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return
	}
	sigBytes, _ := json.Marshal(st)
	sig := string(sigBytes)

	a.mu.Lock()
	changed := !a.connected || sig != a.lastSig
	a.connected = true
	a.status = st
	a.lastSig = sig
	eyeDir := 0
	if st.ActiveTarget == "mac" {
		eyeDir = -1
	} else if st.ActiveTarget == "pi" {
		eyeDir = 1
	}
	iconChanged := eyeDir != a.lastDir
	a.lastDir = eyeDir
	if changed {
		a.rebuildMenuLocked()
	}
	rev := a.revision
	a.mu.Unlock()

	if iconChanged && a.props != nil {
		a.props.SetMust(sniIface, "IconPixmap", []iconPixmap{renderOwlPixmap(eyeDir)})
		_ = a.conn.Emit(sniPath, sniIface+".NewIcon")
	}
	if changed {
		if a.props != nil {
			lbl := strings.ToUpper(st.ActiveTarget)
			if st.ActiveTarget == "local" {
				lbl = "LINUX"
			}
			a.props.SetMust(sniIface, "ToolTip", []any{"", []iconPixmap{}, "OwlKVM", "Active: " + lbl})
			_ = a.conn.Emit(sniPath, sniIface+".NewToolTip")
		}
		_ = a.conn.Emit(menuPath, menuIface+".LayoutUpdated", rev, int32(0))
	}
}

func (a *App) postJSON(path string, body any) {
	var r bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&r).Encode(body)
	}
	resp, err := a.httpClient.Post(a.controlURL+path, "application/json", &r)
	if err == nil {
		_ = resp.Body.Close()
	}
	go a.refreshOnce()
}

func openURL(u string) {
	_ = exec.Command("xdg-open", u).Start()
}

func notifyDesktop(title, msg string) {
	_ = exec.Command("notify-send", "-a", "OwlKVM", title, msg).Start()
}

func (a *App) rebuildMenuLocked() {
	a.revision++
	a.actions = make(map[int32]actionFunc)
	nextID := int32(1)
	alloc := func() int32 {
		id := nextID
		nextID++
		return id
	}
	sep := func() dbus.Variant {
		return dbus.MakeVariant(menuItem{
			ID: alloc(),
			Props: map[string]dbus.Variant{
				"type": dbus.MakeVariant("separator"),
			},
		})
	}
	item := func(label string, enabled bool, fn actionFunc) dbus.Variant {
		id := alloc()
		if fn != nil {
			a.actions[id] = fn
		}
		return dbus.MakeVariant(menuItem{
			ID: id,
			Props: map[string]dbus.Variant{
				"label":   dbus.MakeVariant(label),
				"enabled": dbus.MakeVariant(enabled),
			},
		})
	}
	checkItem := func(label string, checked bool, fn actionFunc) dbus.Variant {
		id := alloc()
		if fn != nil {
			a.actions[id] = fn
		}
		state := int32(0)
		if checked {
			state = 1
		}
		return dbus.MakeVariant(menuItem{
			ID: id,
			Props: map[string]dbus.Variant{
				"label":        dbus.MakeVariant(label),
				"toggle-type":  dbus.MakeVariant("checkmark"),
				"toggle-state": dbus.MakeVariant(state),
				"enabled":      dbus.MakeVariant(true),
			},
		})
	}

	var top []dbus.Variant
	if !a.connected {
		top = append(top, item("OwlKVM — Server Offline", false, nil))
	} else {
		activeLbl := strings.ToUpper(a.status.ActiveTarget)
		if a.status.ActiveTarget == "local" {
			activeLbl = "LINUX"
		}
		top = append(top, item("OwlKVM — Active: "+activeLbl, false, nil))
	}
	top = append(top, sep())

	// Quick toggles
	edgeLbl := "Mouse Edge-Switching: OFF"
	if a.status.EdgeEnabled {
		edgeLbl = "Mouse Edge-Switching: ON"
	}
	top = append(top, checkItem(edgeLbl, a.status.EdgeEnabled, func() {
		a.postJSON("/api/toggle-edge", nil)
	}))
	top = append(top, item("Toggle Gaze Tracking (Mac)", a.connected, func() {
		a.postJSON("/api/toggle-gaze", nil)
	}))
	top = append(top, item("Toggle OwlWatch (Auto-Lock)", a.connected, func() {
		a.postJSON("/api/toggle-owl", nil)
	}))

	top = append(top, sep())

	// Switch To submenu
	var switchKids []dbus.Variant
	for _, c := range a.status.Clients {
		name := c.Name
		lbl := strings.ToUpper(name)
		if name == "local" {
			lbl = "LINUX (This PC)"
		}
		if !c.Online {
			lbl += " (offline)"
		}
		switchKids = append(switchKids, checkItem(lbl, c.Active, func() {
			a.postJSON("/api/switch", map[string]string{"target": name})
		}))
	}
	if len(switchKids) > 0 {
		top = append(top, dbus.MakeVariant(menuItem{
			ID: alloc(),
			Props: map[string]dbus.Variant{
				"label":            dbus.MakeVariant("Switch Control To"),
				"children-display": dbus.MakeVariant("submenu"),
			},
			Children: switchKids,
		}))
	}

	// Extend Display To -> <Device> -> <Monitor> submenu!
	var extendDevKids []dbus.Variant
	for _, d := range a.status.Layout.Devices {
		if d.IsLocal || d.Name == "local" {
			continue
		}
		devName := d.Name
		devLabel := strings.ToUpper(devName)
		if !d.Online {
			devLabel += " (offline)"
		}
		var monKids []dbus.Variant
		for _, m := range d.Monitors {
			monName := m.Name
			if monName == "" {
				monName = "Display"
			}
			monLabel := fmt.Sprintf("%s (%dx%d)", monName, m.Width, m.Height)
			monKids = append(monKids, item(monLabel, d.Online, func() {
				a.postJSON("/api/extend", map[string]string{"device": devName, "monitor": monName})
				notifyDesktop("OwlKVM Extend Display", fmt.Sprintf("Selected %s → %s (%dx%d)\nStreaming engine arrives in Milestone 2!", strings.ToUpper(devName), monName, m.Width, m.Height))
			}))
		}
		if len(monKids) == 0 {
			monKids = append(monKids, item("No monitors detected", false, nil))
		}
		extendDevKids = append(extendDevKids, dbus.MakeVariant(menuItem{
			ID: alloc(),
			Props: map[string]dbus.Variant{
				"label":            dbus.MakeVariant(devLabel),
				"enabled":          dbus.MakeVariant(d.Online),
				"children-display": dbus.MakeVariant("submenu"),
			},
			Children: monKids,
		}))
	}
	if len(extendDevKids) == 0 {
		extendDevKids = append(extendDevKids, item("No remote devices connected", false, nil))
	}
	top = append(top, dbus.MakeVariant(menuItem{
		ID: alloc(),
		Props: map[string]dbus.Variant{
			"label":            dbus.MakeVariant("Extend Display To"),
			"children-display": dbus.MakeVariant("submenu"),
		},
		Children: extendDevKids,
	}))

	top = append(top, sep())
	top = append(top, item("Desk Layout & Edges...", a.connected, func() {
		openURL(a.controlURL + "/layout")
	}))
	top = append(top, item("Clients & Shortcuts...", a.connected, func() {
		openURL(a.controlURL + "/clients")
	}))
	top = append(top, sep())
	top = append(top, item("Quit OwlKVM Tray", true, func() {
		a.cancel()
	}))

	a.rootMenu = menuItem{
		ID: 0,
		Props: map[string]dbus.Variant{
			"children-display": dbus.MakeVariant("submenu"),
		},
		Children: top,
	}
}

// --- org.kde.StatusNotifierItem methods ---

type sniObject struct{ app *App }

func (s *sniObject) Activate(x, y int32) *dbus.Error {
	openURL(s.app.controlURL + "/layout")
	return nil
}
func (s *sniObject) SecondaryActivate(x, y int32) *dbus.Error { return nil }
func (s *sniObject) ContextMenu(x, y int32) *dbus.Error       { return nil }
func (s *sniObject) Scroll(delta int32, orientation string) *dbus.Error {
	return nil
}

// --- com.canonical.dbusmenu methods ---

type dbusMenuObject struct{ app *App }

func (m *dbusMenuObject) GetLayout(parentID int32, recursionDepth int32, propertyNames []string) (uint32, menuItem, *dbus.Error) {
	m.app.mu.Lock()
	defer m.app.mu.Unlock()
	if parentID == 0 {
		return m.app.revision, m.app.rootMenu, nil
	}
	if found, ok := findMenuItem(m.app.rootMenu, parentID); ok {
		return m.app.revision, found, nil
	}
	return m.app.revision, m.app.rootMenu, nil
}

func findMenuItem(cur menuItem, id int32) (menuItem, bool) {
	if cur.ID == id {
		return cur, true
	}
	for _, ch := range cur.Children {
		if sub, ok := ch.Value().(menuItem); ok {
			if found, ok2 := findMenuItem(sub, id); ok2 {
				return found, true
			}
		}
	}
	return menuItem{}, false
}

func (m *dbusMenuObject) GetGroupProperties(ids []int32, propertyNames []string) ([]struct {
	ID    int32
	Props map[string]dbus.Variant
}, *dbus.Error) {
	m.app.mu.Lock()
	defer m.app.mu.Unlock()
	var out []struct {
		ID    int32
		Props map[string]dbus.Variant
	}
	for _, id := range ids {
		if found, ok := findMenuItem(m.app.rootMenu, id); ok {
			out = append(out, struct {
				ID    int32
				Props map[string]dbus.Variant
			}{ID: id, Props: found.Props})
		}
	}
	return out, nil
}

func (m *dbusMenuObject) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	m.app.mu.Lock()
	defer m.app.mu.Unlock()
	if found, ok := findMenuItem(m.app.rootMenu, id); ok {
		if v, exists := found.Props[name]; exists {
			return v, nil
		}
	}
	return dbus.MakeVariant(""), nil
}

func (m *dbusMenuObject) Event(id int32, eventID string, data dbus.Variant, timestamp uint32) *dbus.Error {
	if eventID == "clicked" {
		m.app.mu.Lock()
		fn := m.app.actions[id]
		m.app.mu.Unlock()
		if fn != nil {
			go fn()
		}
	}
	return nil
}

func (m *dbusMenuObject) EventGroup(events []struct {
	ID        int32
	EventID   string
	Data      dbus.Variant
	Timestamp uint32
}) ([]int32, *dbus.Error) {
	for _, ev := range events {
		_ = m.Event(ev.ID, ev.EventID, ev.Data, ev.Timestamp)
	}
	return nil, nil
}

func (m *dbusMenuObject) AboutToShow(id int32) (bool, *dbus.Error) {
	go m.app.refreshOnce()
	return false, nil
}

func (m *dbusMenuObject) AboutToShowGroup(ids []int32) ([]int32, []int32, *dbus.Error) {
	go m.app.refreshOnce()
	return nil, nil, nil
}

// renderOwlPixmap draws a crisp 24x24 ARGB32 Owl silhouette whose cyan pupils look left/center/right.
func renderOwlPixmap(eyeDir int) iconPixmap {
	const W, H = 24, 24
	buf := make([]byte, W*H*4)
	setPx := func(x, y int, a, r, g, b byte) {
		if x < 0 || x >= W || y < 0 || y >= H {
			return
		}
		off := (y*W + x) * 4
		buf[off] = a
		buf[off+1] = r
		buf[off+2] = g
		buf[off+3] = b
	}
	drawCircle := func(cx, cy, rad float64, fill bool, a, r, g, b byte) {
		for y := 0; y < H; y++ {
			for x := 0; x < W; x++ {
				d := math.Hypot(float64(x)-cx, float64(y)-cy)
				if fill && d <= rad {
					setPx(x, y, a, r, g, b)
				} else if !fill && math.Abs(d-rad) <= 0.85 {
					setPx(x, y, a, r, g, b)
				}
			}
		}
	}

	// Dark slate Owl head body + subtle cyan outline
	drawCircle(11.5, 13.0, 9.2, true, 235, 15, 23, 42)
	drawCircle(11.5, 13.0, 9.2, false, 255, 226, 232, 240)

	// Ear tufts
	for i := 0; i < 4; i++ {
		setPx(4+i, 4+i, 255, 226, 232, 240)
		setPx(5+i, 4+i, 255, 226, 232, 240)
		setPx(19-i, 4+i, 255, 226, 232, 240)
		setPx(18-i, 4+i, 255, 226, 232, 240)
	}

	// Two bright eye rings
	drawCircle(8.0, 12.0, 3.1, false, 255, 226, 232, 240)
	drawCircle(15.0, 12.0, 3.1, false, 255, 226, 232, 240)

	// Glowing cyan pupils shifting with active screen direction
	dx := 0.0
	if eyeDir < 0 {
		dx = -1.1
	} else if eyeDir > 0 {
		dx = 1.1
	}
	drawCircle(8.0+dx, 12.0, 1.3, true, 255, 56, 189, 248)
	drawCircle(15.0+dx, 12.0, 1.3, true, 255, 56, 189, 248)

	// Small amber beak
	setPx(11, 16, 255, 251, 191, 36)
	setPx(12, 16, 255, 251, 191, 36)
	setPx(11, 17, 255, 251, 191, 36)
	setPx(12, 17, 255, 251, 191, 36)

	return iconPixmap{Width: W, Height: H, Data: buf}
}
