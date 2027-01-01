//go:build linux

package display

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

var (
	viewerMu   sync.Mutex
	viewerCmd  *exec.Cmd
	viewerPipe io.WriteCloser
)

func waylandSessionEnv() []string {
	env := os.Environ()
	uid := os.Getuid()
	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		runtimeDir = fmt.Sprintf("/run/user/%d", uid)
		env = append(env, "XDG_RUNTIME_DIR="+runtimeDir)
	}
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		matches, _ := filepath.Glob(filepath.Join(runtimeDir, "wayland-*"))
		for _, m := range matches {
			if !strings.HasSuffix(m, ".lock") {
				env = append(env, "WAYLAND_DISPLAY="+filepath.Base(m))
				break
			}
		}
	}
	return env
}

// StartVirtualHost is currently supported on macOS (CGVirtualDisplay).
func StartVirtualHost(width, height, physWMM, physHMM, fps int, frameHandler func([]byte)) error {
	return fmt.Errorf("virtual display host on Linux requires PipeWire/vkms (supported natively from macOS host right now)")
}

func StopVirtualHost() {}

// OpenViewer launches a hardware-accelerated GStreamer NVDEC (RTX) / fallback H.264 viewer on Pop!_OS Wayland.
func OpenViewer(title string, width, height int, onClose func()) {
	CloseViewer()

	gstPath, err := exec.LookPath("gst-launch-1.0")
	if err != nil {
		log.Printf("[display] gst-launch-1.0 not found; cannot open Linux viewer")
		return
	}

	// Prefer NVIDIA RTX NVDEC hardware decoder (`nvh264dec max-display-delay=0 ! cudadownload`)
	// + multi-threaded zero-dither `videoconvert` (COSMIC waylandsink negotiates BGRx/RGBA) + `waylandsink`.
	var args []string
	decoder := "decodebin"
	if out, err := exec.Command("gst-inspect-1.0", "nvh264dec").CombinedOutput(); err == nil && len(out) > 0 {
		decoder = "nvh264dec"
		args = []string{
			"fdsrc", "blocksize=65536", "do-timestamp=true", "!",
			"h264parse", "config-interval=-1", "!",
			"nvh264dec", "max-display-delay=0", "!",
			"cudadownload", "!",
			"videoconvert", "n-threads=6", "dither=none", "!",
			"waylandsink", "fullscreen=true", "sync=false",
		}
	} else {
		args = []string{
			"fdsrc", "blocksize=65536", "do-timestamp=true", "!",
			"h264parse", "config-interval=-1", "!",
			"decodebin", "!",
			"videoconvert", "n-threads=6", "dither=none", "!",
			"waylandsink", "fullscreen=true", "sync=false",
		}
	}

	cmd := exec.Command(gstPath, args...)
	cmd.Env = waylandSessionEnv()
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		log.Printf("[display] viewer pipe error: %v", err)
		return
	}
	if err := cmd.Start(); err != nil {
		log.Printf("[display] failed to start GStreamer viewer: %v", err)
		return
	}

	viewerMu.Lock()
	viewerCmd = cmd
	viewerPipe = stdin
	viewerMu.Unlock()

	log.Printf("[display] opened Linux hardware viewer (%s, %dx%d) for %q", decoder, width, height, title)
	go func() {
		_ = cmd.Wait()
		viewerMu.Lock()
		if viewerCmd == cmd {
			viewerCmd = nil
			viewerPipe = nil
		}
		viewerMu.Unlock()
		if onClose != nil {
			onClose()
		}
	}()
}

// PushVideoFrame feeds an H.264 Annex-B frame into the running GStreamer hardware viewer.
func PushVideoFrame(data []byte) {
	viewerMu.Lock()
	p := viewerPipe
	viewerMu.Unlock()
	if p == nil || len(data) == 0 {
		return
	}
	_, _ = p.Write(data)
}

// CloseViewer cleanly terminates the Linux GStreamer viewer window.
func CloseViewer() {
	viewerMu.Lock()
	cmd := viewerCmd
	p := viewerPipe
	viewerCmd = nil
	viewerPipe = nil
	viewerMu.Unlock()
	if p != nil {
		_ = p.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
