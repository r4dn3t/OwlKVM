//go:build !darwin && !linux

package display

import "fmt"

func StartVirtualHost(width, height, physWMM, physHMM, fps int, frameHandler func([]byte)) error {
	return fmt.Errorf("extended display not supported on this OS")
}
func StopVirtualHost()                                           {}
func OpenViewer(title string, width, height int, onClose func())                         {}
func OpenViewerOnMonitor(title string, monX, monY, width, height int, onClose func()) {}
func PushVideoFrame(data []byte)                                 {}
func CloseViewer()                                               {}
