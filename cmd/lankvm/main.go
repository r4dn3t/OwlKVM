package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"lankvm/internal/client"
	"lankvm/internal/config"
	"lankvm/internal/discovery"
	"lankvm/internal/gaze"
	"lankvm/internal/gazeui"
	"lankvm/internal/instance"
	"lankvm/internal/menubar"
	"lankvm/internal/protocol"
	"lankvm/internal/server"
	"lankvm/internal/tlsutil"
	"lankvm/internal/tray"
)

func init() {
	// macOS AppKit ([NSApplication run]) must execute on OS Thread 0 (main thread).
	runtime.LockOSThread()
}

func usage() {
	fmt.Fprintf(os.Stderr, `lankvm - lightweight LAN keyboard/mouse/clipboard bridge (Linux -> macOS)

Usage:
  lankvm server -config <path/to/server.yaml>
  lankvm client -config <path/to/client.yaml>
  lankvm menubar [-config ~/.config/lankvm/client.yaml]
  lankvm discover [-timeout 3s]
  lankvm pair -config <path/to/client.yaml>
  lankvm calibrate-gaze -config <path/to/client.yaml> [-targets mac,local,pi]
  lankvm test-gaze -config <path/to/client.yaml>
  lankvm list-devices [-pattern /dev/input/by-id/*-event-*]
`)
}

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)

	// When double-clicked as LanKVM.app on macOS, launch directly into menubar mode.
	cmd := ""
	if len(os.Args) < 2 {
		if runtime.GOOS == "darwin" && strings.Contains(os.Args[0], ".app/Contents/MacOS/") {
			cmd = "menubar"
		} else {
			usage()
			os.Exit(2)
		}
	} else {
		cmd = os.Args[1]
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	switch cmd {
	case "server":
		fs := flag.NewFlagSet("server", flag.ExitOnError)
		cfgPath := fs.String("config", "/etc/lankvm/server.yaml", "path to server YAML config")
		_ = fs.Parse(os.Args[2:])

		cfg, err := config.LoadServerConfig(*cfgPath)
		if err != nil {
			log.Fatalf("config error: %v", err)
		}
		lock, err := instance.Acquire("server")
		if err != nil {
			log.Fatalf("lankvm server: %v", err)
		}
		defer lock.Release()
		srv, err := server.New(cfg, *cfgPath)
		if err != nil {
			log.Fatalf("server init error: %v", err)
		}
		if err := srv.Run(ctx); err != nil {
			log.Fatalf("server error: %v", err)
		}

	case "client":
		fs := flag.NewFlagSet("client", flag.ExitOnError)
		cfgPath := fs.String("config", "client.yaml", "path to client YAML config")
		_ = fs.Parse(os.Args[2:])

		cfg, err := config.LoadClientConfig(*cfgPath)
		if err != nil {
			log.Fatalf("config error: %v", err)
		}
		lock, err := instance.Acquire("client")
		if err != nil {
			log.Fatalf("lankvm client: %v", err)
		}
		defer lock.Release()
		cli, err := client.New(cfg, *cfgPath)
		if err != nil {
			log.Fatalf("client init error: %v", err)
		}
		if err := cli.Run(ctx); err != nil {
			log.Fatalf("client error: %v", err)
		}

	case "tray":
		fs := flag.NewFlagSet("tray", flag.ExitOnError)
		controlAddr := fs.String("control", "127.0.0.1:24801", "local OwlKVM server control API address")
		_ = fs.Parse(os.Args[2:])
		lock, err := instance.Acquire("tray")
		if err != nil {
			log.Fatalf("owlkvm tray: %v", err)
		}
		defer lock.Release()
		if err := tray.Run(ctx, *controlAddr); err != nil {
			log.Fatalf("tray error: %v", err)
		}

	case "menubar":
		home, _ := os.UserHomeDir()
		defaultCfg := filepath.Join(home, ".config", "lankvm", "client.yaml")
		fs := flag.NewFlagSet("menubar", flag.ExitOnError)
		cfgPath := fs.String("config", defaultCfg, "path to client YAML config")
		if len(os.Args) >= 2 && os.Args[1] == "menubar" {
			_ = fs.Parse(os.Args[2:])
		}

		cfg, err := config.LoadClientConfig(*cfgPath)
		if err != nil {
			log.Fatalf("config error: %v", err)
		}
		lock, err := instance.Acquire("client")
		if err != nil {
			log.Fatalf("lankvm client: %v", err)
		}
		defer lock.Release()

		cli, err := client.New(cfg, *cfgPath)
		if err != nil {
			log.Fatalf("client init error: %v", err)
		}

		cliCtx, cliCancel := context.WithCancel(ctx)
		cli.SetStatusHandler(func(connected bool, serverAddr, activeTarget string, gazeOn, edgeOn, owlOn bool) {
			a11yOK := client.IsAccessibilityTrusted()
			if !connected {
				menubar.Update(" …", "Status: Reconnecting...", gazeOn, edgeOn, owlOn)
				return
			}
			label := strings.ToUpper(activeTarget[:1]) + activeTarget[1:]
			if activeTarget == "local" {
				label = "Linux"
			}
			if !a11yOK {
				menubar.Update(" ⚠️ A11y", "Grant Accessibility for LanKVM in System Settings!", gazeOn, edgeOn, owlOn)
				return
			}
			menubar.Update(" "+label, fmt.Sprintf("Connected: %s | Active: %s", serverAddr, label), gazeOn, edgeOn, owlOn)
			// Refresh the "Extend Display To -> Device -> Monitor" submenu from live layout state
			var remoteDevs []protocol.DeviceLayoutNode
			for _, d := range cli.GetLayout().Devices {
				if d.Name != cfg.Name && !(cfg.Name == "" && d.Name == "mac") {
					remoteDevs = append(remoteDevs, d)
				}
			}
			menubar.UpdateExtendTargets(remoteDevs)
			if !cli.IsExtending() {
				menubar.SetExtending(false, "")
			}
		})

		hudSrv := gazeui.NewServer(*cfgPath, cli.GetGazeConfig, cli.UpdateGazeConfig, cli.PauseGaze, cli.GetPresenceConfig, cli.UpdatePresenceConfig, cli.GetClients, cli.UpdateClientConfig, cli.GetLayout, cli.UpdateLayout)

		go func() {
			if err := cli.Run(cliCtx); err != nil {
				log.Printf("client exited: %v", err)
			}
		}()

		exePath, _ := os.Executable()
		menubar.Run(menubar.Handlers{
			OnToggleGaze: func() { cli.ToggleGaze() },
			OnToggleEdge: func() { cli.ToggleEdgeSwitching() },
			OnToggleOwl:  func() { cli.ToggleOwlWatch() },
			OnCalibrate: func() {
				url, err := hudSrv.EnsureStarted()
				if err != nil {
					log.Printf("gazeui start error: %v", err)
					return
				}
				menubar.OpenWebView(url, "LanKVM — Neural Gaze Studio")
			},
			OnOwnerSettings: func() {
				url, err := hudSrv.EnsureStarted()
				if err != nil {
					log.Printf("gazeui error: %v", err)
					return
				}
				menubar.OpenWebView(url+"/owner", "LanKVM — OwlWatch (Owner Identity)")
			},
			OnClients: func() {
				url, err := hudSrv.EnsureStarted()
				if err != nil {
					log.Printf("gazeui error: %v", err)
					return
				}
				menubar.OpenWebView(url+"/clients", "LanKVM — Clients & Shortcuts")
			},
			OnLayout: func() {
				url, err := hudSrv.EnsureStarted()
				if err != nil {
					log.Printf("gazeui error: %v", err)
					return
				}
				menubar.OpenWebView(url+"/layout", "LanKVM — 2D Desk Layout & Edges")
			},
			OnExtendDisplay: func(device, monitor string) {
				if err := cli.StartExtendDisplay(device, monitor); err != nil {
					log.Printf("[extend] start failed: %v", err)
					menubar.SetExtending(false, "")
					msg := fmt.Sprintf("display notification %q with title \"OwlKVM Extend Display\"", err.Error())
					_ = exec.Command("osascript", "-e", msg).Start()
					return
				}
				devLbl := strings.ToUpper(device)
				if device == "local" {
					devLbl = "LINUX"
				}
				menubar.SetExtending(true, fmt.Sprintf("⏹ Stop Extending Display (%s · %s)", devLbl, monitor))
			},
			OnStopExtend: func() {
				cli.StopExtendDisplay()
				menubar.SetExtending(false, "")
			},
			OnQuit:     func() { cliCancel() },
			ConfigPath: *cfgPath,
			BinaryPath: exePath,
		})
		cliCancel()

	case "discover":
		fs := flag.NewFlagSet("discover", flag.ExitOnError)
		timeout := fs.Duration("timeout", 3*time.Second, "mDNS discovery timeout")
		_ = fs.Parse(os.Args[2:])

		fmt.Printf("Searching LAN for %s servers (%s)...\n", discovery.ServiceType, *timeout)
		servers, err := discovery.Discover(ctx, *timeout, "")
		if err != nil {
			log.Fatalf("discover error: %v", err)
		}
		if len(servers) == 0 {
			fmt.Println("No lankvm servers found on the local network.")
			os.Exit(1)
		}
		for _, s := range servers {
			fmt.Printf("  %-20s %-22s host=%s fp=%s\n", s.Name, s.Addr, s.Host, s.Fingerprint)
		}

	case "pair":
		fs := flag.NewFlagSet("pair", flag.ExitOnError)
		cfgPath := fs.String("config", "client.yaml", "path to client YAML config")
		yes := fs.Bool("yes", false, "skip interactive confirmation prompt")
		_ = fs.Parse(os.Args[2:])

		cfg, err := config.LoadClientConfig(*cfgPath)
		if err != nil {
			log.Fatalf("config error: %v", err)
		}
		target := cfg.Server
		if target == "" || strings.EqualFold(target, "auto") {
			fmt.Println("Discovering lankvm server on LAN via mDNS...")
			found, err := discovery.ResolveAuto(ctx, 4*time.Second, "")
			if err != nil {
				log.Fatalf("auto-discovery failed: %v", err)
			}
			target = found.Addr
			fmt.Printf("Found server %q at %s\n", found.Name, target)
		}
		fmt.Printf("Connecting to %s over TLS 1.3...\n", target)
		fp, err := tlsutil.FetchServerFingerprint(target, 5*time.Second)
		if err != nil {
			log.Fatalf("failed to fetch server TLS fingerprint: %v", err)
		}
		fmt.Printf("Server TLS fingerprint:\n  %s\n", fp)
		if !*yes {
			fmt.Print("Verify this matches the server log. Pin and trust this server? [y/N]: ")
			ans, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			ans = strings.ToLower(strings.TrimSpace(ans))
			if ans != "y" && ans != "yes" {
				fmt.Println("Aborted.")
				os.Exit(1)
			}
		}
		cfg.TLS.Enabled = true
		cfg.TLS.ServerFingerprint = fp
		cfg.TLS.TrustOnFirstUse = false
		if err := config.SaveClientConfig(*cfgPath, cfg); err != nil {
			log.Fatalf("failed to save config: %v", err)
		}
		fmt.Printf("Pinned server fingerprint in %s (TLS 1.3 enabled).\n", *cfgPath)

	case "calibrate-gaze":
		fs := flag.NewFlagSet("calibrate-gaze", flag.ExitOnError)
		cfgPath := fs.String("config", "client.yaml", "path to client YAML config")
		targetsFlag := fs.String("targets", "mac,local", "comma-separated screen targets to calibrate (e.g. mac,local,pi)")
		_ = fs.Parse(os.Args[2:])

		var targets []string
		for _, t := range strings.Split(*targetsFlag, ",") {
			t = strings.TrimSpace(t)
			if t != "" {
				targets = append(targets, t)
			}
		}
		if err := gaze.RunCalibration(*cfgPath, targets); err != nil {
			log.Fatalf("calibration error: %v", err)
		}

	case "test-gaze":
		fs := flag.NewFlagSet("test-gaze", flag.ExitOnError)
		cfgPath := fs.String("config", "client.yaml", "path to client YAML config")
		_ = fs.Parse(os.Args[2:])

		if err := gaze.RunLiveMeter(ctx, *cfgPath); err != nil {
			log.Fatalf("test-gaze error: %v", err)
		}

	case "list-devices":
		fs := flag.NewFlagSet("list-devices", flag.ExitOnError)
		pat := fs.String("pattern", "/dev/input/by-id/*-event-*", "glob pattern for input devices")
		_ = fs.Parse(os.Args[2:])

		devs, err := server.DiscoverDevices([]string{*pat})
		if err != nil {
			log.Fatalf("discover error: %v", err)
		}
		for _, d := range devs {
			fmt.Println(d)
		}

	default:
		usage()
		os.Exit(2)
	}
}
