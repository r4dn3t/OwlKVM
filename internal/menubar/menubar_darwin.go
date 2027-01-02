//go:build darwin

package menubar

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework Foundation -framework WebKit
#include "menubar_darwin.h"
#include <stdlib.h>

extern void goMenubarActionCallback(int action_id);
extern void goMenubarExtendCallback(char *device, char *monitor);
extern void goMenubarProfileCallback(char *profile_id);
static void c_menubar_run_bridge(void) {
    menubar_run(goMenubarActionCallback, goMenubarExtendCallback, goMenubarProfileCallback);
}
*/
import "C"

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"unsafe"

	"lankvm/internal/config"
	"lankvm/internal/protocol"
)

type Handlers struct {
	OnToggleKVM     func()
	OnToggleGaze    func()
	OnToggleEdge    func()
	OnToggleOwl     func()
	OnCalibrate     func()
	OnOwnerSettings func()
	OnClients       func()
	OnLayout        func()
	OnProfiles      func()
	OnSwitchProfile func(profileID string)
	OnExtendDisplay func(device, monitor string)
	OnStopExtend    func()
	OnQuit          func()
	ConfigPath      string
	BinaryPath      string
}

var (
	mu       sync.Mutex
	handlers Handlers
)

func launchAgentPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", "com.owlkvm.app.plist")
}

func IsLaunchAtLoginEnabled() bool {
	_, err := os.Stat(launchAgentPath())
	return err == nil
}

func ToggleLaunchAtLogin(binaryPath, configPath string) bool {
	plistPath := launchAgentPath()
	if IsLaunchAtLoginEnabled() {
		_ = os.Remove(plistPath)
		return false
	}
	_ = os.MkdirAll(filepath.Dir(plistPath), 0755)
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.owlkvm.app</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>menubar</string>
    <string>-config</string>
    <string>%s</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
</dict>
</plist>
`, binaryPath, configPath)
	_ = os.WriteFile(plistPath, []byte(plist), 0644)
	return true
}

//export goMenubarProfileCallback
func goMenubarProfileCallback(profileID *C.char) {
	mu.Lock()
	h := handlers
	mu.Unlock()
	if h.OnSwitchProfile != nil {
		id := C.GoString(profileID)
		go h.OnSwitchProfile(id)
	}
}

//export goMenubarExtendCallback
func goMenubarExtendCallback(device *C.char, monitor *C.char) {
	mu.Lock()
	h := handlers
	mu.Unlock()
	if h.OnExtendDisplay != nil {
		d := C.GoString(device)
		m := C.GoString(monitor)
		go h.OnExtendDisplay(d, m)
	}
}

//export goMenubarActionCallback
func goMenubarActionCallback(actionID C.int) {
	mu.Lock()
	h := handlers
	mu.Unlock()

	switch int(actionID) {
	case C.MB_ACTION_TOGGLE_GAZE:
		if h.OnToggleGaze != nil {
			go h.OnToggleGaze()
		}
	case C.MB_ACTION_TOGGLE_EDGE:
		if h.OnToggleEdge != nil {
			go h.OnToggleEdge()
		}
	case C.MB_ACTION_TOGGLE_OWL:
		if h.OnToggleOwl != nil {
			go h.OnToggleOwl()
		}
	case C.MB_ACTION_CALIBRATE:
		if h.OnCalibrate != nil {
			go h.OnCalibrate()
		}
	case C.MB_ACTION_OWNER_SETTINGS:
		if h.OnOwnerSettings != nil {
			go h.OnOwnerSettings()
		}
	case C.MB_ACTION_CLIENTS:
		if h.OnClients != nil {
			go h.OnClients()
		}
	case C.MB_ACTION_LAYOUT:
		if h.OnLayout != nil {
			go h.OnLayout()
		}
	case C.MB_ACTION_PROFILES:
		if h.OnProfiles != nil {
			go h.OnProfiles()
		}
	case C.MB_ACTION_TOGGLE_KVM:
		if h.OnToggleKVM != nil {
			go h.OnToggleKVM()
		}
	case C.MB_ACTION_STOP_EXTEND:
		if h.OnStopExtend != nil {
			go h.OnStopExtend()
		}
	case C.MB_ACTION_OPEN_CONFIG:
		go func() { _ = exec.Command("open", h.ConfigPath).Run() }()
	case C.MB_ACTION_OPEN_A11Y:
		go func() {
			_ = exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility").Run()
		}()
	case C.MB_ACTION_OPEN_CAM:
		go func() {
			_ = exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Camera").Run()
		}()
	case C.MB_ACTION_TOGGLE_LOGIN:
		go func() {
			ToggleLaunchAtLogin(h.BinaryPath, h.ConfigPath)
		}()
	case C.MB_ACTION_QUIT:
		if h.OnQuit != nil {
			go h.OnQuit()
		}
		Quit()
	}
}

// Run starts the macOS AppKit menu bar loop on the calling OS thread (must be main thread!).
func Run(h Handlers) {
	runtime.LockOSThread()
	mu.Lock()
	handlers = h
	mu.Unlock()
	C.c_menubar_run_bridge()
}

// Update refreshes the menu bar title, status line, Gaze/Edge/OwlWatch checkmarks, and Launch at Login.
func Update(barTitle, statusLine string, gazeOn, edgeOn, owlOn bool) {
	cTitle := C.CString(barTitle)
	cStatus := C.CString(statusLine)
	defer C.free(unsafe.Pointer(cTitle))
	defer C.free(unsafe.Pointer(cStatus))
	C.menubar_update(cTitle, cStatus, C.bool(gazeOn), C.bool(edgeOn), C.bool(owlOn), C.bool(IsLaunchAtLoginEnabled()))
}

// SetKVMEnabled toggles visibility of live-KVM menu items vs OwlWatch-only Standby mode.
func SetKVMEnabled(enabled bool) {
	C.menubar_set_kvm_enabled(C.bool(enabled))
}

// SetExtending shows or hides the "Stop Extending Display" menu bar button.
func SetExtending(active bool, label string) {
	cLbl := C.CString(label)
	defer C.free(unsafe.Pointer(cLbl))
	C.menubar_set_extending(C.bool(active), cLbl)
}

// UpdateExtendTargets refreshes the "Extend Display To -> Device -> Monitor" submenu.
func UpdateExtendTargets(devices []protocol.DeviceLayoutNode) {
	b, err := json.Marshal(devices)
	if err != nil {
		return
	}
	cStr := C.CString(string(b))
	defer C.free(unsafe.Pointer(cStr))
	C.menubar_update_extend_targets(cStr)
}

// UpdateProfiles refreshes the "Switch Profile ->" submenu in the macOS menu bar.
func UpdateProfiles(st config.ProfileStore) {
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	cStr := C.CString(string(b))
	defer C.free(unsafe.Pointer(cStr))
	C.menubar_update_profiles(cStr)
}

func OpenWebView(url, title string) {
	cURL := C.CString(url)
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cURL))
	defer C.free(unsafe.Pointer(cTitle))
	C.menubar_open_webview(cURL, cTitle)
}

func Quit() {
	C.menubar_quit()
}
