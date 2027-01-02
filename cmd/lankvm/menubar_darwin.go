//go:build darwin

package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"lankvm/internal/client"
	"lankvm/internal/config"
	"lankvm/internal/gaze"
	"lankvm/internal/gazeui"
	"lankvm/internal/instance"
	"lankvm/internal/menubar"
	"lankvm/internal/protocol"
	"lankvm/internal/server"
)

// profileRunner manages the active OwlKVM engine (either Client OR Server) on macOS
// and supports instant live switching between profiles/roles without restarting the app.
type profileRunner struct {
	parentCtx    context.Context
	legacyCfg    string
	profilesPath string
	baseClient   config.ClientConfig

	mu           sync.Mutex
	store        config.ProfileStore
	runCancel    context.CancelFunc
	runDone      chan struct{}
	activeCli    *client.Client
	activeSrv    *server.Server
	standaloneOw bool
}

func (pr *profileRunner) getStore() config.ProfileStore {
	pr.mu.Lock()
	defer pr.mu.Unlock()
	return pr.store
}

func (pr *profileRunner) stopCurrentLocked() {
	if pr.runCancel != nil {
		pr.runCancel()
		done := pr.runDone
		pr.runCancel = nil
		pr.runDone = nil
		pr.activeCli = nil
		pr.activeSrv = nil
		pr.mu.Unlock()
		if done != nil {
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}
		pr.mu.Lock()
	}
}

func (pr *profileRunner) startActiveLocked() error {
	pr.stopCurrentLocked()
	menubar.UpdateProfiles(pr.store)
	menubar.SetExtending(false, "")
	menubar.UpdateExtendTargets(nil)
	menubar.SetKVMEnabled(!pr.store.KVMDisabled)

	runCtx, cancel := context.WithCancel(pr.parentCtx)
	done := make(chan struct{})
	pr.runCancel = cancel
	pr.runDone = done

	// Standby mode: KVM completely disabled — only standalone OwlWatch runs if enabled!
	if pr.store.KVMDisabled {
		pr.standaloneOw = pr.baseClient.Presence.Enabled
		owlOn := pr.standaloneOw
		menubar.Update(" Standby", "Status: Standby (KVM Disabled)", false, false, owlOn)
		go pr.runStandaloneOwlWatch(runCtx, done)
		log.Printf("[owlkvm] entered Standby mode (KVM disabled, standalone OwlWatch=%v)", owlOn)
		return nil
	}
	pr.standaloneOw = false

	prof := pr.store.Active()

	if prof.Role == "server" {
		srvCfg := prof.ToServerConfig()
		srv, err := server.New(srvCfg, "")
		if err != nil {
			cancel()
			close(done)
			pr.runCancel = nil
			pr.runDone = nil
			return err
		}
		pr.activeSrv = srv
		srv.SetStatusHandler(func(listenAddr, activeTarget string, edgeOn bool, devs []protocol.DeviceLayoutNode) {
			label := "Server"
			if activeTarget != "local" && activeTarget != "" {
				label = strings.ToUpper(activeTarget[:1]) + activeTarget[1:]
			}
			var onlineNames []string
			var remotes []protocol.DeviceLayoutNode
			for _, d := range devs {
				if !d.IsLocal && d.Online {
					remotes = append(remotes, d)
					onlineNames = append(onlineNames, d.Name)
				}
			}
			dot := "🟡"
			detail := fmt.Sprintf("Listening on %s:24800 · 0 clients", localLANIP())
			if len(onlineNames) > 0 {
				dot = "🟢"
				detail = fmt.Sprintf("Connected: %s | Active: %s", strings.Join(onlineNames, ", "), label)
			}
			menubar.Update(" "+label, fmt.Sprintf("%s SERVER (%s) · %s", dot, prof.Name, detail), false, edgeOn, false)
			menubar.UpdateExtendTargets(remotes)
		})
		menubar.Update(" Server", fmt.Sprintf("🟡 SERVER (%s) · Listening %s:24800", prof.Name, localLANIP()), false, srvCfg.Layout.EdgeEnabled, false)
		go func() {
			defer close(done)
			if err := srv.Run(runCtx); err != nil && runCtx.Err() == nil {
				log.Printf("[owlkvm-server] exited: %v", err)
				menubar.Update(" ⚠️ Srv", fmt.Sprintf("Server error: %v", err), false, false, false)
			}
		}()
		log.Printf("[profiles] activated SERVER profile %q (listen=%s)", prof.Name, srvCfg.Listen)
		return nil
	}

	// Client mode
	cliCfg := prof.ApplyToClientConfig(pr.baseClient)
	cli, err := client.New(cliCfg, pr.legacyCfg)
	if err != nil {
		cancel()
		close(done)
		pr.runCancel = nil
		pr.runDone = nil
		return err
	}
	pr.activeCli = cli
	cli.SetStatusHandler(func(connected bool, serverAddr, activeTarget string, gazeOn, edgeOn, owlOn bool) {
		a11yOK := client.IsAccessibilityTrusted()
		if !connected {
			errMsg := cli.LastError()
			if errMsg != "" {
				menubar.Update(" …", fmt.Sprintf("🔴 CLIENT (%s) · %s", prof.Name, errMsg), gazeOn, edgeOn, owlOn)
			} else {
				menubar.Update(" …", fmt.Sprintf("🟡 CLIENT (%s) · Connecting...", prof.Name), gazeOn, edgeOn, owlOn)
			}
			menubar.UpdateExtendTargets(nil)
			return
		}
		label := strings.ToUpper(activeTarget[:1]) + activeTarget[1:]
		if activeTarget == "local" {
			label = "Host"
		}
		if !a11yOK {
			menubar.Update(" ⚠️ A11y", "Grant Accessibility for OwlKVM in System Settings!", gazeOn, edgeOn, owlOn)
			return
		}
		menubar.Update(" "+label, fmt.Sprintf("🟢 CLIENT (%s) · %s | Active: %s", prof.Name, serverAddr, label), gazeOn, edgeOn, owlOn)
		var remoteDevs []protocol.DeviceLayoutNode
		for _, d := range cli.GetLayout().Devices {
			if d.Online && d.Name != cliCfg.Name && !(cliCfg.Name == "" && d.Name == "mac") {
				remoteDevs = append(remoteDevs, d)
			}
		}
		menubar.UpdateExtendTargets(remoteDevs)
		if !cli.IsExtending() {
			menubar.SetExtending(false, "")
		}
	})
	go func() {
		defer close(done)
		if err := cli.Run(runCtx); err != nil && runCtx.Err() == nil {
			log.Printf("[owlkvm-client] exited: %v", err)
		}
	}()
	log.Printf("[profiles] activated CLIENT profile %q (server=%s)", prof.Name, cliCfg.Server)
	return nil
}

