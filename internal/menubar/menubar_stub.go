//go:build !darwin

package menubar

type Handlers struct {
	OnToggleGaze    func()
	OnToggleEdge    func()
	OnToggleOwl     func()
	OnCalibrate     func()
	OnOwnerSettings func()
	OnClients       func()
	OnLayout        func()
	OnQuit          func()
	ConfigPath      string
	BinaryPath      string
}

func IsLaunchAtLoginEnabled() bool { return false }
func Run(h Handlers)               {}
func Update(barTitle, statusLine string, gazeOn, edgeOn, owlOn bool) {
}
func OpenWebView(url, title string) {}
func Quit()                         {}
