//go:build linux

package clipboard

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	KindEmpty = 0
	KindText  = 1
	KindPNG   = 2
)

// LinuxClipboard supports Wayland (wl-copy/wl-paste) with automatic fallback
// to X11 (xclip or xsel), dropping privileges to TargetUser if running as root.
type LinuxClipboard struct {
	TargetUser string
}

type sessionEnv struct {
	uid            uint32
	gid            uint32
	dropPrivs      bool
	runtimeDir     string
	waylandDisplay string
	x11Display     string
	homeDir        string
}

func (c *LinuxClipboard) detectSession() (sessionEnv, error) {
	se := sessionEnv{
		uid: uint32(os.Getuid()),
		gid: uint32(os.Getgid()),
	}

	if se.uid == 0 && c.TargetUser != "" {
		u, err := user.Lookup(c.TargetUser)
		if err != nil {
			return se, fmt.Errorf("lookup clipboard user %q: %w", c.TargetUser, err)
		}
		uInt, err := strconv.ParseUint(u.Uid, 10, 32)
		if err != nil {
			return se, err
		}
		gInt, err := strconv.ParseUint(u.Gid, 10, 32)
		if err != nil {
			return se, err
		}
		se.uid = uint32(uInt)
		se.gid = uint32(gInt)
		se.homeDir = u.HomeDir
		se.dropPrivs = true
	} else {
		se.homeDir, _ = os.UserHomeDir()
	}

	se.runtimeDir = fmt.Sprintf("/run/user/%d", se.uid)

	// Detect Wayland socket
	se.waylandDisplay = os.Getenv("WAYLAND_DISPLAY")
	if se.waylandDisplay == "" {
		matches, _ := filepath.Glob(filepath.Join(se.runtimeDir, "wayland-*"))
		for _, m := range matches {
			base := filepath.Base(m)
			if strings.HasSuffix(base, ".lock") {
				continue
			}
			se.waylandDisplay = base
			break
		}
	}

	// Detect X11 display fallback
	se.x11Display = os.Getenv("DISPLAY")
	if se.x11Display == "" {
		matches, _ := filepath.Glob("/tmp/.X11-unix/X*")
		if len(matches) > 0 {
			num := strings.TrimPrefix(filepath.Base(matches[0]), "X")
			se.x11Display = ":" + num
		}
	}

	return se, nil
}

func (c *LinuxClipboard) buildCmd(ctx context.Context, se sessionEnv, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	if se.dropPrivs {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Credential: &syscall.Credential{
				Uid: se.uid,
				Gid: se.gid,
			},
		}
	}
	env := append([]string{}, os.Environ()...)
	env = append(env, "XDG_RUNTIME_DIR="+se.runtimeDir)
	if se.waylandDisplay != "" {
		env = append(env, "WAYLAND_DISPLAY="+se.waylandDisplay)
	}
	if se.x11Display != "" {
		env = append(env, "DISPLAY="+se.x11Display)
		if se.homeDir != "" {
			xauth := filepath.Join(se.homeDir, ".Xauthority")
			if _, err := os.Stat(xauth); err == nil {
				env = append(env, "XAUTHORITY="+xauth)
			}
		}
	}
	cmd.Env = env
	return cmd
}