func (pr *profileRunner) runStandaloneOwlWatch(ctx context.Context, done chan struct{}) {
	defer close(done)
	camRunning := false
	defer func() {
		if camRunning {
			gaze.Stop()
		}
	}()

	pr.mu.Lock()
	pc := pr.baseClient.Presence
	pr.mu.Unlock()
	tracker := gaze.NewPresenceState(pc)
	if fp := pc.FacePrintFile; fp != "" {
		gaze.LoadFacePrints(fp, pc.MatchThreshold)
	}

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	var lastTs int64

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			pr.mu.Lock()
			owlOn := pr.baseClient.Presence.Enabled
			curPC := pr.baseClient.Presence
			pr.mu.Unlock()

			if owlOn != camRunning {
				if owlOn {
					if err := gaze.Start(6); err == nil {
						camRunning = true
						tracker = gaze.NewPresenceState(curPC)
					}
				} else {
					gaze.Stop()
					camRunning = false
				}
				menubar.Update(" Standby", "Status: Standby (KVM Disabled)", false, false, owlOn)
			}
			if !camRunning {
				continue
			}
			s := gaze.LatestSample()
			if s.TimestampMs == 0 || s.TimestampMs == lastTs {
				continue
			}
			lastTs = s.TimestampMs
			if ev := tracker.Update(s, now); ev == gaze.PresenceLock {
				log.Printf("[owlwatch-standby] owner left desk -> locking macOS")
				client.LockLocalScreen()
			}
		}
	}
}

