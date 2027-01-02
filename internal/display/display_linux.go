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
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		busPath := filepath.Join(runtimeDir, "bus")
		if _, err := os.Stat(busPath); err == nil {
			env = append(env, "DBUS_SESSION_BUS_ADDRESS=unix:path="+busPath)
		}
	}
	return env
}

// StartVirtualHost is currently supported on macOS (CGVirtualDisplay).
func StartVirtualHost(width, height, physWMM, physHMM, fps int, frameHandler func([]byte)) error {
	return fmt.Errorf("virtual display host on Linux requires PipeWire/vkms (supported natively from macOS host right now)")
}

func StopVirtualHost() {}

const gtkMonitorViewerScript = `
import os, sys, signal
import gi
gi.require_version("Gtk", "3.0")
gi.require_version("Gdk", "3.0")
gi.require_version("Gst", "1.0")
from gi.repository import Gtk, Gdk, Gst, GLib, Gio

Gst.init(None)

# Prevent screen blanking / idle sleep on COSMIC, GNOME, KDE while Extended Display is active.
inhibit_bus = None
inhibit_cookie = None
try:
    inhibit_bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)
    res = inhibit_bus.call_sync(
        "org.freedesktop.ScreenSaver",
        "/org/freedesktop/ScreenSaver",
        "org.freedesktop.ScreenSaver",
        "Inhibit",
        GLib.Variant("(ss)", ("OwlKVM", "Extended Display Active")),
        GLib.VariantType("(u)"),
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    )
    inhibit_cookie = res.unpack()[0]
except Exception as e:
    sys.stderr.write(f"[owlkvm-viewer] idle inhibit warning: {e}\n")
    sys.stderr.flush()

title = sys.argv[1]
target_x = int(sys.argv[2])
target_y = int(sys.argv[3])
target_w = int(sys.argv[4])
target_h = int(sys.argv[5])
pipeline_desc = sys.argv[6]

pipe = Gst.parse_launch(pipeline_desc)
sink = pipe.get_by_name("vsink")
widget = sink.props.widget

win = Gtk.Window(title=title)
win.set_decorated(False)
css = Gtk.CssProvider()
css.load_from_data(b"window { background-color: #000000; }")
win.get_style_context().add_provider(css, Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)
win.add(widget)

# Find the exact monitor matching (target_x, target_y, target_w, target_h)
display = Gdk.Display.get_default()
screen = win.get_screen()
best_idx = -1
best_dist = 10**12
if display:
    n = display.get_n_monitors()
    for i in range(n):
        m = display.get_monitor(i)
        g = m.get_geometry()
        if g.x == target_x and g.y == target_y:
            best_idx = i
            break
        dist = abs(g.x - target_x) + abs(g.y - target_y) + abs(g.width - target_w) + abs(g.height - target_h)
        if dist < best_dist:
            best_dist = dist
            best_idx = i

def on_quit(*_):
    try:
        pipe.set_state(Gst.State.NULL)
    except Exception:
        pass
    if inhibit_bus is not None and inhibit_cookie is not None:
        try:
            inhibit_bus.call_sync(
                "org.freedesktop.ScreenSaver",
                "/org/freedesktop/ScreenSaver",
                "org.freedesktop.ScreenSaver",
                "UnInhibit",
                GLib.Variant("(u)", (inhibit_cookie,)),
                None,
                Gio.DBusCallFlags.NONE,
                1000,
                None,
            )
        except Exception:
            pass
    Gtk.main_quit()

win.connect("destroy", on_quit)
signal.signal(signal.SIGTERM, lambda *_: GLib.idle_add(on_quit))
signal.signal(signal.SIGINT, lambda *_: GLib.idle_add(on_quit))

bus = pipe.get_bus()
bus.add_signal_watch()
def on_bus_msg(_bus, msg):
    if msg.type in (Gst.MessageType.EOS, Gst.MessageType.ERROR):
        if msg.type == Gst.MessageType.ERROR:
            err, dbg = msg.parse_error()
            sys.stderr.write(f"[owlkvm-viewer] GStreamer error: {err} ({dbg})\n")
            sys.stderr.flush()
        on_quit()
bus.connect("message", on_bus_msg)

win.show_all()
if best_idx >= 0 and screen is not None:
    win.fullscreen_on_monitor(screen, best_idx)
else:
    win.fullscreen()

pipe.set_state(Gst.State.PLAYING)
Gtk.main()
`

// OpenViewer launches a hardware-accelerated viewer on the default monitor.
func OpenViewer(title string, width, height int, onClose func()) {
	OpenViewerOnMonitor(title, 0, 0, width, height, onClose)
}

// OpenViewerOnMonitor launches a GPU-accelerated GStreamer NVDEC + OpenGL viewer pinned
// deterministically to the exact Wayland monitor at (monX, monY, width, height).
func OpenViewerOnMonitor(title string, monX, monY, width, height int, onClose func()) {
	CloseViewer()

	hasNVDEC := false
	if out, err := exec.Command("gst-inspect-1.0", "nvh264dec").CombinedOutput(); err == nil && len(out) > 0 {
		hasNVDEC = true
	}
	hasGtkSink := false
	if out, err := exec.Command("gst-inspect-1.0", "gtksink").CombinedOutput(); err == nil && len(out) > 0 {
		hasGtkSink = true
	}

	var cmd *exec.Cmd
	decoder := "decodebin"

	if pyPath, err := exec.LookPath("python3"); err == nil && hasGtkSink {
		var pipeDesc string
		if hasNVDEC {
			decoder = "nvh264dec+gtksink"
			pipeDesc = "fdsrc blocksize=65536 do-timestamp=true ! h264parse config-interval=-1 ! nvh264dec max-display-delay=0 ! cudadownload ! videoconvert n-threads=6 dither=none ! gtksink name=vsink sync=false"
		} else {
			decoder = "decodebin+gtksink"
			pipeDesc = "fdsrc blocksize=65536 do-timestamp=true ! h264parse config-interval=-1 ! decodebin ! videoconvert n-threads=6 dither=none ! gtksink name=vsink sync=false"
		}
		cmd = exec.Command(
			pyPath, "-c", gtkMonitorViewerScript,
			title,
			fmt.Sprintf("%d", monX),
			fmt.Sprintf("%d", monY),
			fmt.Sprintf("%d", width),
			fmt.Sprintf("%d", height),
			pipeDesc,
		)
	} else {
		gstPath, err := exec.LookPath("gst-launch-1.0")
		if err != nil {
			log.Printf("[display] gst-launch-1.0 not found; cannot open Linux viewer")
			return
		}
		var args []string
		if hasNVDEC {
			decoder = "nvh264dec+waylandsink"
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
		cmd = exec.Command(gstPath, args...)
	}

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

	log.Printf("[display] opened Linux hardware viewer (%s, %dx%d @ %d,%d) for %q", decoder, width, height, monX, monY, title)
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
