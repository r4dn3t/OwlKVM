package gazeui

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"lankvm/internal/config"
	"lankvm/internal/gaze"
	"lankvm/internal/protocol"
)

// Server hosts the local HTTP API and futuristic HTML/CSS/JS HUD for gaze calibration.
type Server struct {
	cfgPath       string
	getGaze       func() config.GazeConfig
	applyGaze     func(config.GazeConfig)
	pauseGaze     func(time.Duration)
	getPresence   func() config.PresenceConfig
	applyPresence func(config.PresenceConfig)
	getClients    func() []protocol.ClientStatus
	updateClient  func(protocol.ClientConfigUpdate) error
	getLayout     func() protocol.LayoutState
	updateLayout  func(protocol.LayoutUpdate) error
	getProfiles   func() config.ProfileStore
	applyProfiles func(config.ProfileStore) error
	systemAction  func(action string) (map[string]any, error)

	mu   sync.Mutex
	addr string
	ln   net.Listener
}

func NewServer(
	cfgPath string,
	getGaze func() config.GazeConfig,
	applyGaze func(config.GazeConfig),
	pauseGaze func(time.Duration),
	getPresence func() config.PresenceConfig,
	applyPresence func(config.PresenceConfig),
	getClients func() []protocol.ClientStatus,
	updateClient func(protocol.ClientConfigUpdate) error,
	getLayout func() protocol.LayoutState,
	updateLayout func(protocol.LayoutUpdate) error,
) *Server {
	return &Server{
		cfgPath:       cfgPath,
		getGaze:       getGaze,
		applyGaze:     applyGaze,
		pauseGaze:     pauseGaze,
		getPresence:   getPresence,
		applyPresence: applyPresence,
		getClients:    getClients,
		updateClient:  updateClient,
		getLayout:     getLayout,
		updateLayout:  updateLayout,
	}
}

func (s *Server) EnsureStarted() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addr != "" {
		return "http://" + s.addr, nil
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	s.ln = ln
	s.addr = ln.Addr().String()

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/owner", s.handleOwner)
	mux.HandleFunc("/clients", s.handleClientsPage)
	mux.HandleFunc("/layout", s.handleLayoutPage)
	mux.HandleFunc("/profiles", s.handleProfilesPage)
	mux.HandleFunc("/settings", s.handleSettingsPage)
	mux.HandleFunc("/api/profiles", s.handleProfilesAPI)
	mux.HandleFunc("/api/profiles/save", s.handleProfilesSaveAPI)
	mux.HandleFunc("/api/system", s.handleSystemAPI)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/calibrate", s.handleCalibrate)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/enroll-face", s.handleEnrollFace)
	mux.HandleFunc("/api/presence", s.handlePresence)
	mux.HandleFunc("/api/clients", s.handleClientsAPI)
	mux.HandleFunc("/api/clients/update", s.handleClientsUpdateAPI)
	mux.HandleFunc("/api/layout", s.handleLayoutAPI)
	mux.HandleFunc("/api/layout/update", s.handleLayoutUpdateAPI)

	srv := &http.Server{Handler: mux}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("gazeui server error: %v", err)
		}
	}()
	return "http://" + s.addr, nil
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(hudHTML))
}

func (s *Server) handleOwner(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(ownerHTML))
}

func ClientsHTML() string { return clientsHTML }
func LayoutHTML() string  { return layoutHTML }

func (s *Server) handleClientsPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(clientsHTML))
}

func (s *Server) handleLayoutPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(layoutHTML))
}

func (s *Server) handleLayoutAPI(w http.ResponseWriter, r *http.Request) {
	var st protocol.LayoutState
	if s.getLayout != nil {
		st = s.getLayout()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}

func (s *Server) handleLayoutUpdateAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	if s.updateLayout == nil {
		http.Error(w, "layout updates unavailable", http.StatusServiceUnavailable)
		return
	}
	var req protocol.LayoutUpdate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.updateLayout(req); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *Server) handleClientsAPI(w http.ResponseWriter, r *http.Request) {
	var list []protocol.ClientStatus
	if s.getClients != nil {
		list = s.getClients()
	}
	if list == nil {
		list = []protocol.ClientStatus{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"clients": list})
}