func (pr *profileRunner) toggleKVM() {
	pr.mu.Lock()
	st := pr.store
	st.KVMDisabled = !st.KVMDisabled
	pr.mu.Unlock()
	if err := pr.applyStore(st); err != nil {
		log.Printf("[owlkvm] toggle KVM failed: %v", err)
	}
}

func (pr *profileRunner) applyStore(st config.ProfileStore) error {
	if err := config.SaveProfileStore(pr.profilesPath, st); err != nil {
		return err
	}
	pr.mu.Lock()
	pr.store = st
	err := pr.startActiveLocked()
	pr.mu.Unlock()
	return err
}

func (pr *profileRunner) switchProfileByID(id string) {
	pr.mu.Lock()
	st := pr.store
	st.ActiveProfile = id
	pr.mu.Unlock()
	if err := pr.applyStore(st); err != nil {
		log.Printf("[profiles] switch failed: %v", err)
	}
}

func localLANIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "0.0.0.0"
	}
	fallback := ""
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		if strings.HasPrefix(ifc.Name, "utun") || strings.HasPrefix(ifc.Name, "awdl") || strings.HasPrefix(ifc.Name, "llw") {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLinkLocalUnicast() {
				continue
			}
			if ifc.Name == "en0" {
				return v4.String()
			}
			if fallback == "" {
				fallback = v4.String()
			}
		}
	}
	if fallback != "" {
		return fallback
	}
	return "127.0.0.1"
}

func (pr *profileRunner) liveStatus() map[string]any {
	pr.mu.Lock()
	disabled := pr.store.KVMDisabled
	prof := pr.store.Active()
	cli := pr.activeCli
	srv := pr.activeSrv
	pr.mu.Unlock()

	lanIP := localLANIP()
	if disabled {
		return map[string]any{
			"state":  "standby",
			"title":  "Standby Mode (OwlKVM Disabled)",
			"detail": "Only OwlWatch is active. Turn on Enable OwlKVM to connect.",
			"lan_ip": lanIP,
		}
	}
	if srv != nil {
		var online []string
		for _, c := range srv.GetClients() {
			if !c.IsLocal && c.Online {
				online = append(online, fmt.Sprintf("%s (%s)", c.Name, c.IP))
			}
		}
		if len(online) > 0 {
			return map[string]any{
				"state":  "connected",
				"title":  fmt.Sprintf("Server Active — %d Client(s) Connected", len(online)),
				"detail": "Connected: " + strings.Join(online, ", "),
				"lan_ip": lanIP + ":24800",
			}
		}
		return map[string]any{
			"state":  "waiting",
			"title":  fmt.Sprintf("Server Listening (%s) — Waiting for Clients", prof.Name),
			"detail": fmt.Sprintf("On your other Mac/PC, set Role = Client, Server = %s:24800, and paste the same Shared Secret Token.", lanIP),
			"lan_ip": lanIP + ":24800",
		}
	}
	if cli != nil {
		up, addr := cli.IsConnected()
		if up {
			return map[string]any{
				"state":  "connected",
				"title":  fmt.Sprintf("Connected to %s", addr),
				"detail": fmt.Sprintf("Client profile %q is online and ready.", prof.Name),
				"lan_ip": lanIP,
			}
		}
		errMsg := cli.LastError()
		if errMsg != "" {
			return map[string]any{
				"state":  "error",
				"title":  "Disconnected — Connection Failed",
				"detail": errMsg,
				"lan_ip": lanIP,
			}
		}
		return map[string]any{
			"state":  "waiting",
			"title":  "Connecting to Server...",
			"detail": fmt.Sprintf("Trying %s (profile %q)", prof.ServerAddr, prof.Name),
			"lan_ip": lanIP,
		}
	}
	return map[string]any{"state": "waiting", "title": "Initializing...", "detail": "", "lan_ip": lanIP}
}

func (pr *profileRunner) stop() {
	pr.mu.Lock()
	pr.stopCurrentLocked()
	pr.mu.Unlock()
}

