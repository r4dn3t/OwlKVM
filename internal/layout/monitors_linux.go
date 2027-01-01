//go:build linux

package layout

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"lankvm/internal/protocol"
)

// DetectLocalMonitors discovers all attached physical displays and their 2D geometry on Linux.
func DetectLocalMonitors() []protocol.MonitorRect {
	if mons := detectCosmicRandr(); len(mons) > 0 {
		return NormalizeMonitors(mons)
	}
	if mons := detectXrandr(); len(mons) > 0 {
		return NormalizeMonitors(mons)
	}
	if mons := detectDRM(); len(mons) > 0 {
		return NormalizeMonitors(mons)
	}
	if mons := detectFramebuffer(); len(mons) > 0 {
		return NormalizeMonitors(mons)
	}
	return NormalizeMonitors(nil)
}

func waylandEnv() []string {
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

func detectCosmicRandr() []protocol.MonitorRect {
	path, err := exec.LookPath("cosmic-randr")
	if err != nil {
		return nil
	}
	cmd := exec.Command(path, "list")
	cmd.Env = waylandEnv()
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return ParseCosmicRandr(string(out))
}

var (
	reANSI         = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	reCosmicHeader = regexp.MustCompile(`^(\S+)\s+\(enabled\)`)
	reCosmicPos    = regexp.MustCompile(`Position:\s*(-?\d+)\s*,\s*(-?\d+)`)
	reCosmicPhys   = regexp.MustCompile(`Physical Size:\s*(\d+)\s*x\s*(\d+)\s*mm`)
	reCosmicScale  = regexp.MustCompile(`Scale:\s*(\d+)%`)
	reCosmicMode   = regexp.MustCompile(`(\d+)x(\d+)\s+@\s*([\d.]+)\s*Hz.*\(current\)`)
	reCosmicPrim   = regexp.MustCompile(`Xwayland primary:\s*true`)
)

// ParseCosmicRandr parses `cosmic-randr list` output into MonitorRects.
func ParseCosmicRandr(text string) []protocol.MonitorRect {
	var mons []protocol.MonitorRect
	var cur *protocol.MonitorRect
	scale := 100

	flush := func() {
		if cur != nil && cur.Width > 0 && cur.Height > 0 {
			if scale > 0 && scale != 100 {
				cur.Width = (cur.Width * 100) / scale
				cur.Height = (cur.Height * 100) / scale
			}
			mons = append(mons, *cur)
		}
		cur = nil
		scale = 100
	}

	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimRight(reANSI.ReplaceAllString(rawLine, ""), "\r")
		if len(line) > 0 && line[0] != ' ' && line[0] != '\t' {
			flush()
			if m := reCosmicHeader.FindStringSubmatch(line); m != nil {
				cur = &protocol.MonitorRect{Name: m[1]}
			}
			continue
		}
		if cur == nil {
			continue
		}
		if m := reCosmicPos.FindStringSubmatch(line); m != nil {
			cur.X, _ = strconv.Atoi(m[1])
			cur.Y, _ = strconv.Atoi(m[2])
		} else if m := reCosmicPhys.FindStringSubmatch(line); m != nil {
			cur.PhysWidthMM, _ = strconv.Atoi(m[1])
			cur.PhysHeightMM, _ = strconv.Atoi(m[2])
		} else if m := reCosmicScale.FindStringSubmatch(line); m != nil {
			if v, err := strconv.Atoi(m[1]); err == nil && v > 0 {
				scale = v
			}
		} else if m := reCosmicMode.FindStringSubmatch(line); m != nil {
			cur.Width, _ = strconv.Atoi(m[1])
			cur.Height, _ = strconv.Atoi(m[2])
			cur.RefreshHz, _ = strconv.ParseFloat(m[3], 64)
		} else if reCosmicPrim.MatchString(line) {
			cur.Primary = true
		}
	}
	flush()
	return mons
}

var reXrandr = regexp.MustCompile(`^(\S+)\s+connected\s+(primary\s+)?(\d+)x(\d+)\+(-?\d+)\+(-?\d+)`)

func detectXrandr() []protocol.MonitorRect {
	path, err := exec.LookPath("xrandr")
	if err != nil {
		return nil
	}
	cmd := exec.Command(path, "--query")
	if os.Getenv("DISPLAY") == "" {
		cmd.Env = append(os.Environ(), "DISPLAY=:0")
	}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var mons []protocol.MonitorRect
	for _, line := range strings.Split(string(out), "\n") {
		if m := reXrandr.FindStringSubmatch(line); m != nil {
			w, _ := strconv.Atoi(m[3])
			h, _ := strconv.Atoi(m[4])
			x, _ := strconv.Atoi(m[5])
			y, _ := strconv.Atoi(m[6])
			mons = append(mons, protocol.MonitorRect{
				Name:    m[1],
				X:       x,
				Y:       y,
				Width:   w,
				Height:  h,
				Primary: strings.TrimSpace(m[2]) == "primary",
			})
		}
	}
	return mons
}

func detectDRM() []protocol.MonitorRect {
	matches, _ := filepath.Glob("/sys/class/drm/card*-*/status")
	var mons []protocol.MonitorRect
	curX := 0
	for _, stPath := range matches {
		b, err := os.ReadFile(stPath)
		if err != nil || strings.TrimSpace(string(b)) != "connected" {
			continue
		}
		dir := filepath.Dir(stPath)
		mb, err := os.ReadFile(filepath.Join(dir, "modes"))
		if err != nil {
			continue
		}
		first := strings.TrimSpace(strings.SplitN(string(mb), "\n", 2)[0])
		parts := strings.Split(first, "x")
		if len(parts) != 2 {
			continue
		}
		w, _ := strconv.Atoi(parts[0])
		h, _ := strconv.Atoi(parts[1])
		if w <= 0 || h <= 0 {
			continue
		}
		name := filepath.Base(dir)
		if idx := strings.Index(name, "-"); idx >= 0 {
			name = name[idx+1:]
		}
		mons = append(mons, protocol.MonitorRect{
			Name:    name,
			X:       curX,
			Y:       0,
			Width:   w,
			Height:  h,
			Primary: len(mons) == 0,
		})
		curX += w
	}
	return mons
}

func detectFramebuffer() []protocol.MonitorRect {
	b, err := os.ReadFile("/sys/class/graphics/fb0/virtual_size")
	if err != nil {
		return nil
	}
	parts := strings.Split(strings.TrimSpace(string(b)), ",")
	if len(parts) != 2 {
		return nil
	}
	w, _ := strconv.Atoi(parts[0])
	h, _ := strconv.Atoi(parts[1])
	if w <= 0 || h <= 0 {
		return nil
	}
	return []protocol.MonitorRect{{
		Name:    "fb0",
		X:       0,
		Y:       0,
		Width:   w,
		Height:  h,
		Primary: true,
	}}
}
