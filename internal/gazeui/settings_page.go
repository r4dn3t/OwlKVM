package gazeui

import (
	"encoding/json"
	"net/http"
)

// SetSystemCallback attaches macOS system actions (Launch at Login, Privacy panes, KVM toggle).
func (s *Server) SetSystemCallback(fn func(action string) (map[string]any, error)) {
	s.mu.Lock()
	s.systemAction = fn
	s.mu.Unlock()
}

func (s *Server) handleSettingsPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(macSettingsHTML))
}

func (s *Server) handleSystemAPI(w http.ResponseWriter, r *http.Request) {
	action := r.URL.Query().Get("action")
	if action == "" && r.Method == http.MethodPost {
		var req struct {
			Action string `json:"action"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		action = req.Action
	}
	s.mu.Lock()
	fn := s.systemAction
	s.mu.Unlock()
	res := map[string]any{"ok": true}
	if fn != nil {
		out, err := fn(action)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if out != nil {
			res = out
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

const macSettingsHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8"/>
<title>OwlKVM Settings</title>
<style>
  :root {
    --bg: #f5f5f7;
    --sidebar: #ececee;
    --card: #ffffff;
    --border: rgba(0, 0, 0, 0.09);
    --sep: rgba(0, 0, 0, 0.07);
    --text: #1d1d1f;
    --muted: #6e6e73;
    --accent: #007aff;
    --accent-soft: rgba(0, 122, 255, 0.14);
    --ok: #34c759;
    --danger: #ff3b30;
    --input-bg: #ffffff;
    --canvas-bg: #f0f0f3;
  }
  @media (prefers-color-scheme: dark) {
    :root {
      --bg: #1e1e1e;
      --sidebar: #262628;
      --card: #2c2c2e;
      --border: rgba(255, 255, 255, 0.10);
      --sep: rgba(255, 255, 255, 0.08);
      --text: #f5f5f7;
      --muted: #98989d;
      --accent: #0a84ff;
      --accent-soft: rgba(10, 132, 255, 0.22);
      --ok: #30d158;
      --danger: #ff453a;
      --input-bg: #1c1c1e;
      --canvas-bg: #161618;
    }
  }
  * { box-sizing: border-box; font-family: -apple-system, BlinkMacSystemFont, "SF Pro Text", "SF Pro Display", sans-serif; }
  html, body { margin: 0; padding: 0; height: 100%; background: var(--bg); color: var(--text); overflow: hidden; }
  .app { display: grid; grid-template-columns: 224px 1fr; height: 100vh; }

  /* macOS System Settings Sidebar */
  .sidebar {
    background: var(--sidebar); border-right: 1px solid var(--border);
    padding: 16px 10px; display: flex; flex-direction: column; gap: 4px; user-select: none;
  }
  .brand { display: flex; align-items: center; gap: 10px; padding: 6px 10px 14px; }
  .brand-icon {
    width: 32px; height: 32px; border-radius: 8px; background: linear-gradient(145deg, #0a84ff, #5e5ce6);
    display: flex; align-items: center; justify-content: center; font-size: 18px; color: #fff;
  }
  .brand-name { font-size: 14px; font-weight: 600; line-height: 1.2; }
  .brand-sub { font-size: 11px; color: var(--muted); }
  .nav-item {
    display: flex; align-items: center; gap: 9px; padding: 7px 10px; border-radius: 7px;
    font-size: 13px; font-weight: 500; cursor: pointer; color: var(--text); border: none; background: transparent; width: 100%; text-align: left;
  }
  .nav-item:hover { background: rgba(128,128,128,0.12); }
  .nav-item.active { background: var(--accent); color: #fff; }
  .nav-ico {
    width: 22px; height: 22px; border-radius: 5px; display: inline-flex; align-items: center; justify-content: center;
    font-size: 12px; color: #fff; flex-shrink: 0;
  }
  .ico-blue { background: #007aff; }
  .ico-indigo { background: #5856d6; }
  .ico-teal { background: #30b0c7; }
  .ico-purple { background: #af52de; }
  .ico-amber { background: #ff9500; }
  .nav-item.active .nav-ico { background: rgba(255,255,255,0.22); }
  .nav-hidden { display: none !important; }

  /* Main Content */
  .main { overflow-y: auto; padding: 22px 28px 36px; }
  .pane { display: none; max-width: 680px; }
  .pane.active { display: block; }
  h1 { font-size: 20px; font-weight: 700; margin: 0 0 16px; letter-spacing: -0.2px; }
  .sec-title { font-size: 12px; font-weight: 600; color: var(--muted); margin: 18px 0 7px 4px; text-transform: uppercase; letter-spacing: 0.4px; }

  /* macOS Grouped Inset Card */
  .group {
    background: var(--card); border: 1px solid var(--border); border-radius: 10px;
    overflow: hidden; margin-bottom: 14px;
  }
  .row {
    display: flex; align-items: center; justify-content: space-between; gap: 14px;
    padding: 11px 14px; border-bottom: 1px solid var(--sep);
  }
  .row:last-child { border-bottom: none; }
  .row-col { display: flex; flex-direction: column; gap: 2px; }
  .row-label { font-size: 13px; font-weight: 500; }
  .row-sub { font-size: 11px; color: var(--muted); }

  /* Native macOS Toggle Switch */
  .switch { position: relative; display: inline-block; width: 38px; height: 22px; flex-shrink: 0; }
  .switch input { opacity: 0; width: 0; height: 0; }
  .slider {
    position: absolute; inset: 0; background: rgba(120,120,128,0.32); border-radius: 999px;
    transition: background 0.18s; cursor: pointer;
  }
  .slider:before {
    content: ""; position: absolute; width: 18px; height: 18px; left: 2px; top: 2px;
    background: #fff; border-radius: 50%; box-shadow: 0 1px 3px rgba(0,0,0,0.25); transition: transform 0.18s;
  }
  input:checked + .slider { background: var(--accent); }
  input:checked + .slider:before { transform: translateX(16px); }

  /* Controls */
  input[type=text], input[type=number], select {
    padding: 6px 9px; border-radius: 6px; border: 1px solid var(--border);
    background: var(--input-bg); color: var(--text); font-size: 13px; outline: none;
  }
  input[type=text]:focus, select:focus { border-color: var(--accent); box-shadow: 0 0 0 2px var(--accent-soft); }
  input[type=range] { accent-color: var(--accent); }
  .btn {
    padding: 6px 12px; border-radius: 6px; border: 1px solid var(--border);
    background: var(--card); color: var(--text); font-size: 12px; font-weight: 500; cursor: pointer;
  }
  .btn:hover { background: rgba(128,128,128,0.12); }
  .btn-primary { background: var(--accent); border-color: transparent; color: #fff; }
  .btn-primary:hover { filter: brightness(1.08); background: var(--accent); }
  .btn-danger { color: var(--danger); }
  .seg { display: inline-flex; background: rgba(120,120,128,0.16); padding: 2px; border-radius: 7px; }
  .seg button {
    border: none; background: transparent; color: var(--text); font-size: 12px; font-weight: 500;
    padding: 4px 12px; border-radius: 5px; cursor: pointer;
  }
  .seg button.active { background: var(--card); box-shadow: 0 1px 2px rgba(0,0,0,0.18); }

  .prof-chips { display: flex; flex-wrap: wrap; gap: 6px; padding: 11px 14px; border-bottom: 1px solid var(--sep); }
  .chip {
    padding: 5px 10px; border-radius: 999px; font-size: 12px; font-weight: 500; cursor: pointer;
    border: 1px solid var(--border); background: var(--input-bg); color: var(--text);
  }
  .chip.selected { border-color: var(--accent); background: var(--accent-soft); color: var(--accent); }
  .dot { width: 8px; height: 8px; border-radius: 50%; display: inline-block; margin-right: 6px; }
  .dot-on { background: var(--ok); }
  .dot-off { background: var(--muted); opacity: 0.45; }
  .toast { font-size: 12px; color: var(--ok); min-height: 18px; margin-top: 8px; }

  /* 2D Desk Layout Canvas */
  #deskCanvas {
    width: 100%; height: 280px; background: var(--canvas-bg); border-radius: 8px;
    border: 1px solid var(--border); display: block; cursor: grab;
  }
  #deskCanvas:active { cursor: grabbing; }
</style>
</head>
<body>
<div class="app">
  <aside class="sidebar">
    <div class="brand">
      <div class="brand-icon">🦉</div>
      <div>
        <div class="brand-name">OwlKVM</div>
        <div class="brand-sub" id="sidebarSub">Loading...</div>
      </div>
    </div>
    <button class="nav-item active" data-tab="general"><span class="nav-ico ico-blue">⚙</span>General &amp; Profiles</button>
    <button class="nav-item live-only" data-tab="layout"><span class="nav-ico ico-indigo">▣</span>Desk Layout &amp; Edges</button>
    <button class="nav-item live-only" data-tab="clients"><span class="nav-ico ico-teal">⌘</span>Clients &amp; Shortcuts</button>
    <button class="nav-item live-only" data-tab="gaze"><span class="nav-ico ico-purple">◉</span>Gaze Tracking</button>
    <button class="nav-item" data-tab="owlwatch"><span class="nav-ico ico-amber">🛡</span>OwlWatch</button>
  </aside>

  <main class="main">
    <!-- TAB 1: GENERAL & PROFILES -->
    <section class="pane active" id="tab-general">
      <h1>General &amp; Profiles</h1>
      <div class="group">
        <div class="row">
          <div class="row-col">
            <div class="row-label"><span class="dot dot-off" id="liveDot"></span><span id="liveTitle">Checking connection...</span></div>
            <div class="row-sub" id="liveDetail"></div>
          </div>
          <span class="row-sub" id="liveIP" style="font-family:ui-monospace,SFMono-Regular,Menlo,monospace;"></span>
        </div>
      </div>
      <div class="group">
        <div class="row">
          <div class="row-col">
            <div class="row-label">Enable OwlKVM</div>
            <div class="row-sub">Turn off for Standby mode (only OwlWatch remains active)</div>
          </div>
          <label class="switch"><input type="checkbox" id="kvmEnabledChk"/><span class="slider"></span></label>
        </div>
        <div class="row">
          <div class="row-col">
            <div class="row-label">Launch at Login</div>
            <div class="row-sub">Automatically start OwlKVM when you sign in to macOS</div>
          </div>
          <label class="switch"><input type="checkbox" id="loginChk"/><span class="slider"></span></label>
        </div>
      </div>

      <div class="sec-title">Profiles &amp; Role (Server / Client)</div>
      <div class="group">
        <div class="prof-chips" id="profChips"></div>
        <div class="row">
          <div class="row-label">Profile Name</div>
          <input type="text" id="pName" style="width:240px;"/>
        </div>
        <div class="row">
          <div class="row-col">
            <div class="row-label">Computer Role</div>
            <div class="row-sub">Server controls other Macs/Linux; Client is controlled</div>
          </div>
          <div class="seg">
            <button type="button" id="roleClientBtn">Client</button>
            <button type="button" id="roleServerBtn">Server</button>
          </div>
        </div>
        <div class="row">
          <div class="row-label">Device Name</div>
          <input type="text" id="pDevice" style="width:200px;" placeholder="macbook-pro"/>
        </div>
        <div class="row" id="rowServerAddr">
          <div class="row-col">
            <div class="row-label">Server Address</div>
            <div class="row-sub">Leave blank for automatic Bonjour/mDNS discovery</div>
          </div>
          <input type="text" id="pServerAddr" style="width:220px;" placeholder="auto (mDNS) or ip:24800"/>
        </div>
        <div class="row" id="rowListenAddr" style="display:none;">
          <div class="row-col">
            <div class="row-label">Listen Address</div>
            <div class="row-sub">Advertised automatically on LAN via Bonjour/mDNS</div>
          </div>
          <input type="text" id="pListenAddr" style="width:180px;" placeholder="0.0.0.0:24800"/>
        </div>
        <div class="row">
          <div class="row-label">Shared Secret Token</div>
          <div style="display:flex;gap:6px;">
            <input type="text" id="pToken" style="width:210px;"/>
            <button class="btn" id="genTokBtn">Generate</button>
            <button class="btn" id="copyTokBtn">Copy</button>
          </div>
        </div>
        <div class="row">
          <div class="row-label">TLS 1.3 Encryption</div>
          <label class="switch"><input type="checkbox" id="pTLS"/><span class="slider"></span></label>
        </div>
        <div class="row" id="rowTOFU">
          <div class="row-label">Trust Server on First Use (TOFU)</div>
          <label class="switch"><input type="checkbox" id="pTOFU"/><span class="slider"></span></label>
        </div>
        <div class="row">
          <div style="display:flex;gap:8px;">
            <button class="btn" id="newProfBtn">+ New Profile</button>
            <button class="btn btn-danger" id="delProfBtn">Delete</button>
          </div>
          <button class="btn btn-primary" id="activateProfBtn">Save &amp; Activate</button>
        </div>
      </div>

      <div class="sec-title">macOS Permissions &amp; Config</div>
      <div class="group">
        <div class="row">
          <div class="row-label">System Settings Privacy</div>
          <div style="display:flex;gap:6px;flex-wrap:wrap;">
            <button class="btn" onclick="sysAct('open_a11y')">Accessibility</button>
            <button class="btn" onclick="sysAct('open_cam')">Camera</button>
            <button class="btn" onclick="sysAct('open_screen')">Screen Recording</button>
            <button class="btn" onclick="sysAct('open_config')">profiles.yaml</button>
          </div>
        </div>
      </div>
      <div class="toast" id="genToast"></div>
    </section>

    <!-- TAB 2: DESK LAYOUT & EDGES -->
    <section class="pane" id="tab-layout">
      <h1>Desk Layout &amp; Edges</h1>
      <div class="group">
        <div class="row">
          <div class="row-col">
            <div class="row-label">Mouse Edge-Switching</div>
            <div class="row-sub">Glide smoothly between monitors across computers</div>
          </div>
          <label class="switch"><input type="checkbox" id="edgeEnabledChk"/><span class="slider"></span></label>
        </div>
        <div class="row">
          <div class="row-col">
            <div class="row-label">Edge Resistance (<span id="edgeResVal">35</span> px)</div>
            <div class="row-sub">Prevents accidental switching when reaching for scrollbars</div>
          </div>
          <input type="range" id="edgeResRange" min="5" max="120" value="35" style="width:180px;"/>
        </div>
      </div>
      <div class="group" style="padding:12px;">
        <canvas id="deskCanvas" width="650" height="280"></canvas>
        <div style="display:flex;justify-content:space-between;align-items:center;margin-top:10px;">
          <span class="row-sub">Drag devices to match your physical desk arrangement.</span>
          <button class="btn btn-primary" id="saveLayoutBtn">Save Layout</button>
        </div>
      </div>
      <div class="toast" id="layoutToast"></div>
    </section>

    <!-- TAB 3: CLIENTS & SHORTCUTS -->
    <section class="pane" id="tab-clients">
      <h1>Clients &amp; Shortcuts</h1>
      <div class="group" id="clientsList"></div>
      <div class="toast" id="clientsToast"></div>
    </section>

    <!-- TAB 4: GAZE TRACKING -->
    <section class="pane" id="tab-gaze">
      <h1>Gaze Tracking</h1>
      <div class="group">
        <div class="row">
          <div class="row-col">
            <div class="row-label">Live Gaze Telemetry</div>
            <div class="row-sub" id="gazeLiveSub">Waiting for camera...</div>
          </div>
          <span class="row-sub" id="gazeTargetBadge">—</span>
        </div>
        <div class="row">
          <div class="row-label">Look Dwell Time (<span id="gazeDwellVal">350</span> ms)</div>
          <input type="range" id="gazeDwell" min="120" max="1200" step="10" value="350" style="width:180px;"/>
        </div>
        <div class="row">
          <div class="row-label">Deadzone Margin (<span id="gazeMarginVal">0.08</span>)</div>
          <input type="range" id="gazeMargin" min="0.02" max="0.30" step="0.01" value="0.08" style="width:180px;"/>
        </div>
        <div class="row">
          <span class="row-sub">Click Calibrate while looking directly at each screen</span>
          <button class="btn btn-primary" id="saveGazeBtn">Save Gaze Settings</button>
        </div>
      </div>
      <div class="sec-title">Calibrate Screens</div>
      <div class="group" id="gazeTargets"></div>
      <div class="toast" id="gazeToast"></div>
    </section>

    <!-- TAB 5: OWLVATCH -->
    <section class="pane" id="tab-owlwatch">
      <h1>OwlWatch</h1>
      <div class="group">
        <div class="row">
          <div class="row-col">
            <div class="row-label">Enable OwlWatch (3D Face Guard)</div>
            <div class="row-sub">Automatically lock screens when you leave your desk (works even in Standby)</div>
          </div>
          <label class="switch"><input type="checkbox" id="owlEnabledChk"/><span class="slider"></span></label>
        </div>
        <div class="row">
          <div class="row-col">
            <div class="row-label">Lock After Away (<span id="owlAwayVal">15</span> sec)</div>
            <div class="row-sub">How long after you stand up before locking</div>
          </div>
          <input type="range" id="owlAwayRange" min="3" max="120" value="15" style="width:180px;"/>
        </div>
        <div class="row">
          <div class="row-col">
            <div class="row-label">Auto-Unlock Linux on Return</div>
            <div class="row-sub">Wake &amp; unlock Pop!_OS session when your face is recognized</div>
          </div>
          <label class="switch"><input type="checkbox" id="owlUnlockLinuxChk"/><span class="slider"></span></label>
        </div>
        <div class="row">
          <div class="row-col">
            <div class="row-label">Owner Face Enrollment</div>
            <div class="row-sub" id="owlFaceSub">100% on-device Apple Vision feature prints</div>
          </div>
          <div style="display:flex;gap:6px;">
            <button class="btn btn-primary" id="enrollFaceBtn">Scan Face</button>
            <button class="btn" id="addAngleBtn">+ Add Angle</button>
          </div>
        </div>
        <div class="row">
          <span></span>
          <button class="btn btn-primary" id="saveOwlBtn">Save OwlWatch Settings</button>
        </div>
      </div>
      <div class="toast" id="owlToast"></div>
    </section>
  </main>
</div>

<script>
let profStore = { active_profile: "", kvm_disabled: false, profiles: [] };
let selProfId = "";
let layoutData = { edge_enabled: false, edge_resistance: 35, devices: [] };
let gazeCfg = {};
let presCfg = {};

// Sidebar navigation
document.querySelectorAll(".nav-item").forEach(btn => {
  btn.onclick = () => switchTab(btn.dataset.tab);
});

function switchTab(tab) {
  document.querySelectorAll(".nav-item").forEach(b => b.classList.toggle("active", b.dataset.tab === tab));
  document.querySelectorAll(".pane").forEach(p => p.classList.toggle("active", p.id === "tab-" + tab));
  if (tab === "layout") loadLayout();
  if (tab === "clients") loadClients();
  if (tab === "gaze") loadGaze();
  if (tab === "owlwatch") loadOwl();
}

function applyStandbyUI() {
  const disabled = !!profStore.kvm_disabled;
  document.querySelectorAll(".live-only").forEach(el => el.classList.toggle("nav-hidden", disabled));
  const activeNav = document.querySelector(".nav-item.active");
  if (disabled && activeNav && activeNav.classList.contains("live-only")) {
    switchTab("general");
  }
  const act = profStore.profiles.find(p => p.id === profStore.active_profile);
  document.getElementById("sidebarSub").textContent = disabled
    ? "Standby (OwlWatch Only)"
    : (act ? act.role.toUpperCase() + " · " + act.name : "Active");
}

async function sysAct(action) {
  const r = await fetch("/api/system?action=" + encodeURIComponent(action));
  return r.json();
}

// ---- TAB 1: GENERAL & PROFILES ----
async function loadProfiles() {
  const [pr, sys] = await Promise.all([
    fetch("/api/profiles").then(r => r.json()),
    sysAct("status")
  ]);
  profStore = pr;
  if (!selProfId || !profStore.profiles.find(p => p.id === selProfId)) {
    selProfId = profStore.active_profile || (profStore.profiles[0] && profStore.profiles[0].id) || "";
  }
  document.getElementById("kvmEnabledChk").checked = !profStore.kvm_disabled;
  document.getElementById("loginChk").checked = !!sys.launch_at_login;
  applyStandbyUI();
  renderProfiles();
}

function curProf() { return profStore.profiles.find(p => p.id === selProfId) || profStore.profiles[0]; }

function renderProfiles() {
  const wrap = document.getElementById("profChips");
  wrap.innerHTML = "";
  profStore.profiles.forEach(p => {
    const b = document.createElement("button");
    b.className = "chip" + (p.id === selProfId ? " selected" : "");
    const act = p.id === profStore.active_profile ? "● " : "";
    b.textContent = act + (p.name || p.id) + " (" + p.role + ")";
    b.onclick = () => { selProfId = p.id; renderProfiles(); };
    wrap.appendChild(b);
  });
  const p = curProf();
  if (!p) return;
  document.getElementById("pName").value = p.name || "";
  document.getElementById("pDevice").value = p.device_name || "";
  document.getElementById("pServerAddr").value = p.server_addr || "";
  document.getElementById("pListenAddr").value = p.listen_addr || "0.0.0.0:24800";
  document.getElementById("pToken").value = p.token || "";
  document.getElementById("pTLS").checked = p.tls_enabled !== false;
  document.getElementById("pTOFU").checked = p.trust_on_first_use !== false;
  setRoleUI(p.role || "client");
}

function setRoleUI(role) {
  const srv = role === "server";
  document.getElementById("roleClientBtn").classList.toggle("active", !srv);
  document.getElementById("roleServerBtn").classList.toggle("active", srv);
  document.getElementById("rowServerAddr").style.display = srv ? "none" : "flex";
  document.getElementById("rowListenAddr").style.display = srv ? "flex" : "none";
  document.getElementById("rowTOFU").style.display = srv ? "none" : "flex";
}

function pullProf() {
  const p = curProf();
  if (!p) return;
  p.name = document.getElementById("pName").value.trim() || "Profile";
  p.device_name = document.getElementById("pDevice").value.trim() || "mac";
  p.server_addr = document.getElementById("pServerAddr").value.trim();
  p.listen_addr = document.getElementById("pListenAddr").value.trim() || "0.0.0.0:24800";
  p.token = document.getElementById("pToken").value.trim();
  p.tls_enabled = document.getElementById("pTLS").checked;
  p.trust_on_first_use = document.getElementById("pTOFU").checked;
}

document.getElementById("roleClientBtn").onclick = () => { const p = curProf(); if (p) { p.role = "client"; setRoleUI("client"); } };
document.getElementById("roleServerBtn").onclick = () => { const p = curProf(); if (p) { p.role = "server"; setRoleUI("server"); } };
document.getElementById("kvmEnabledChk").onchange = async (e) => {
  profStore.kvm_disabled = !e.target.checked;
  await saveProfiles(false);
  applyStandbyUI();
  toast("genToast", profStore.kvm_disabled ? "OwlKVM switched to Standby (OwlWatch only)" : "OwlKVM enabled!");
};
document.getElementById("loginChk").onchange = async () => {
  const r = await sysAct("toggle_login");
  document.getElementById("loginChk").checked = !!r.launch_at_login;
};
document.getElementById("newProfBtn").onclick = () => {
  const id = "prof-" + Math.random().toString(36).slice(2, 8);
  const ex = curProf();
  profStore.profiles.push({
    id, name: "New Profile", role: "client", device_name: "mac-2",
    server_addr: "", listen_addr: "0.0.0.0:24800", token: ex ? ex.token : "",
    tls_enabled: true, trust_on_first_use: true, edge_enabled: true
  });
  selProfId = id;
  renderProfiles();
};
document.getElementById("delProfBtn").onclick = async () => {
  if (profStore.profiles.length <= 1) return;
  profStore.profiles = profStore.profiles.filter(p => p.id !== selProfId);
  if (profStore.active_profile === selProfId) profStore.active_profile = profStore.profiles[0].id;
  selProfId = profStore.profiles[0].id;
  await saveProfiles(false);
  renderProfiles();
};
document.getElementById("genTokBtn").onclick = () => {
  const a = new Uint8Array(16); crypto.getRandomValues(a);
  document.getElementById("pToken").value = Array.from(a, b => b.toString(16).padStart(2, "0")).join("");
};
document.getElementById("copyTokBtn").onclick = () => {
  navigator.clipboard.writeText(document.getElementById("pToken").value);
  toast("genToast", "Token copied to clipboard");
};
document.getElementById("activateProfBtn").onclick = async () => {
  await saveProfiles(true);
  renderProfiles();
  applyStandbyUI();
  toast("genToast", "Profile saved & activated live!");
};
async function saveProfiles(activate) {
  pullProf();
  if (activate) profStore.active_profile = selProfId;
  await fetch("/api/profiles/save", {
    method: "POST", headers: {"Content-Type": "application/json"}, body: JSON.stringify(profStore)
  });
}

// ---- TAB 2: DESK LAYOUT ----
const canvas = document.getElementById("deskCanvas");
const ctx = canvas.getContext("2d");
let dragDev = null, dragOffX = 0, dragOffY = 0;
const SCALE = 0.085, OX = 280, OY = 90;

async function loadLayout() {
  layoutData = await fetch("/api/layout").then(r => r.json());
  document.getElementById("edgeEnabledChk").checked = !!layoutData.edge_enabled;
  document.getElementById("edgeResRange").value = layoutData.edge_resistance || 35;
  document.getElementById("edgeResVal").textContent = layoutData.edge_resistance || 35;
  drawDesk();
}
document.getElementById("edgeResRange").oninput = e => {
  document.getElementById("edgeResVal").textContent = e.target.value;
};
function drawDesk() {
  ctx.clearRect(0, 0, canvas.width, canvas.height);
  (layoutData.devices || []).forEach(d => {
    (d.monitors || [{x:0,y:0,width:1920,height:1080}]).forEach(m => {
      const rx = OX + (d.x + m.x) * SCALE;
      const ry = OY + (d.y + m.y) * SCALE;
      const rw = Math.max(36, m.width * SCALE);
      const rh = Math.max(24, m.height * SCALE);
      ctx.fillStyle = d.active ? "rgba(0,122,255,0.22)" : "rgba(128,128,128,0.18)";
      ctx.strokeStyle = d.active ? "#007aff" : "rgba(128,128,128,0.5)";
      ctx.lineWidth = d.active ? 2 : 1;
      ctx.beginPath(); ctx.roundRect(rx, ry, rw, rh, 6); ctx.fill(); ctx.stroke();
      ctx.fillStyle = getComputedStyle(document.documentElement).getPropertyValue("--text");
      ctx.font = "600 11px -apple-system";
      ctx.fillText(d.name.toUpperCase(), rx + 6, ry + 15);
      ctx.font = "10px -apple-system";
      ctx.fillStyle = getComputedStyle(document.documentElement).getPropertyValue("--muted");
      ctx.fillText(m.width + "×" + m.height, rx + 6, ry + 28);
    });
  });
}
canvas.onmousedown = e => {
  const r = canvas.getBoundingClientRect();
  const mx = (e.clientX - r.left) * (canvas.width / r.width);
  const my = (e.clientY - r.top) * (canvas.height / r.height);
  for (const d of (layoutData.devices || [])) {
    for (const m of (d.monitors || [])) {
      const rx = OX + (d.x + m.x) * SCALE, ry = OY + (d.y + m.y) * SCALE;
      if (mx >= rx && mx <= rx + m.width * SCALE && my >= ry && my <= ry + m.height * SCALE) {
        dragDev = d; dragOffX = mx - (OX + d.x * SCALE); dragOffY = my - (OY + d.y * SCALE); return;
      }
    }
  }
};
window.addEventListener("mousemove", e => {
  if (!dragDev) return;
  const r = canvas.getBoundingClientRect();
  const mx = (e.clientX - r.left) * (canvas.width / r.width);
  const my = (e.clientY - r.top) * (canvas.height / r.height);
  dragDev.x = Math.round((mx - dragOffX - OX) / SCALE);
  dragDev.y = Math.round((my - dragOffY - OY) / SCALE);
  drawDesk();
});
window.addEventListener("mouseup", () => { dragDev = null; });
document.getElementById("saveLayoutBtn").onclick = async () => {
  const positions = {};
  (layoutData.devices || []).forEach(d => { positions[d.name] = [d.x, d.y]; });
  await fetch("/api/layout/update", {
    method: "POST", headers: {"Content-Type": "application/json"},
    body: JSON.stringify({
      edge_enabled: document.getElementById("edgeEnabledChk").checked,
      edge_resistance: parseInt(document.getElementById("edgeResRange").value, 10),
      positions
    })
  });
  toast("layoutToast", "Desk layout & edge settings saved!");
};

// ---- TAB 3: CLIENTS & SHORTCUTS ----
async function loadClients() {
  const list = await fetch("/api/clients").then(r => r.json());
  const wrap = document.getElementById("clientsList");
  wrap.innerHTML = "";
  (list || []).forEach(c => {
    const row = document.createElement("div");
    row.className = "row";
    row.innerHTML =
      '<div class="row-col"><div class="row-label"><span class="dot ' + (c.online ? "dot-on" : "dot-off") + '"></span>' +
      escapeHtml(c.name.toUpperCase()) + (c.active ? " (Active)" : "") + '</div>' +
      '<div class="row-sub">' + escapeHtml(c.ip || (c.is_local ? "This Host" : "Offline")) + '</div></div>' +
      '<div style="display:flex;gap:6px;align-items:center;">' +
      '<input type="text" placeholder="Pin IP" value="' + escapeHtml(c.pinned_ip || "") + '" style="width:120px;" data-ip="' + escapeHtml(c.name) + '"/>' +
      '<select data-sc="' + escapeHtml(c.name) + '"><option value="0">No Key</option>' +
      [1,2,3,4,5,6,7,8,9].map(k => '<option value="'+k+'"'+(c.shortcut===k?' selected':'')+'>Ctrl×2+'+k+'</option>').join("") +
      '</select><button class="btn" data-save="' + escapeHtml(c.name) + '">Save</button></div>';
    row.querySelector("[data-save]").onclick = async () => {
      await fetch("/api/clients/update", {
        method: "POST", headers: {"Content-Type": "application/json"},
        body: JSON.stringify({
          name: c.name,
          pinned_ip: row.querySelector("[data-ip]").value.trim(),
          shortcut: parseInt(row.querySelector("[data-sc]").value, 10)
        })
      });
      toast("clientsToast", "Saved " + c.name);
    };
    wrap.appendChild(row);
  });
}

// ---- TAB 4: GAZE TRACKING ----
async function loadGaze() {
  const st = await fetch("/api/state").then(r => r.json());
  gazeCfg = st.config || {};
  document.getElementById("gazeDwell").value = gazeCfg.look_at_mac_ms || 350;
  document.getElementById("gazeDwellVal").textContent = gazeCfg.look_at_mac_ms || 350;
  document.getElementById("gazeMargin").value = gazeCfg.margin || 0.08;
  document.getElementById("gazeMarginVal").textContent = Number(gazeCfg.margin || 0.08).toFixed(2);
  const s = st.sample || {};
  document.getElementById("gazeLiveSub").textContent = s.face_found
    ? ("Face detected · Yaw " + (s.yaw||0).toFixed(2) + " · Pitch " + (s.pitch||0).toFixed(2))
    : "Camera idle (enable Gaze Tracking from menu bar to calibrate)";
  const wrap = document.getElementById("gazeTargets");
  wrap.innerHTML = "";
  const names = Object.keys(gazeCfg.targets || {});
  if (names.length === 0) names.push("mac", "local", "pi");
  names.forEach(t => {
    const row = document.createElement("div");
    row.className = "row";
    row.innerHTML = '<div class="row-label">' + escapeHtml(t.toUpperCase()) + '</div>' +
      '<button class="btn" data-cal="' + escapeHtml(t) + '">Calibrate</button>';
    row.querySelector("[data-cal]").onclick = async () => {
      toast("gazeToast", "Look at " + t.toUpperCase() + " — calibrating...");
      const r = await fetch("/api/calibrate", {
        method: "POST", headers: {"Content-Type": "application/json"}, body: JSON.stringify({target: t})
      });
      toast("gazeToast", r.ok ? ("Calibrated " + t.toUpperCase() + "!") : "Calibration failed (turn Gaze ON first)");
    };
    wrap.appendChild(row);
  });
}
document.getElementById("gazeDwell").oninput = e => { document.getElementById("gazeDwellVal").textContent = e.target.value; };
document.getElementById("gazeMargin").oninput = e => { document.getElementById("gazeMarginVal").textContent = Number(e.target.value).toFixed(2); };
document.getElementById("saveGazeBtn").onclick = async () => {
  await fetch("/api/settings", {
    method: "POST", headers: {"Content-Type": "application/json"},
    body: JSON.stringify({
      look_at_mac_ms: parseInt(document.getElementById("gazeDwell").value, 10),
      margin: parseFloat(document.getElementById("gazeMargin").value)
    })
  });
  toast("gazeToast", "Gaze settings saved!");
};

// ---- TAB 5: OWLVATCH ----
async function loadOwl() {
  const st = await fetch("/api/state").then(r => r.json());
  presCfg = st.presence || {};
  document.getElementById("owlEnabledChk").checked = !!presCfg.enabled;
  document.getElementById("owlAwayRange").value = presCfg.away_lock_sec || 15;
  document.getElementById("owlAwayVal").textContent = presCfg.away_lock_sec || 15;
  document.getElementById("owlUnlockLinuxChk").checked = !!presCfg.unlock_linux;
}
document.getElementById("owlAwayRange").oninput = e => { document.getElementById("owlAwayVal").textContent = e.target.value; };
document.getElementById("saveOwlBtn").onclick = async () => {
  await fetch("/api/presence", {
    method: "POST", headers: {"Content-Type": "application/json"},
    body: JSON.stringify({
      enabled: document.getElementById("owlEnabledChk").checked,
      away_lock_sec: parseInt(document.getElementById("owlAwayRange").value, 10),
      unlock_linux: document.getElementById("owlUnlockLinuxChk").checked
    })
  });
  toast("owlToast", "OwlWatch settings saved!");
};
document.getElementById("enrollFaceBtn").onclick = async () => {
  toast("owlToast", "Scanning face (look at camera)...");
  const r = await fetch("/api/enroll-face", { method: "POST", headers: {"Content-Type": "application/json"}, body: JSON.stringify({append: false}) });
  toast("owlToast", r.ok ? "Owner face enrolled!" : "Face scan failed — ensure OwlWatch is ON");
};
document.getElementById("addAngleBtn").onclick = async () => {
  toast("owlToast", "Adding current angle...");
  const r = await fetch("/api/enroll-face", { method: "POST", headers: {"Content-Type": "application/json"}, body: JSON.stringify({append: true}) });
  toast("owlToast", r.ok ? "Angle added to 3D face profile!" : "Failed — ensure OwlWatch is ON");
};

function toast(id, msg) {
  const el = document.getElementById(id);
  el.textContent = msg;
  setTimeout(() => { if (el.textContent === msg) el.textContent = ""; }, 3500);
}
function escapeHtml(s) {
  return String(s).replace(/[&<>"]/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;"}[c]));
}

async function refreshLiveStatus() {
  try {
    const sys = await sysAct("status");
    const ls = sys.live_status || {};
    const dot = document.getElementById("liveDot");
    dot.className = "dot " + (ls.state === "connected" ? "dot-on" : "dot-off");
    if (ls.state === "error") dot.style.background = "var(--danger)";
    else if (ls.state === "waiting") dot.style.background = "#ff9500";
    else dot.style.background = "";
    document.getElementById("liveTitle").textContent = ls.title || "Checking...";
    document.getElementById("liveDetail").textContent = ls.detail || "";
    document.getElementById("liveIP").textContent = ls.lan_ip ? ("LAN IP: " + ls.lan_ip) : "";
  } catch (_) {}
}

loadProfiles();
refreshLiveStatus();
setInterval(refreshLiveStatus, 2000);
</script>
</body>
</html>`