// ReadItem reads either a PNG image (KindPNG) or UTF-8 text (KindText).
func (c *LinuxClipboard) ReadItem() (int, []byte, error) {
	se, err := c.detectSession()
	if err != nil {
		return KindEmpty, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// 1. Wayland: check if image/png is offered first
	if se.waylandDisplay != "" {
		if _, err := exec.LookPath("wl-paste"); err == nil {
			if typesOut, err := c.buildCmd(ctx, se, "wl-paste", "--list-types").Output(); err == nil {
				if strings.Contains(string(typesOut), "image/png") {
					if img, err := c.buildCmd(ctx, se, "wl-paste", "--type", "image/png").Output(); err == nil && len(img) > 0 {
						return KindPNG, img, nil
					}
				}
			}
		}
	}

	// 2. X11: check if image/png target is offered
	if se.x11Display != "" {
		if _, err := exec.LookPath("xclip"); err == nil {
			if targetsOut, err := c.buildCmd(ctx, se, "xclip", "-selection", "clipboard", "-t", "TARGETS", "-o").Output(); err == nil {
				if strings.Contains(string(targetsOut), "image/png") {
					if img, err := c.buildCmd(ctx, se, "xclip", "-selection", "clipboard", "-t", "image/png", "-o").Output(); err == nil && len(img) > 0 {
						return KindPNG, img, nil
					}
				}
			}
		}
	}

	// 3. Fallback to UTF-8 text
	data, err := c.Read()
	if err != nil || len(data) == 0 {
		return KindEmpty, nil, err
	}
	return KindText, data, nil
}

func (c *LinuxClipboard) WritePNG(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	se, err := c.detectSession()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if se.waylandDisplay != "" {
		if _, err := exec.LookPath("wl-copy"); err == nil {
			cmd := c.buildCmd(ctx, se, "wl-copy", "--type", "image/png")
			cmd.Stdin = bytes.NewReader(data)
			if err := cmd.Run(); err == nil {
				return nil
			}
		}
	}
	if se.x11Display != "" {
		if _, err := exec.LookPath("xclip"); err == nil {
			cmd := c.buildCmd(ctx, se, "xclip", "-selection", "clipboard", "-t", "image/png", "-i")
			cmd.Stdin = bytes.NewReader(data)
			if err := cmd.Run(); err == nil {
				return nil
			}
		}
	}
	return fmt.Errorf("no PNG clipboard tool succeeded (install wl-clipboard or xclip)")
}

func (c *LinuxClipboard) Read() ([]byte, error) {
	se, err := c.detectSession()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// 1. Wayland (wl-paste)
	if se.waylandDisplay != "" {
		if _, err := exec.LookPath("wl-paste"); err == nil {
			out, err := c.buildCmd(ctx, se, "wl-paste", "--no-newline", "--type", "text/plain").Output()
			if err == nil {
				return out, nil
			}
			out, err = c.buildCmd(ctx, se, "wl-paste", "--no-newline").Output()
			if err == nil {
				return out, nil
			}
		}
	}

	// 2. X11 fallback (xclip, then xsel)
	if se.x11Display != "" {
		if _, err := exec.LookPath("xclip"); err == nil {
			if out, err := c.buildCmd(ctx, se, "xclip", "-selection", "clipboard", "-o").Output(); err == nil {
				return out, nil
			}
		}
		if _, err := exec.LookPath("xsel"); err == nil {
			if out, err := c.buildCmd(ctx, se, "xsel", "--clipboard", "--output").Output(); err == nil {
				return out, nil
			}
		}
	}

	return nil, fmt.Errorf("no clipboard tool succeeded (install wl-clipboard for Wayland or xclip/xsel for X11)")
}

func (c *LinuxClipboard) Write(data []byte) error {
	se, err := c.detectSession()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// 1. Wayland (wl-copy)
	if se.waylandDisplay != "" {
		if _, err := exec.LookPath("wl-copy"); err == nil {
			cmd := c.buildCmd(ctx, se, "wl-copy", "--type", "text/plain;charset=utf-8")
			cmd.Stdin = bytes.NewReader(data)
			if err := cmd.Run(); err == nil {
				return nil
			}
		}
	}

	// 2. X11 fallback (xclip, then xsel)
	if se.x11Display != "" {
		if _, err := exec.LookPath("xclip"); err == nil {
			cmd := c.buildCmd(ctx, se, "xclip", "-selection", "clipboard", "-i")
			cmd.Stdin = bytes.NewReader(data)
			if err := cmd.Run(); err == nil {
				return nil
			}
		}
		if _, err := exec.LookPath("xsel"); err == nil {
			cmd := c.buildCmd(ctx, se, "xsel", "--clipboard", "--input")
			cmd.Stdin = bytes.NewReader(data)
			if err := cmd.Run(); err == nil {
				return nil
			}
		}
	}

	return fmt.Errorf("no clipboard tool succeeded (install wl-clipboard for Wayland or xclip/xsel for X11)")
}
