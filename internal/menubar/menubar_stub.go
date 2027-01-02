//go:build !darwin

package menubar

import (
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

func IsLaunchAtLoginEnabled() bool { return false }
func Run(h Handlers)               {}
func Update(barTitle, statusLine string, gazeOn, edgeOn, owlOn bool) {
}
func SetKVMEnabled(enabled bool)                              {}
func SetExtending(active bool, label string)                  {}
func UpdateExtendTargets(devices []protocol.DeviceLayoutNode) {}
func UpdateProfiles(st config.ProfileStore)                   {}
func OpenWebView(url, title string)                           {}
func Quit()                                                   {}