func runMenubar(ctx context.Context, cfgPath string) {
	baseCfg, err := config.LoadClientConfig(cfgPath)
	if err != nil {
		log.Printf("note: loading default client config (%v), using profile defaults", err)
		baseCfg = config.ClientConfig{Name: "mac", MouseSensitivity: 1.0, ScrollSpeed: 3, ReconnectMs: 2000}
	}
	profilesPath := config.DefaultProfilesPath()
	store, err := config.LoadProfileStore(profilesPath, cfgPath)
	if err != nil {
		log.Fatalf("profiles error: %v", err)
	}

	lock, err := instance.Acquire("menubar")
	if err != nil {
		log.Fatalf("owlkvm: %v", err)
	}
	defer lock.Release()

	pr := &profileRunner{
		parentCtx:    ctx,
		legacyCfg:    cfgPath,
		profilesPath: profilesPath,
		baseClient:   baseCfg,
		store:        store,
	}

	hudSrv := gazeui.NewServer(
		cfgPath,
		func() config.GazeConfig {
			pr.mu.Lock()
			cli := pr.activeCli
			pr.mu.Unlock()
			if cli != nil {
				return cli.GetGazeConfig()
			}
			return baseCfg.Gaze
		},
		func(gc config.GazeConfig) {
			pr.mu.Lock()
			cli := pr.activeCli
			pr.mu.Unlock()
			if cli != nil {
				cli.UpdateGazeConfig(gc)
			}
		},
		func(d time.Duration) {
			pr.mu.Lock()
			cli := pr.activeCli
			pr.mu.Unlock()
			if cli != nil {
				cli.PauseGaze(d)
			}
		},
		func() config.PresenceConfig {
			pr.mu.Lock()
			cli := pr.activeCli
			pc := pr.baseClient.Presence
			pr.mu.Unlock()
			if cli != nil {
				return cli.GetPresenceConfig()
			}
			return pc
		},
		func(pc config.PresenceConfig) {
			pr.mu.Lock()
			pr.baseClient.Presence = pc
			cli := pr.activeCli
			pr.mu.Unlock()
			if cli != nil {
				cli.UpdatePresenceConfig(pc)
			} else if pr.legacyCfg != "" {
				_ = config.SaveClientConfig(pr.legacyCfg, pr.baseClient)
			}
		},
		func() []protocol.ClientStatus {
			pr.mu.Lock()
			cli, srv := pr.activeCli, pr.activeSrv
			pr.mu.Unlock()
			if srv != nil {
				return srv.GetClients()
			}
			if cli != nil {
				return cli.GetClients()
			}
			return nil
		},
		func(upd protocol.ClientConfigUpdate) error {
			pr.mu.Lock()
			cli, srv := pr.activeCli, pr.activeSrv
			pr.mu.Unlock()
			if srv != nil {
				return srv.UpdateClientConfig(upd)
			}
			if cli != nil {
				return cli.UpdateClientConfig(upd)
			}
			return nil
		},
		func() protocol.LayoutState {
			pr.mu.Lock()
			cli, srv := pr.activeCli, pr.activeSrv
			pr.mu.Unlock()
			if srv != nil {
				return srv.GetLayout()
			}
			if cli != nil {
				return cli.GetLayout()
			}
			return protocol.LayoutState{}
		},
		func(upd protocol.LayoutUpdate) error {
			pr.mu.Lock()
			cli, srv := pr.activeCli, pr.activeSrv
			pr.mu.Unlock()
			if srv != nil {
				return srv.UpdateLayout(upd)
			}
			if cli != nil {
				return cli.UpdateLayout(upd)
			}
			return nil
		},
	)
	hudSrv.SetProfilesCallbacks(pr.getStore, pr.applyStore)
	exePath, _ := os.Executable()
	hudSrv.SetSystemCallback(func(action string) (map[string]any, error) {
		switch action {
		case "toggle_login":
			on := menubar.ToggleLaunchAtLogin(exePath, profilesPath)
			return map[string]any{"launch_at_login": on}, nil
		case "open_a11y":
			_ = exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility").Start()
		case "open_cam":
			_ = exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Camera").Start()
		case "open_screen":
			_ = exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture").Start()
		case "open_config":
			_ = exec.Command("open", profilesPath).Start()
		}
		return map[string]any{
			"launch_at_login": menubar.IsLaunchAtLoginEnabled(),
			"live_status":     pr.liveStatus(),
		}, nil
	})

	pr.mu.Lock()
	if err := pr.startActiveLocked(); err != nil {
		log.Printf("[profiles] initial start error: %v", err)
	}
	pr.mu.Unlock()

	menubar.Run(menubar.Handlers{
		OnToggleKVM: func() {
			pr.toggleKVM()
		},
		OnToggleGaze: func() {
			pr.mu.Lock()
			cli := pr.activeCli
			pr.mu.Unlock()
			if cli != nil {
				cli.ToggleGaze()
			}
		},
		OnToggleEdge: func() {
			pr.mu.Lock()
			cli, srv := pr.activeCli, pr.activeSrv
			pr.mu.Unlock()
			if srv != nil {
				srv.ToggleEdgeSwitching()
			} else if cli != nil {
				cli.ToggleEdgeSwitching()
			}
		},
		OnToggleOwl: func() {
			pr.mu.Lock()
			cli := pr.activeCli
			if cli == nil {
				pr.baseClient.Presence.Enabled = !pr.baseClient.Presence.Enabled
				owlOn := pr.baseClient.Presence.Enabled
				cfgCopy := pr.baseClient
				pr.mu.Unlock()
				if pr.legacyCfg != "" {
					_ = config.SaveClientConfig(pr.legacyCfg, cfgCopy)
				}
				menubar.Update(" Standby", "Status: Standby (KVM Disabled)", false, false, owlOn)
				return
			}
			pr.mu.Unlock()
			cli.ToggleOwlWatch()
		},
		OnCalibrate: func() {
			if url, err := hudSrv.EnsureStarted(); err == nil {
				menubar.OpenWebView(url, "OwlKVM — Neural Gaze Studio")
			}
		},
		OnOwnerSettings: func() {
			if url, err := hudSrv.EnsureStarted(); err == nil {
				menubar.OpenWebView(url+"/owner", "OwlKVM — OwlWatch (Owner Identity)")
			}
		},
		OnClients: func() {
			if url, err := hudSrv.EnsureStarted(); err == nil {
				menubar.OpenWebView(url+"/clients", "OwlKVM — Clients & Shortcuts")
			}
		},
		OnLayout: func() {
			if url, err := hudSrv.EnsureStarted(); err == nil {
				menubar.OpenWebView(url+"/layout", "OwlKVM — 2D Desk Layout & Edges")
			}
		},
		OnProfiles: func() {
			if url, err := hudSrv.EnsureStarted(); err == nil {
				menubar.OpenWebView(url+"/settings", "OwlKVM Settings")
			}
		},
		OnSwitchProfile: func(profileID string) {
			pr.switchProfileByID(profileID)
		},
		OnExtendDisplay: func(device, monitor string) {
			pr.mu.Lock()
			cli := pr.activeCli
			pr.mu.Unlock()
			if cli == nil {
				msg := `display notification "Switch to a Client profile to extend this Mac's display onto a remote host." with title "OwlKVM Extend Display"`
				_ = exec.Command("osascript", "-e", msg).Start()
				return
			}
			if err := cli.StartExtendDisplay(device, monitor); err != nil {
				log.Printf("[extend] start failed: %v", err)
				menubar.SetExtending(false, "")
				msg := fmt.Sprintf("display notification %q with title \"OwlKVM Extend Display\"", err.Error())
				_ = exec.Command("osascript", "-e", msg).Start()
				return
			}
			devLbl := strings.ToUpper(device)
			if device == "local" {
				devLbl = "HOST"
			}
			menubar.SetExtending(true, fmt.Sprintf("⏹ Stop Extending Display (%s · %s)", devLbl, monitor))
		},
		OnStopExtend: func() {
			pr.mu.Lock()
			cli := pr.activeCli
			pr.mu.Unlock()
			if cli != nil {
				cli.StopExtendDisplay()
			}
			menubar.SetExtending(false, "")
		},
		OnQuit:     func() { pr.stop() },
		ConfigPath: profilesPath,
		BinaryPath: exePath,
	})
	pr.stop()
}
