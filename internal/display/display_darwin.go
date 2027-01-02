//go:build darwin

package display

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework AVFoundation -framework CoreGraphics -framework CoreMedia -framework CoreVideo -framework IOKit -framework IOSurface -framework ScreenCaptureKit -framework VideoToolbox -framework QuartzCore
#include "display_darwin.h"
#include <stdlib.h>

extern void goDisplayFrameCallback(uint8_t *data, int len);
extern void goDisplayViewerClosedCallback(void);

static int c_display_host_start_bridge(int w, int h, int pw, int ph, int fps) {
    return display_host_start(w, h, pw, ph, fps, goDisplayFrameCallback);
}
static void c_display_viewer_open_bridge(const char *title, int w, int h) {
    display_viewer_open(title, w, h, goDisplayViewerClosedCallback);
}
*/
import "C"

import (
	"fmt"
	"sync"
	"unsafe"
)

var (
	mu            sync.Mutex
	onFrame       func([]byte)
	onViewerClose func()
)

//export goDisplayFrameCallback
func goDisplayFrameCallback(data *C.uint8_t, length C.int) {
	mu.Lock()
	cb := onFrame
	mu.Unlock()
	if cb == nil || data == nil || length <= 0 {
		return
	}
	b := C.GoBytes(unsafe.Pointer(data), length)
	cb(b)
}

//export goDisplayViewerClosedCallback
func goDisplayViewerClosedCallback() {
	mu.Lock()
	cb := onViewerClose
	mu.Unlock()
	if cb != nil {
		go cb()
	}
}

// StartVirtualHost creates a native macOS CGVirtualDisplay with exact physical geometry & HiDPI modes.
func StartVirtualHost(width, height, physWMM, physHMM, fps int, frameHandler func([]byte)) error {
	mu.Lock()
	onFrame = frameHandler
	mu.Unlock()
	rc := int(C.c_display_host_start_bridge(C.int(width), C.int(height), C.int(physWMM), C.int(physHMM), C.int(fps)))
	if rc != 0 {
		mu.Lock()
		onFrame = nil
		mu.Unlock()
		return fmt.Errorf("macOS virtual display start failed (code %d) — ensure Screen Recording permission is granted in System Settings", rc)
	}
	return nil
}

// StopVirtualHost tears down the macOS CGVirtualDisplay and VideoToolbox encoder.
func StopVirtualHost() {
	mu.Lock()
	onFrame = nil
	mu.Unlock()
	C.display_host_stop()
}

// OpenViewer opens a hardware-decoded macOS AVSampleBufferDisplayLayer window.
func OpenViewer(title string, width, height int, onClose func()) {
	OpenViewerOnMonitor(title, 0, 0, width, height, onClose)
}

// OpenViewerOnMonitor opens the macOS hardware viewer window.
func OpenViewerOnMonitor(title string, monX, monY, width, height int, onClose func()) {
	_, _ = monX, monY
	mu.Lock()
	onViewerClose = onClose
	mu.Unlock()
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	C.c_display_viewer_open_bridge(cTitle, C.int(width), C.int(height))
}

// PushVideoFrame pushes an H.264 Annex-B frame into the macOS viewer.
func PushVideoFrame(data []byte) {
	if len(data) == 0 {
		return
	}
	C.display_viewer_push((*C.uint8_t)(unsafe.Pointer(&data[0])), C.int(len(data)))
}

// CloseViewer closes the macOS video viewer window.
func CloseViewer() {
	mu.Lock()
	onViewerClose = nil
	mu.Unlock()
	C.display_viewer_close()
}
