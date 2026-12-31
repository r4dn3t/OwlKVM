//go:build !linux

package layout

import "lankvm/internal/protocol"

func DetectLocalMonitors() []protocol.MonitorRect {
	return NormalizeMonitors(nil)
}
