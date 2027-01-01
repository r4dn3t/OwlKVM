//go:build linux

package server

import (
	"context"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"strings"

	"lankvm/internal/gazeui"
	"lankvm/internal/protocol"
)

// DefaultControlAddr is the localhost-only HTTP control & HUD endpoint for `owlkvm tray`.
const DefaultControlAddr = "127.0.0.1:24801"

type LocalStatusResponse struct {
	ActiveTarget string                  `json:"active_target"`
	EdgeEnabled  bool                    `json:"edge_enabled"`
	Clients      []protocol.ClientStatus `json:"clients"`
	Layout       protocol.LayoutState    `json:"layout"`
}

func (s *Server) runControlHTTP(ctx context.Context) {
	ln, err := net.Listen("tcp", DefaultControlAddr)
	if err != nil {
		log.Printf("[control] unable to bind %s: %v", DefaultControlAddr, err)
		return
	}
	defer ln.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		resp := LocalStatusResponse{
			ActiveTarget: s.activeTarget,
			EdgeEnabled:  s.cfg.Layout.EdgeEnabled,
			Clients:      s.buildClientListLocked(),
			Layout:       s.buildLayoutStateLocked(),
		}
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})

	mux.HandleFunc("/api/toggle-edge", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		s.mu.Lock()
		st := s.buildLayoutStateLocked()
		s.mu.Unlock()
		pos := make(map[string][2]int, len(st.Devices))
		for _, d := range st.Devices {
			pos[d.Name] = [2]int{d.X, d.Y}
		}
		payload, _ := json.Marshal(protocol.LayoutUpdate{
			EdgeEnabled:     !st.EdgeEnabled,
			EdgeResistance:  st.EdgeResistance,
			LocalMouseScale: st.LocalMouseScale,
			Positions:       pos,
		})
		s.handleLayoutUpdate(payload, "local-tray")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "edge_enabled": !st.EdgeEnabled})
	})

	mux.HandleFunc("/api/toggle-gaze", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		s.broadcastGazeToggle()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/toggle-owl", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		s.broadcastOwlToggle()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/switch", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Target string `json:"target"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.switchTarget(req.Target)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/extend", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Device  string `json:"device"`
			Monitor string `json:"monitor"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		log.Printf("[extend] requested Extend Display -> device=%q monitor=%q (Milestone 2 streaming hook)", req.Device, req.Monitor)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":      true,
			"message": "Extend Display target selected (" + req.Device + " / " + req.Monitor + ")",
		})
	})

	// Reuse the dark-glass Clients & Shortcuts and 2D Desk Layout HUDs directly on Linux!
	mux.HandleFunc("/clients", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(gazeui.ClientsHTML()))
	})
	mux.HandleFunc("/api/clients", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		list := s.buildClientListLocked()
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"clients": list})
	})
	mux.HandleFunc("/api/clients/update", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		var req protocol.ClientConfigUpdate
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.PinnedIP = strings.TrimSpace(req.PinnedIP)
		if req.PinnedIP != "" && net.ParseIP(req.PinnedIP) == nil {
			http.Error(w, "invalid IP address", http.StatusBadRequest)
			return
		}
		payload, _ := json.Marshal(req)
		s.handleClientConfigUpdate(payload, "local-hud")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})

	mux.HandleFunc("/layout", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(gazeui.LayoutHTML()))
	})
	mux.HandleFunc("/api/layout", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		st := s.buildLayoutStateLocked()
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	})
	mux.HandleFunc("/api/layout/update", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		var req protocol.LayoutUpdate
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		payload, _ := json.Marshal(req)
		s.handleLayoutUpdate(payload, "local-hud")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})

	srv := &http.Server{Handler: mux}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	log.Printf("[control] local HUD & tray API listening on http://%s", DefaultControlAddr)
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Printf("[control] http error: %v", err)
	}
}