func (s *Server) handleClientsUpdateAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	if s.updateClient == nil {
		http.Error(w, "client updates unavailable", http.StatusServiceUnavailable)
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
	if err := s.updateClient(req); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

type stateResp struct {
	FaceFound    bool                       `json:"face_found"`
	Yaw          float64                    `json:"yaw"`
	Pitch        float64                    `json:"pitch"`
	PupilX       float64                    `json:"pupil_x"`
	PupilY       float64                    `json:"pupil_y"`
	FaceEnrolled  bool                       `json:"face_enrolled"`
	EnrolledCount int                        `json:"enrolled_count"`
	OwnerMatched  bool                       `json:"owner_matched"`
	FaceDistance  float64                    `json:"face_distance"`
	Best         string                     `json:"best"`
	Scores       map[string]float64         `json:"scores"`
	Distances    map[string]float64         `json:"distances"`
	Targets      map[string]config.GazePose `json:"targets"`
	Order        []string                   `json:"order"`
	Config       config.GazeConfig          `json:"config"`
	Presence     config.PresenceConfig      `json:"presence"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	gcfg := s.getGaze()
	if len(gcfg.Targets) == 0 {
		gcfg.Targets = map[string]config.GazePose{
			"mac":   gcfg.MacPose,
			"local": gcfg.LinuxPose,
		}
	}

	sample := gaze.LatestSample()
	ds := gaze.NewDecisionState(gcfg)
	best, dists := ds.Evaluate(sample)

	scores := make(map[string]float64, len(dists))
	cleanDists := make(map[string]float64, len(dists))
	var order []string
	for name, d := range dists {
		order = append(order, name)
		if math.IsInf(d, 1) || math.IsNaN(d) {
			scores[name] = 0
			cleanDists[name] = 9.99
		} else {
			scores[name] = 1.0 / (1.0 + 2.0*d)
			cleanDists[name] = d
		}
	}
	sort.Strings(order)

	resp := stateResp{
		FaceFound:    sample.FaceFound,
		Yaw:          sample.Yaw,
		Pitch:        sample.Pitch,
		PupilX:       sample.PupilX,
		PupilY:       sample.PupilY,
		FaceEnrolled:  sample.FaceEnrolled,
		EnrolledCount: gaze.EnrolledCount(),
		OwnerMatched:  sample.OwnerMatched,
		FaceDistance:  sample.FaceDistance,
		Best:         best,
		Scores:       scores,
		Distances:    cleanDists,
		Targets:      gcfg.Targets,
		Order:        order,
		Config:       gcfg,
		Presence:     s.getPresence(),
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) handleCalibrate(w http.ResponseWriter, r *http.Request) {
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
	name := strings.ToLower(strings.TrimSpace(req.Target))
	if name == "" || name == "linux" {
		name = "local"
	}

	// Pause gaze auto-switching during calibration so looking at other screens doesn't pull mouse focus off Mac!
	if s.pauseGaze != nil {
		s.pauseGaze(8 * time.Second)
	}
	// Ensure camera is running
	_ = gaze.Start(8)

	// Collect 16 live samples (~2s)
	var sum config.GazePose
	collected := 0
	var lastTs int64
	deadline := time.Now().Add(3 * time.Second)
	for collected < 16 && time.Now().Before(deadline) {
		sample := gaze.LatestSample()
		if sample.FaceFound && sample.TimestampMs != lastTs {
			lastTs = sample.TimestampMs
			sum.Yaw += sample.Yaw
			sum.Pitch += sample.Pitch
			sum.PupilX += sample.PupilX
			sum.PupilY += sample.PupilY
			collected++
		}
		time.Sleep(110 * time.Millisecond)
	}

	cfg, err := config.LoadClientConfig(s.cfgPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if cfg.Gaze.Targets == nil {
		cfg.Gaze.Targets = make(map[string]config.GazePose)
	}

	note := fmt.Sprintf("Captured %d samples", collected)
	if collected == 0 {
		cfg.Gaze.NoFaceTarget = name
		base := cfg.Gaze.Targets["mac"]
		cfg.Gaze.Targets[name] = config.GazePose{Yaw: base.Yaw + 0.85, Pitch: base.Pitch}
		note = "No face visible — set as no-face fallback target"
	} else {
		n := float64(collected)
		pose := config.GazePose{
			Yaw:    sum.Yaw / n,
			Pitch:  sum.Pitch / n,
			PupilX: sum.PupilX / n,
			PupilY: sum.PupilY / n,
		}
		cfg.Gaze.Targets[name] = pose
		if name == "mac" {
			cfg.Gaze.MacPose = pose
		} else if name == "local" {
			cfg.Gaze.LinuxPose = pose
		}
	}

	cfg.Gaze.Enabled = true
	if cfg.Gaze.YawWeight == 0 {
		cfg.Gaze.YawWeight = 1.5
		cfg.Gaze.PitchWeight = 1.5
		cfg.Gaze.PupilWeight = 1.0
	}
	if err := config.SaveClientConfig(s.cfgPath, cfg); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.applyGaze(cfg.Gaze)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":     true,
		"target": name,
		"note":   note,
		"pose":   cfg.Gaze.Targets[name],
	})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		LookAtMacMs int     `json:"look_at_mac_ms"`
		LookAwayMs  int     `json:"look_away_ms"`
		Margin      float64 `json:"margin"`
		PupilWeight float64 `json:"pupil_weight"`
		AddTarget   string  `json:"add_target"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	cfg, err := config.LoadClientConfig(s.cfgPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if req.LookAtMacMs >= 100 {
		cfg.Gaze.LookAtMacMs = req.LookAtMacMs
	}
	if req.LookAwayMs >= 100 {
		cfg.Gaze.LookAwayMs = req.LookAwayMs
	}
	if req.Margin >= 0 && req.Margin <= 0.45 {
		cfg.Gaze.Margin = req.Margin
	}
	if req.PupilWeight >= 0 && req.PupilWeight <= 3.0 {
		cfg.Gaze.PupilWeight = req.PupilWeight
	}
	if t := strings.ToLower(strings.TrimSpace(req.AddTarget)); t != "" {
		if cfg.Gaze.Targets == nil {
			cfg.Gaze.Targets = make(map[string]config.GazePose)
		}
		if _, exists := cfg.Gaze.Targets[t]; !exists {
			cfg.Gaze.Targets[t] = config.GazePose{}
		}
	}
	if err := config.SaveClientConfig(s.cfgPath, cfg); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.applyGaze(cfg.Gaze)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *Server) handleEnrollFace(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Append  bool `json:"append"`
		Samples int  `json:"samples"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Samples <= 0 || req.Samples > 10 {
		req.Samples = 4
	}
	cfg, err := config.LoadClientConfig(s.cfgPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	fpPath := cfg.Presence.FacePrintFile
	if fpPath == "" {
		fpPath = filepath.Join(filepath.Dir(s.cfgPath), "faceprint.bin")
	}
	n, err := gaze.EnrollFace(fpPath, req.Samples, req.Append)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cfg.Presence.Enabled = true
	cfg.Presence.FacePrintFile = fpPath
	if err := config.SaveClientConfig(s.cfgPath, cfg); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.applyPresence(cfg.Presence)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "samples": n})
}

func (s *Server) handlePresence(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Enabled        bool    `json:"enabled"`
		LockAfterSec   int     `json:"lock_after_sec"`
		MatchThreshold float64 `json:"match_threshold"`
		UnlockLinux    bool    `json:"unlock_linux"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cfg, err := config.LoadClientConfig(s.cfgPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cfg.Presence.Enabled = req.Enabled
	if req.LockAfterSec >= 5 {
		cfg.Presence.LockAfterSec = req.LockAfterSec
	}
	if req.MatchThreshold >= 0.3 && req.MatchThreshold <= 1.5 {
		cfg.Presence.MatchThreshold = req.MatchThreshold
	}
	cfg.Presence.UnlockLinux = req.UnlockLinux
	if err := config.SaveClientConfig(s.cfgPath, cfg); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.applyPresence(cfg.Presence)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

const hudHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<title>OwlKVM — Neural Gaze Studio</title>
<style>
  :root {
    --bg: #060913;
    --panel: rgba(14, 22, 42, 0.72);
    --border: rgba(56, 189, 248, 0.22);
    --cyan: #38bdf8;
    --emerald: #34d399;
    --violet: #a78bfa;
    --text: #e2e8f0;
    --muted: #64748b;
  }
  * { box-sizing: border-box; user-select: none; }
  body {
    margin: 0; padding: 20px;
    background: radial-gradient(circle at 20% 0%, #0f1c3a 0%, var(--bg) 65%);
    color: var(--text);
    font-family: -apple-system, BlinkMacSystemFont, "SF Pro Display", sans-serif;
    overflow-x: hidden;
  }
  .header {
    display: flex; justify-content: space-between; align-items: center;
    margin-bottom: 16px;
  }
  .title {
    font-size: 18px; font-weight: 700; letter-spacing: 0.08em;
    text-transform: uppercase;
    background: linear-gradient(90deg, var(--cyan), var(--violet));
    -webkit-background-clip: text; -webkit-text-fill-color: transparent;
  }
  .pill {
    font-size: 11px; padding: 4px 10px; border-radius: 999px;
    border: 1px solid var(--border); background: rgba(56,189,248,0.1);
    color: var(--cyan); font-weight: 600;
  }
  .grid { display: grid; grid-template-columns: 280px 1fr; gap: 16px; }
  .card {
    background: var(--panel); border: 1px solid var(--border);
    border-radius: 16px; padding: 14px; backdrop-filter: blur(16px);
    box-shadow: 0 12px 32px rgba(0,0,0,0.45);
  }
  canvas {
    width: 250px; height: 250px; display: block; margin: 0 auto;
    border-radius: 50%; background: radial-gradient(circle, rgba(56,189,248,0.09), rgba(6,9,19,0.9));
    border: 1px solid rgba(56,189,248,0.3);
  }
  .telemetry {
    margin-top: 10px; font-family: ui-monospace, SFMono-Regular, monospace;
    font-size: 11px; color: #94a3b8; text-align: center; line-height: 1.6;
  }
  .targets { display: flex; flex-direction: column; gap: 10px; }
  .target-row {
    display: flex; align-items: center; justify-content: space-between; gap: 12px;
    padding: 12px 14px; border-radius: 12px;
    background: rgba(15, 23, 42, 0.7);
    border: 1px solid rgba(148, 163, 184, 0.14);
  }
  .target-label {
    display: flex; align-items: center; gap: 8px; min-width: 78px;
  }
  .dot {
    width: 9px; height: 9px; border-radius: 50%; flex-shrink: 0;
    background: rgba(148, 163, 184, 0.3);
    transition: background 0.15s ease, box-shadow 0.15s ease;
  }
  .target-row.active .dot {
    background: var(--emerald);
    box-shadow: 0 0 10px rgba(52, 211, 153, 0.85);
  }
  .target-name { font-weight: 700; font-size: 14px; text-transform: uppercase; letter-spacing: 0.06em; }
  .bar-wrap {
    flex: 1; height: 8px; border-radius: 999px;
    background: rgba(148, 163, 184, 0.15); overflow: hidden;
  }
  .bar-fill {
    height: 100%; border-radius: 999px;
    background: linear-gradient(90deg, var(--cyan), var(--emerald));
    transition: width 0.12s linear;
  }
  button {
    border: 1px solid rgba(56,189,248,0.45);
    background: rgba(56,189,248,0.14);
    color: #e0f2fe; padding: 6px 12px; border-radius: 8px;
    font-size: 12px; font-weight: 600; cursor: pointer;
    transition: all 0.15s ease;
  }
  button:hover { background: rgba(56,189,248,0.28); }
  button:disabled { opacity: 0.5; cursor: wait; }
  .controls {
    margin-top: 14px; display: grid; grid-template-columns: 1fr 1fr; gap: 10px;
  }
  .ctrl { font-size: 11px; color: #94a3b8; }
  .ctrl input[type=range] { width: 100%; accent-color: var(--cyan); }
  .toast {
    margin-top: 10px; font-size: 12px; color: var(--emerald); min-height: 18px;
    text-align: center;
  }
</style>
</head>
<body>
  <div class="header">
    <div class="title">OwlKVM // Neural Gaze Studio</div>
    <div class="pill" id="activePill">DETECTING...</div>
  </div>
  <div class="grid">
    <div class="card">
      <canvas id="radar" width="500" height="500"></canvas>
      <div class="telemetry" id="telemetry">Waiting for Apple Vision...</div>
    </div>
    <div class="card">
      <div class="targets" id="targets"></div>
      <div class="controls">
        <div class="ctrl">
          Mac Dwell: <strong id="vMac">350</strong> ms
          <input id="sMac" type="range" min="150" max="1000" step="50" value="350" />
        </div>
        <div class="ctrl">
          Away Dwell: <strong id="vAway">500</strong> ms
          <input id="sAway" type="range" min="200" max="1200" step="50" value="500" />
        </div>
        <div class="ctrl">
          Deadzone Margin: <strong id="vMargin">0.10</strong>
          <input id="sMargin" type="range" min="0.02" max="0.35" step="0.02" value="0.10" />
        </div>
        <div class="ctrl">
          Pupil Weight: <strong id="vPupil">1.0</strong>
          <input id="sPupil" type="range" min="0.0" max="2.5" step="0.1" value="1.0" />
        </div>
      </div>
      <div style="margin-top:12px; display:flex; justify-content:space-between; gap:8px;">
        <button id="btnAdd">+ Add Screen</button>
        <button id="btnSave">Save Tuning</button>
      </div>
      <div class="toast" id="toast"></div>
    </div>
  </div>
<script>
const canvas = document.getElementById('radar');
const ctx = canvas.getContext('2d');
let initializedSliders = false;
let busyTarget = null;

function drawRadar(st) {
  const W = canvas.width, H = canvas.height, CX = W/2, CY = H/2, R = 210;
  ctx.clearRect(0, 0, W, H);
  // Concentric rings + crosshairs
  ctx.strokeStyle = 'rgba(56,189,248,0.16)';
  ctx.lineWidth = 2;
  for (const frac of [0.33, 0.66, 1.0]) {
    ctx.beginPath(); ctx.arc(CX, CY, R * frac, 0, Math.PI * 2); ctx.stroke();
  }
  ctx.beginPath(); ctx.moveTo(CX - R, CY); ctx.lineTo(CX + R, CY); ctx.stroke();
  ctx.beginPath(); ctx.moveTo(CX, CY - R); ctx.lineTo(CX, CY + R); ctx.stroke();

  const mapXY = (yaw, pitch) => [
    CX + Math.max(-1, Math.min(1, yaw / 1.0)) * (R - 24),
    CY + Math.max(-1, Math.min(1, pitch / 0.8)) * (R - 24)
  ];

  // Calibrated target beacons
  for (const name of st.order || []) {
    const p = st.targets[name];
    if (!p) continue;
    const [tx, ty] = mapXY(p.Yaw ?? p.yaw ?? 0, p.Pitch ?? p.pitch ?? 0);
    const active = (name === st.best);
    ctx.fillStyle = active ? '#34d399' : '#a78bfa';
    ctx.beginPath(); ctx.arc(tx, ty, active ? 13 : 9, 0, Math.PI * 2); ctx.fill();
    ctx.fillStyle = '#f8fafc';
    ctx.font = 'bold 20px -apple-system, sans-serif';
    ctx.textAlign = 'center';
    ctx.fillText(name.toUpperCase(), tx, ty - 18);
  }

  // Live gaze reticle
  if (st.face_found) {
    const [gx, gy] = mapXY(st.yaw, st.pitch);
    ctx.strokeStyle = '#38bdf8';
    ctx.lineWidth = 4;
    ctx.beginPath(); ctx.arc(gx, gy, 18, 0, Math.PI * 2); ctx.stroke();
    // Pupil vector
    const px = gx + st.pupil_x * 26;
    const py = gy - st.pupil_y * 26;
    ctx.fillStyle = '#38bdf8';
    ctx.beginPath(); ctx.arc(px, py, 7, 0, Math.PI * 2); ctx.fill();
  }
}

async function calibrate(name) {
  if (busyTarget !== null) return;
  busyTarget = name;
  for (const [k, e] of Object.entries(targetRows)) {
    e.btn.disabled = true;
    e.btn.textContent = (k === name) ? 'Capturing...' : 'Calibrate';
  }
  document.getElementById('toast').textContent = 'Look naturally at [' + name.toUpperCase() + '] — capturing 16 samples...';
  try {
    const res = await fetch('/api/calibrate', {
      method: 'POST', headers: {'Content-Type':'application/json'},
      body: JSON.stringify({target: name})
    });
    const data = await res.json();
    document.getElementById('toast').textContent = 'Calibrated ' + name.toUpperCase() + ': ' + data.note;
  } catch (e) {
    document.getElementById('toast').textContent = 'Error: ' + e;
  } finally {
    busyTarget = null;
    for (const e of Object.values(targetRows)) {
      e.btn.disabled = false;
      e.btn.textContent = 'Calibrate';
    }
  }
}

const targetRows = {};

function renderTargets(st) {
  const wrap = document.getElementById('targets');
  const order = st.order || [];
  const activeSet = new Set(order);

  // Remove rows for targets that no longer exist
  for (const key of Object.keys(targetRows)) {
    if (!activeSet.has(key)) {
      targetRows[key].row.remove();
      delete targetRows[key];
    }
  }

  // Create rows once and update only their bar/label/state in place (no flicker or dropped clicks)
  for (const name of order) {
    let entry = targetRows[name];
    if (!entry) {
      const row = document.createElement('div');
      row.className = 'target-row';

      const labelEl = document.createElement('div');
      labelEl.className = 'target-label';
      const dotEl = document.createElement('span');
      dotEl.className = 'dot';
      const nameEl = document.createElement('div');
      nameEl.className = 'target-name';
      nameEl.textContent = (name === 'local' ? 'LINUX' : name);
      labelEl.append(dotEl, nameEl);

      const barWrap = document.createElement('div');
      barWrap.className = 'bar-wrap';
      const barFill = document.createElement('div');
      barFill.className = 'bar-fill';
      barWrap.appendChild(barFill);

      const pctEl = document.createElement('div');
      pctEl.style.cssText = 'font-size:11px;color:#94a3b8;width:36px;text-align:right';

      const btn = document.createElement('button');
      btn.textContent = 'Calibrate';
      btn.onclick = () => calibrate(name);

      row.append(labelEl, barWrap, pctEl, btn);
      wrap.appendChild(row);
      entry = { row, barFill, pctEl, btn };
      targetRows[name] = entry;
    }

    const pct = Math.round((st.scores[name] || 0) * 100);
    entry.row.className = 'target-row' + (name === st.best ? ' active' : '');
    entry.barFill.style.width = pct + '%';
    entry.pctEl.textContent = pct + '%';
    entry.btn.textContent = busyTarget === name ? 'Capturing...' : 'Calibrate';
    entry.btn.disabled = busyTarget !== null;
  }
}

async function poll() {
  try {
    const res = await fetch('/api/state');
    const st = await res.json();
    drawRadar(st);
    renderTargets(st);
    document.getElementById('activePill').textContent = 'ACTIVE: ' + (st.best === 'local' ? 'LINUX' : (st.best || '...')).toUpperCase();
    document.getElementById('telemetry').innerHTML = st.face_found
      ? 'YAW ' + st.yaw.toFixed(3) + ' &nbsp;|&nbsp; PITCH ' + st.pitch.toFixed(3) + '<br/>PUPIL (' + st.pupil_x.toFixed(2) + ', ' + st.pupil_y.toFixed(2) + ')'
      : 'NO FACE VISIBLE → FALLBACK: ' + (st.config.no_face_target || 'local').toUpperCase();

    if (!initializedSliders && st.config) {
      initializedSliders = true;
      sMac.value = st.config.look_at_mac_ms || 350; vMac.textContent = sMac.value;
      sAway.value = st.config.look_away_ms || 500; vAway.textContent = sAway.value;
      sMargin.value = (st.config.margin ?? 0.10).toFixed(2); vMargin.textContent = sMargin.value;
      sPupil.value = (st.config.pupil_weight ?? 1.0).toFixed(1); vPupil.textContent = sPupil.value;
    }
  } catch (e) {}
}

for (const [id, lbl] of [['sMac','vMac'],['sAway','vAway'],['sMargin','vMargin'],['sPupil','vPupil']]) {
  document.getElementById(id).oninput = (e) => { document.getElementById(lbl).textContent = e.target.value; };
}

document.getElementById('btnSave').onclick = async () => {
  await fetch('/api/settings', {
    method: 'POST', headers: {'Content-Type':'application/json'},
    body: JSON.stringify({
      look_at_mac_ms: parseInt(sMac.value, 10),
      look_away_ms: parseInt(sAway.value, 10),
      margin: parseFloat(sMargin.value),
      pupil_weight: parseFloat(sPupil.value)
    })
  });
  document.getElementById('toast').textContent = 'Saved & applied live!';
};

document.getElementById('btnAdd').onclick = async () => {
  const name = prompt('Enter new screen name (e.g. pi, mac2):');
  if (!name) return;
  await fetch('/api/settings', {
    method: 'POST', headers: {'Content-Type':'application/json'},
    body: JSON.stringify({ add_target: name })
  });
};

async function loop() {
  await poll();
  setTimeout(loop, 140);
}
loop();
</script>
</body>
</html>`

const ownerHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<title>OwlKVM — Owner Settings (OwlWatch)</title>
<style>
  :root {
    --bg: #060913;
    --panel: rgba(14, 22, 42, 0.78);
    --border: rgba(167, 139, 250, 0.25);
    --cyan: #38bdf8;
    --emerald: #34d399;
    --violet: #a78bfa;
    --amber: #f59e0b;
    --red: #f87171;
    --text: #e2e8f0;
    --muted: #94a3b8;
  }
  * { box-sizing: border-box; user-select: none; }
  body {
    margin: 0; padding: 22px;
    background: radial-gradient(circle at 20% 0%, #171338 0%, var(--bg) 65%);
    color: var(--text);
    font-family: -apple-system, BlinkMacSystemFont, "SF Pro Display", sans-serif;
  }
  .header {
    display: flex; justify-content: space-between; align-items: center;
    margin-bottom: 18px;
  }
  .title {
    font-size: 18px; font-weight: 700; letter-spacing: 0.08em;
    text-transform: uppercase;
    background: linear-gradient(90deg, var(--violet), var(--cyan));
    -webkit-background-clip: text; -webkit-text-fill-color: transparent;
  }
  .pill {
    font-size: 11px; padding: 5px 12px; border-radius: 999px;
    border: 1px solid var(--border); background: rgba(167,139,250,0.12);
    color: var(--violet); font-weight: 700; letter-spacing: 0.04em;
  }
  .grid { display: grid; grid-template-columns: 240px 1fr; gap: 16px; }
  .card {
    background: var(--panel); border: 1px solid var(--border);
    border-radius: 16px; padding: 18px; backdrop-filter: blur(16px);
    box-shadow: 0 12px 32px rgba(0,0,0,0.45);
  }
  .shield-wrap {
    display: flex; flex-direction: column; align-items: center; justify-content: center;
    height: 100%; text-align: center; gap: 12px;
  }
  .shield-ring {
    width: 148px; height: 148px; border-radius: 50%;
    border: 3px solid var(--muted);
    display: flex; flex-direction: column; align-items: center; justify-content: center;
    background: radial-gradient(circle, rgba(167,139,250,0.12), rgba(6,9,19,0.92));
    transition: all 0.25s ease;
  }
  .shield-ring.verified {
    border-color: var(--emerald);
    box-shadow: 0 0 28px rgba(52,211,153,0.3);
  }
  .shield-ring.away {
    border-color: var(--amber);
    box-shadow: 0 0 22px rgba(245,158,11,0.25);
  }
  .shield-ring.unrecognized {
    border-color: var(--red);
    box-shadow: 0 0 22px rgba(248,113,113,0.28);
  }
  .shield-state { font-size: 13px; font-weight: 700; letter-spacing: 0.08em; }
  .shield-dist { font-family: ui-monospace, SFMono-Regular, monospace; font-size: 11px; color: var(--muted); margin-top: 4px; }
  .row {
    display: flex; align-items: center; justify-content: space-between;
    padding: 10px 0; border-bottom: 1px solid rgba(148,163,184,0.12);
    font-size: 13px;
  }
  .row:last-of-type { border-bottom: none; }
  .sub { font-size: 11px; color: var(--muted); margin-top: 2px; }
  .slider-row { padding: 10px 0; border-bottom: 1px solid rgba(148,163,184,0.12); font-size: 12px; color: var(--muted); }
  .slider-row input[type=range] { width: 100%; margin-top: 6px; accent-color: var(--violet); }
  button {
    border: 1px solid rgba(167,139,250,0.5);
    background: rgba(167,139,250,0.16);
    color: #f5f3ff; padding: 8px 14px; border-radius: 9px;
    font-size: 12px; font-weight: 600; cursor: pointer;
    transition: all 0.15s ease;
  }
  button:hover { background: rgba(167,139,250,0.3); transform: translateY(-1px); }
  button.primary {
    border-color: rgba(56,189,248,0.55);
    background: rgba(56,189,248,0.2);
    color: #e0f2fe;
  }
  button.primary:hover { background: rgba(56,189,248,0.34); }
  button:disabled { opacity: 0.5; cursor: wait; }
  .actions { display: flex; justify-content: space-between; align-items: center; margin-top: 14px; gap: 10px; }
  .toast { margin-top: 12px; font-size: 12px; color: var(--emerald); min-height: 18px; text-align: center; }
  input[type=checkbox] { width: 16px; height: 16px; accent-color: var(--violet); cursor: pointer; }
</style>
</head>
<body>
  <div class="header">
    <div class="title">OwlKVM // OwlWatch (Owner Identity)</div>
    <div class="pill" id="facePill">CHECKING...</div>
  </div>
  <div class="grid">
    <div class="card">
      <div class="shield-wrap">
        <div class="shield-ring" id="ring">
          <div style="font-size:32px;margin-bottom:4px;">🦉</div>
          <div class="shield-state" id="ringState">STANDBY</div>
          <div class="shield-dist" id="ringDist">dist: --</div>
        </div>
        <button id="btnScan3D" class="primary" style="width:100%;">3D Multi-Angle Scan (3 Steps)</button>
        <button id="btnAddAngle" style="width:100%;">+ Add Current Angle</button>
        <div class="sub" id="angleCount">0 face prints enrolled · Stored locally</div>
      </div>
    </div>
    <div class="card">
      <div class="row">
        <div>
          <div><strong>Enable OwlWatch Auto-Lock</strong></div>
          <div class="sub">Runs independently of Gaze Tracking; locks Mac, Pop!_OS &amp; Pi when you stand up</div>
        </div>
        <input type="checkbox" id="chkPresence" />
      </div>
      <div class="row">
        <div>
          <div><strong>Auto-Unlock Linux on Return</strong></div>
          <div class="sub">Wakes all screens &amp; unlocks Pop!_OS (Mac still uses Touch ID)</div>
        </div>
        <input type="checkbox" id="chkUnlockLinux" />
      </div>
      <div class="slider-row">
        Lock After Away For: <strong id="vLockSec" style="color:#e2e8f0;">20</strong> seconds
        <input id="sLockSec" type="range" min="5" max="180" step="5" value="20" />
      </div>
      <div class="slider-row" style="border-bottom:none;">
        Face Match Threshold: <strong id="vThresh" style="color:#e2e8f0;">0.75</strong> <span style="font-size:10px;">(lower = stricter)</span>
        <input id="sThresh" type="range" min="0.40" max="1.15" step="0.05" value="0.75" />
      </div>
      <div class="actions">
        <div class="sub">Changes apply immediately without restarting.</div>
        <button id="btnSavePresence" class="primary">Apply Settings</button>
      </div>
      <div class="toast" id="toast"></div>
    </div>
  </div>
<script>
let initialized = false;

sLockSec.oninput = (e) => { vLockSec.textContent = e.target.value; };
sThresh.oninput = (e) => { vThresh.textContent = parseFloat(e.target.value).toFixed(2); };

async function poll() {
  try {
    const res = await fetch('/api/state');
    const st = await res.json();
    if (!initialized && st.presence) {
      initialized = true;
      chkPresence.checked = !!st.presence.enabled;
      chkUnlockLinux.checked = !!st.presence.unlock_linux;
      sLockSec.value = st.presence.lock_after_sec || 20;
      vLockSec.textContent = sLockSec.value;
      const thr = st.presence.match_threshold || 0.75;
      sThresh.value = thr.toFixed(2);
      vThresh.textContent = thr.toFixed(2);
    }
    const pill = document.getElementById('facePill');
    const ring = document.getElementById('ring');
    const rState = document.getElementById('ringState');
    const rDist = document.getElementById('ringDist');
    document.getElementById('angleCount').textContent = (st.enrolled_count || 0) + ' face prints enrolled · On-device only';
    ring.className = 'shield-ring';
    if (!st.face_enrolled) {
      pill.textContent = 'NOT ENROLLED'; pill.style.color = '#94a3b8';
      rState.textContent = 'NOT ENROLLED'; rDist.textContent = 'click Enroll';
    } else if (!st.face_found) {
      pill.textContent = 'OWNER AWAY'; pill.style.color = '#f59e0b';
      ring.classList.add('away');
      rState.textContent = 'AWAY'; rDist.textContent = 'no face';
    } else if (st.owner_matched) {
      pill.textContent = 'OWNER VERIFIED'; pill.style.color = '#34d399';
      ring.classList.add('verified');
      rState.textContent = 'VERIFIED'; rDist.textContent = 'dist: ' + st.face_distance.toFixed(2);
    } else {
      pill.textContent = 'UNRECOGNIZED'; pill.style.color = '#f87171';
      ring.classList.add('unrecognized');
      rState.textContent = 'UNKNOWN'; rDist.textContent = 'dist: ' + st.face_distance.toFixed(2);
    }
  } catch (e) {}
}

const sleep = (ms) => new Promise(r => setTimeout(r, ms));

document.getElementById('btnScan3D').onclick = async () => {
  const b1 = document.getElementById('btnScan3D');
  const b2 = document.getElementById('btnAddAngle');
  b1.disabled = true; b2.disabled = true;
  const toast = document.getElementById('toast');
  try {
    const steps = [
      { label: 'Step 1/3: Look straight at your MacBook camera...', append: false, required: true },
      { label: 'Step 2/3: Turn naturally toward your Pop!_OS monitor (stay in camera view)...', append: true, required: false },
      { label: 'Step 3/3: Turn naturally toward your Raspberry Pi / side monitor...', append: true, required: false }
    ];
    let total = 0;
    let skipped = 0;
    for (let i = 0; i < steps.length; i++) {
      toast.textContent = steps[i].label;
      if (i > 0) await sleep(2200);
      const res = await fetch('/api/enroll-face', {
        method: 'POST', headers: {'Content-Type':'application/json'},
        body: JSON.stringify({ append: steps[i].append, samples: 4 })
      });
      if (!res.ok) {
        if (steps[i].required) {
          toast.textContent = 'Step 1 failed: ' + (await res.text());
          return;
        }
        skipped++;
        continue;
      }
      const d = await res.json();
      total = d.samples;
    }
    chkPresence.checked = true;
    toast.textContent = skipped > 0
      ? '3D Scan finished (' + total + ' prints saved; ' + skipped + ' side angle outside camera FoV).'
      : '3D Multi-Angle Scan complete! (' + total + ' face prints saved & OwlWatch active)';
  } finally {
    b1.disabled = false; b2.disabled = false;
  }
};

document.getElementById('btnAddAngle').onclick = async () => {
  const b1 = document.getElementById('btnScan3D');
  const b2 = document.getElementById('btnAddAngle');
  b1.disabled = true; b2.disabled = true;
  const toast = document.getElementById('toast');
  toast.textContent = 'Hold your current head angle — adding 4 face prints...';
  try {
    const res = await fetch('/api/enroll-face', {
      method: 'POST', headers: {'Content-Type':'application/json'},
      body: JSON.stringify({ append: true, samples: 4 })
    });
    if (res.ok) {
      const d = await res.json();
      chkPresence.checked = true;
      toast.textContent = 'Angle added! Total enrolled prints: ' + d.samples;
    } else {
      toast.textContent = 'Failed: ' + (await res.text());
    }
  } finally {
    b1.disabled = false; b2.disabled = false;
  }
};

document.getElementById('btnSavePresence').onclick = async () => {
  await fetch('/api/presence', {
    method: 'POST', headers: {'Content-Type':'application/json'},
    body: JSON.stringify({
      enabled: chkPresence.checked,
      lock_after_sec: parseInt(sLockSec.value, 10) || 20,
      match_threshold: parseFloat(sThresh.value) || 0.75,
      unlock_linux: chkUnlockLinux.checked
    })
  });
  document.getElementById('toast').textContent = 'Owner settings saved & applied live!';
};

setInterval(poll, 180);
poll();
</script>
</body>
</html>`

const clientsHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<title>OwlKVM — Clients &amp; Shortcuts</title>
<style>
  :root {
    --bg: #060913;
    --panel: rgba(14, 22, 42, 0.78);
    --border: rgba(56, 189, 248, 0.24);
    --cyan: #38bdf8;
    --emerald: #34d399;
    --violet: #a78bfa;
    --text: #e2e8f0;
    --muted: #94a3b8;
  }
  * { box-sizing: border-box; user-select: none; }
  body {
    margin: 0; padding: 22px;
    background: radial-gradient(circle at 20% 0%, #0f1c3a 0%, var(--bg) 65%);
    color: var(--text);
    font-family: -apple-system, BlinkMacSystemFont, "SF Pro Display", sans-serif;
  }
  .header {
    display: flex; justify-content: space-between; align-items: center;
    margin-bottom: 16px;
  }
  .title {
    font-size: 18px; font-weight: 700; letter-spacing: 0.08em;
    text-transform: uppercase;
    background: linear-gradient(90deg, var(--cyan), var(--emerald));
    -webkit-background-clip: text; -webkit-text-fill-color: transparent;
  }
  .pill {
    font-size: 11px; padding: 4px 10px; border-radius: 999px;
    border: 1px solid var(--border); background: rgba(56,189,248,0.1);
    color: var(--cyan); font-weight: 600;
  }
  .card {
    background: var(--panel); border: 1px solid var(--border);
    border-radius: 16px; padding: 16px; backdrop-filter: blur(16px);
    box-shadow: 0 12px 32px rgba(0,0,0,0.45);
  }
  .sub { font-size: 12px; color: var(--muted); margin-bottom: 14px; line-height: 1.5; }
  .rows { display: flex; flex-direction: column; gap: 10px; }
  .row {
    display: grid; grid-template-columns: 120px 130px 135px 1fr auto;
    align-items: center; gap: 10px;
    padding: 12px 14px; border-radius: 12px;
    background: rgba(15, 23, 42, 0.72);
    border: 1px solid rgba(148, 163, 184, 0.14);
  }
  .name-wrap { display: flex; align-items: center; gap: 8px; }
  .dot {
    width: 9px; height: 9px; border-radius: 50%; flex-shrink: 0;
    background: rgba(148, 163, 184, 0.35);
  }
  .dot.online { background: var(--emerald); box-shadow: 0 0 8px rgba(52,211,153,0.8); }
  .name { font-weight: 700; font-size: 13px; text-transform: uppercase; letter-spacing: 0.05em; }
  .badge {
    font-size: 9px; padding: 2px 6px; border-radius: 999px;
    background: rgba(52,211,153,0.16); color: var(--emerald); font-weight: 700;
  }
  .ip-live { font-family: ui-monospace, SFMono-Regular, monospace; font-size: 11px; color: var(--muted); }
  input, select {
    background: #0b1224; color: var(--text);
    border: 1px solid rgba(148,163,184,0.28); border-radius: 8px;
    padding: 6px 8px; font-size: 12px; outline: none; user-select: text;
  }
  input:focus, select:focus { border-color: var(--cyan); }
  input:disabled { opacity: 0.45; }
  button {
    border: 1px solid rgba(56,189,248,0.45);
    background: rgba(56,189,248,0.16);
    color: #e0f2fe; padding: 6px 12px; border-radius: 8px;
    font-size: 12px; font-weight: 600; cursor: pointer;
  }
  button:hover { background: rgba(56,189,248,0.3); }
  .add-bar {
    margin-top: 14px; padding-top: 12px;
    border-top: 1px solid rgba(148,163,184,0.14);
    display: flex; gap: 8px; align-items: center;
  }
  .toast { margin-top: 10px; font-size: 12px; color: var(--emerald); min-height: 18px; text-align: center; }
</style>
</head>
<body>
  <div class="header">
    <div class="title">OwlKVM // Clients &amp; Shortcuts</div>
    <div class="pill" id="countPill">SYNCING...</div>
  </div>
  <div class="card">
    <div class="sub">
      Assign <strong>Double-RightCtrl + [1–9]</strong> shortcuts to any device and optionally pin a client to a fixed LAN IP (leave blank for automatic DHCP). Changes save directly to <code>server.yaml</code> on Pop!_OS.
    </div>
    <div class="rows" id="rows"></div>
    <div class="add-bar">
      <input id="newName" placeholder="New client name (e.g. pi2)" style="width:170px;" />
      <input id="newIP" placeholder="Optional IP (e.g. 10.10.20.8)" style="width:185px;" />
      <select id="newSlot">
        <option value="0">No shortcut</option>
        <option value="1">Ctrl+Ctrl+1</option>
        <option value="2">Ctrl+Ctrl+2</option>
        <option value="3">Ctrl+Ctrl+3</option>
        <option value="4">Ctrl+Ctrl+4</option>
        <option value="5">Ctrl+Ctrl+5</option>
        <option value="6">Ctrl+Ctrl+6</option>
        <option value="7">Ctrl+Ctrl+7</option>
        <option value="8">Ctrl+Ctrl+8</option>
        <option value="9">Ctrl+Ctrl+9</option>
      </select>
      <button id="btnAddClient">+ Add Client</button>
    </div>
    <div class="toast" id="toast"></div>
  </div>
<script>
const rowCache = {};

function makeSlotSelect(val) {
  const sel = document.createElement('select');
  const none = document.createElement('option');
  none.value = '0'; none.textContent = 'No shortcut';
  sel.appendChild(none);
  for (let i = 1; i <= 9; i++) {
    const opt = document.createElement('option');
    opt.value = String(i);
    opt.textContent = 'Ctrl+Ctrl+' + i;
    sel.appendChild(opt);
  }
  sel.value = String(val || 0);
  return sel;
}

async function saveClient(name, pinnedIP, shortcut) {
  const res = await fetch('/api/clients/update', {
    method: 'POST', headers: {'Content-Type':'application/json'},
    body: JSON.stringify({ name, pinned_ip: pinnedIP.trim(), shortcut: parseInt(shortcut, 10) || 0 })
  });
  if (res.ok) {
    document.getElementById('toast').textContent = 'Saved ' + name.toUpperCase() + ' to Pop!_OS server.yaml!';
  } else {
    document.getElementById('toast').textContent = 'Error: ' + (await res.text());
  }
}

function renderClients(list) {
  const wrap = document.getElementById('rows');
  const onlineCount = list.filter(c => c.online).length;
  document.getElementById('countPill').textContent = onlineCount + ' / ' + list.length + ' ONLINE';

  for (const c of list) {
    let entry = rowCache[c.name];
    if (!entry) {
      const row = document.createElement('div');
      row.className = 'row';

      const nameWrap = document.createElement('div');
      nameWrap.className = 'name-wrap';
      const dot = document.createElement('span');
      dot.className = 'dot';
      const nameEl = document.createElement('span');
      nameEl.className = 'name';
      nameEl.textContent = c.name === 'local' ? 'LINUX' : c.name;
      const badge = document.createElement('span');
      badge.className = 'badge';
      badge.textContent = 'ACTIVE';
      badge.style.display = 'none';
      nameWrap.append(dot, nameEl, badge);

      const ipLive = document.createElement('div');
      ipLive.className = 'ip-live';

      const sel = makeSlotSelect(c.shortcut);

      const ipIn = document.createElement('input');
      ipIn.placeholder = c.is_local ? 'Local server' : 'Any LAN IP (DHCP)';
      ipIn.value = c.pinned_ip || '';
      ipIn.disabled = !!c.is_local;

      const btn = document.createElement('button');
      btn.textContent = 'Save';
      btn.onclick = () => saveClient(c.name, ipIn.value, sel.value);

      row.append(nameWrap, ipLive, sel, ipIn, btn);
      wrap.appendChild(row);
      entry = { row, dot, badge, ipLive, sel, ipIn, lastSlot: c.shortcut, lastPinned: c.pinned_ip || '' };
      rowCache[c.name] = entry;
    }

    entry.dot.className = 'dot' + (c.online ? ' online' : '');
    entry.badge.style.display = c.active ? 'inline-block' : 'none';
    entry.ipLive.textContent = c.online ? (c.ip || 'online') : 'offline';

    // Only sync controls from server when user isn't actively editing them
    if (document.activeElement !== entry.sel && entry.lastSlot !== c.shortcut) {
      entry.sel.value = String(c.shortcut || 0);
      entry.lastSlot = c.shortcut;
    }
    const pinned = c.pinned_ip || '';
    if (document.activeElement !== entry.ipIn && entry.lastPinned !== pinned) {
      entry.ipIn.value = pinned;
      entry.lastPinned = pinned;
    }
  }
}

document.getElementById('btnAddClient').onclick = async () => {
  const name = document.getElementById('newName').value.trim();
  const ip = document.getElementById('newIP').value.trim();
  const slot = document.getElementById('newSlot').value;
  if (!name) return;
  await saveClient(name, ip, slot);
  document.getElementById('newName').value = '';
  document.getElementById('newIP').value = '';
  document.getElementById('newSlot').value = '0';
};

async function pollClients() {
  try {
    const res = await fetch('/api/clients');
    const data = await res.json();
    renderClients(data.clients || []);
  } catch (e) {}
  setTimeout(pollClients, 500);
}
pollClients();
</script>
</body>
</html>`

const layoutHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<title>OwlKVM — 2D Desk Layout &amp; Edges</title>
<style>
  :root {
    --bg: #060913;
    --panel: rgba(14, 22, 42, 0.8);
    --border: rgba(56, 189, 248, 0.24);
    --cyan: #38bdf8;
    --emerald: #34d399;
    --violet: #a78bfa;
    --text: #e2e8f0;
    --muted: #94a3b8;
  }
  * { box-sizing: border-box; user-select: none; }
  body {
    margin: 0; padding: 18px 20px;
    background: radial-gradient(circle at 20% 0%, #0f1c3a 0%, var(--bg) 65%);
    color: var(--text);
    font-family: -apple-system, BlinkMacSystemFont, "SF Pro Display", sans-serif;
  }
  .header {
    display: flex; justify-content: space-between; align-items: center;
    margin-bottom: 12px;
  }
  .title {
    font-size: 17px; font-weight: 700; letter-spacing: 0.08em;
    text-transform: uppercase;
    background: linear-gradient(90deg, var(--cyan), var(--violet));
    -webkit-background-clip: text; -webkit-text-fill-color: transparent;
  }
  .pill {
    font-size: 11px; padding: 4px 10px; border-radius: 999px;
    border: 1px solid var(--border); background: rgba(56,189,248,0.1);
    color: var(--cyan); font-weight: 600;
  }
  .card {
    background: var(--panel); border: 1px solid var(--border);
    border-radius: 16px; padding: 14px; backdrop-filter: blur(16px);
    box-shadow: 0 12px 32px rgba(0,0,0,0.45);
  }
  canvas {
    width: 100%; height: 290px; display: block;
    border-radius: 12px;
    background: #070d1d;
    border: 1px solid rgba(56,189,248,0.22);
    cursor: grab;
  }
  canvas.dragging { cursor: grabbing; }
  .toolbar {
    margin-top: 12px; display: flex; flex-wrap: wrap;
    justify-content: space-between; align-items: center; gap: 12px;
    font-size: 12px; color: var(--muted);
  }
  .toolbar-left { display: flex; align-items: center; gap: 16px; flex-wrap: wrap; }
  .toolbar-right { display: flex; align-items: center; gap: 8px; }
  input[type=checkbox] { width: 15px; height: 15px; accent-color: var(--cyan); cursor: pointer; }
  input[type=range] { width: 110px; accent-color: var(--cyan); vertical-align: middle; }
  button {
    border: 1px solid rgba(56,189,248,0.45);
    background: rgba(56,189,248,0.16);
    color: #e0f2fe; padding: 7px 13px; border-radius: 8px;
    font-size: 12px; font-weight: 600; cursor: pointer;
  }
  button:hover { background: rgba(56,189,248,0.3); }
  .toast { margin-top: 8px; font-size: 12px; color: var(--emerald); min-height: 16px; text-align: center; }
</style>
</head>
<body>
  <div class="header">
    <div class="title">OwlKVM // 2D Desk Layout &amp; Edges</div>
    <div class="pill" id="monPill">DETECTING MONITORS...</div>
  </div>
  <div class="card">
    <canvas id="desk" width="1380" height="580"></canvas>
    <div class="toolbar">
      <div class="toolbar-left">
        <label style="display:flex;align-items:center;gap:6px;color:#e2e8f0;font-weight:600;">
          <input type="checkbox" id="chkEdge" /> Mouse Edge-Switching
        </label>
        <label>
          Resistance: <strong id="vRes" style="color:#e2e8f0;">70</strong> px
          <input id="sRes" type="range" min="20" max="260" step="10" value="70" />
        </label>
        <label>
          Linux DPI Scale: <strong id="vScale" style="color:#e2e8f0;">0.45</strong>
          <input id="sScale" type="range" min="0.20" max="1.20" step="0.05" value="0.45" />
        </label>
      </div>
      <div class="toolbar-right">
        <button id="btnAuto">Auto-Arrange</button>
        <button id="btnSave">Save 2D Layout</button>
      </div>
    </div>
    <div class="toast" id="toast">Drag any device block to match your physical desk. Enabling Mouse Edge-Switching automatically pauses Gaze auto-switching.</div>
  </div>
<script>
const canvas = document.getElementById('desk');
const ctx = canvas.getContext('2d');

let state = { edge_enabled: false, edge_resistance: 35, devices: [] };
let positions = {}; // name -> {x, y} in real desk px
let dragging = null; // { name, startDeskX, startDeskY, origX, origY }
let initialized = false;

// Viewport mapping (desk px <-> canvas px)
let viewScale = 0.14;
let viewOx = 400;
let viewOy = 180;

const COLORS = {
  local: { fill: 'rgba(56,189,248,0.18)', stroke: '#38bdf8' },
  mac:   { fill: 'rgba(167,139,250,0.20)', stroke: '#a78bfa' },
  pi:    { fill: 'rgba(52,211,153,0.18)', stroke: '#34d399' }
};

function deviceColor(name) {
  return COLORS[name] || { fill: 'rgba(251,191,36,0.16)', stroke: '#fbbf24' };
}

function getBounds(devs) {
  let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
  for (const d of devs) {
    const p = positions[d.name] || { x: d.x, y: d.y };
    for (const m of (d.monitors || [])) {
      minX = Math.min(minX, p.x + m.x);
      minY = Math.min(minY, p.y + m.y);
      maxX = Math.max(maxX, p.x + m.x + m.width);
      maxY = Math.max(maxY, p.y + m.y + m.height);
    }
  }
  if (!isFinite(minX)) return { minX: 0, minY: 0, maxX: 5000, maxY: 1600 };
  return { minX, minY, maxX, maxY };
}

function fitViewport() {
  const b = getBounds(state.devices);
  const pad = 700;
  const dw = Math.max(2500, (b.maxX - b.minX) + pad * 2);
  const dh = Math.max(1600, (b.maxY - b.minY) + pad * 2);
  viewScale = Math.min(canvas.width / dw, canvas.height / dh);
  const cx = (b.minX + b.maxX) / 2;
  const cy = (b.minY + b.maxY) / 2;
  viewOx = canvas.width / 2 - cx * viewScale;
  viewOy = canvas.height / 2 - cy * viewScale;
}

function toCanvas(dx, dy) {
  return [viewOx + dx * viewScale, viewOy + dy * viewScale];
}
function toDesk(cx, cy) {
  return [(cx - viewOx) / viewScale, (cy - viewOy) / viewScale];
}

function draw() {
  const W = canvas.width, H = canvas.height;
  ctx.clearRect(0, 0, W, H);

  // Subtle blueprint grid
  const step = 400 * viewScale;
  if (step > 12) {
    ctx.strokeStyle = 'rgba(148,163,184,0.07)';
    ctx.lineWidth = 1;
    for (let x = ((viewOx % step) + step) % step; x < W; x += step) {
      ctx.beginPath(); ctx.moveTo(x, 0); ctx.lineTo(x, H); ctx.stroke();
    }
    for (let y = ((viewOy % step) + step) % step; y < H; y += step) {
      ctx.beginPath(); ctx.moveTo(0, y); ctx.lineTo(W, y); ctx.stroke();
    }
  }

  for (const d of state.devices) {
    const p = positions[d.name] || { x: d.x, y: d.y };
    const col = deviceColor(d.name);
    for (const m of (d.monitors || [])) {
      const [rx, ry] = toCanvas(p.x + m.x, p.y + m.y);
      const rw = m.width * viewScale;
      const rh = m.height * viewScale;

      ctx.fillStyle = col.fill;
      ctx.strokeStyle = d.online ? col.stroke : 'rgba(148,163,184,0.35)';
      ctx.lineWidth = (dragging && dragging.name === d.name) ? 4 : 2.5;
      ctx.beginPath();
      ctx.roundRect(rx, ry, rw, rh, 8);
      ctx.fill();
      ctx.stroke();

      // Label inside each monitor
      ctx.fillStyle = '#f8fafc';
      ctx.font = 'bold 20px -apple-system, sans-serif';
      ctx.textAlign = 'center';
      const devLabel = (d.name === 'local' ? 'LINUX' : d.name.toUpperCase());
      ctx.fillText(devLabel, rx + rw/2, ry + rh/2 - 6);

      ctx.fillStyle = '#94a3b8';
      ctx.font = '15px ui-monospace, SFMono-Regular, monospace';
      ctx.fillText((m.name || 'Display') + ' · ' + m.width + '×' + m.height, rx + rw/2, ry + rh/2 + 18);

      // Online bullet on primary/first monitor
      if (m.primary || (d.monitors && d.monitors[0] === m)) {
        ctx.fillStyle = d.online ? '#34d399' : '#64748b';
        ctx.beginPath();
        ctx.arc(rx + 16, ry + 16, 6, 0, Math.PI * 2);
        ctx.fill();
      }
    }
  }
}

function hitTest(cx, cy) {
  const [dx, dy] = toDesk(cx, cy);
  for (let i = state.devices.length - 1; i >= 0; i--) {
    const d = state.devices[i];
    const p = positions[d.name] || { x: d.x, y: d.y };
    for (const m of (d.monitors || [])) {
      if (dx >= p.x + m.x && dx <= p.x + m.x + m.width &&
          dy >= p.y + m.y && dy <= p.y + m.y + m.height) {
        return d.name;
      }
    }
  }
  return null;
}

function snapPosition(name, nx, ny) {
  const snapDist = 180;
  const self = state.devices.find(d => d.name === name);
  if (!self) return [Math.round(nx), Math.round(ny)];
  let sx = nx, sy = ny;
  for (const sm of (self.monitors || [])) {
    const sL = nx + sm.x, sR = sL + sm.width, sT = ny + sm.y, sB = sT + sm.height;
    for (const other of state.devices) {
      if (other.name === name) continue;
      const op = positions[other.name] || { x: other.x, y: other.y };
      for (const om of (other.monitors || [])) {
        const oL = op.x + om.x, oR = oL + om.width, oT = op.y + om.y, oB = oT + om.height;
        if (Math.abs(sL - oR) < snapDist) sx = oR - sm.x;
        if (Math.abs(sR - oL) < snapDist) sx = oL - sm.width - sm.x;
        if (Math.abs(sT - oB) < snapDist) sy = oB - sm.y;
        if (Math.abs(sB - oT) < snapDist) sy = oT - sm.height - sm.y;
        if (Math.abs(sT - oT) < snapDist * 0.6) sy = oT - sm.y;
        if (Math.abs(sB - oB) < snapDist * 0.6) sy = oB - sm.height - sm.y;
      }
    }
  }
  return [Math.round(sx), Math.round(sy)];
}

function canvasCoords(e) {
  const rect = canvas.getBoundingClientRect();
  return [
    (e.clientX - rect.left) * (canvas.width / rect.width),
    (e.clientY - rect.top) * (canvas.height / rect.height)
  ];
}

canvas.addEventListener('mousedown', (e) => {
  const [cx, cy] = canvasCoords(e);
  const name = hitTest(cx, cy);
  if (!name) return;
  const [dx, dy] = toDesk(cx, cy);
  const p = positions[name] || { x: 0, y: 0 };
  dragging = { name, startDeskX: dx, startDeskY: dy, origX: p.x, origY: p.y };
  canvas.classList.add('dragging');
  draw();
});

window.addEventListener('mousemove', (e) => {
  if (!dragging) return;
  const [cx, cy] = canvasCoords(e);
  const [dx, dy] = toDesk(cx, cy);
  const nx = dragging.origX + (dx - dragging.startDeskX);
  const ny = dragging.origY + (dy - dragging.startDeskY);
  const [sx, sy] = snapPosition(dragging.name, nx, ny);
  positions[dragging.name] = { x: sx, y: sy };
  draw();
});

window.addEventListener('mouseup', () => {
  if (!dragging) return;
  dragging = null;
  canvas.classList.remove('dragging');
  draw();
});

sRes.oninput = (e) => { vRes.textContent = e.target.value; };
sScale.oninput = (e) => { vScale.textContent = parseFloat(e.target.value).toFixed(2); };

document.getElementById('btnAuto').onclick = () => {
  let curX = 0;
  for (const d of state.devices) {
    let maxW = 1920;
    for (const m of (d.monitors || [])) {
      maxW = Math.max(maxW, m.x + m.width);
    }
    positions[d.name] = { x: curX, y: 0 };
    curX += maxW;
  }
  fitViewport();
  draw();
  document.getElementById('toast').textContent = 'Auto-arranged side-by-side. Click Save 2D Layout to apply!';
};

document.getElementById('btnSave').onclick = async () => {
  const posMap = {};
  for (const d of state.devices) {
    const p = positions[d.name] || { x: d.x, y: d.y };
    posMap[d.name] = [Math.round(p.x), Math.round(p.y)];
  }
  const res = await fetch('/api/layout/update', {
    method: 'POST', headers: {'Content-Type':'application/json'},
    body: JSON.stringify({
      edge_enabled: chkEdge.checked,
      edge_resistance: parseInt(sRes.value, 10) || 70,
      local_mouse_scale: parseFloat(sScale.value) || 0.45,
      positions: posMap
    })
  });
  if (res.ok) {
    document.getElementById('toast').textContent = 'Saved 2D layout & edge settings to Pop!_OS server.yaml!';
  } else {
    document.getElementById('toast').textContent = 'Error: ' + (await res.text());
  }
};

async function pollLayout() {
  try {
    const res = await fetch('/api/layout');
    const st = await res.json();
    state = st;
    let totalMons = 0;
    for (const d of (st.devices || [])) {
      totalMons += (d.monitors || []).length;
      if (!positions[d.name]) {
        positions[d.name] = { x: d.x, y: d.y };
      }
    }
    document.getElementById('monPill').textContent = (st.devices || []).length + ' DEVICES · ' + totalMons + ' MONITORS';
    if (!initialized && (st.devices || []).length > 0) {
      initialized = true;
      chkEdge.checked = !!st.edge_enabled;
      sRes.value = st.edge_resistance || 70;
      vRes.textContent = sRes.value;
      const sc = st.local_mouse_scale || 0.45;
      sScale.value = sc.toFixed(2);
      vScale.textContent = sc.toFixed(2);
      fitViewport();
    }
    if (!dragging) draw();
  } catch (e) {}
  setTimeout(pollLayout, 700);
}
pollLayout();
</script>
</body>
</html>`
