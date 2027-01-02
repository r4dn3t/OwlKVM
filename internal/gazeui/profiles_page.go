package gazeui

import (
	"encoding/json"
	"net/http"

	"lankvm/internal/config"
)

// SetProfilesCallbacks attaches profile store getters/appliers for the /profiles HUD.
func (s *Server) SetProfilesCallbacks(getFn func() config.ProfileStore, applyFn func(config.ProfileStore) error) {
	s.mu.Lock()
	s.getProfiles = getFn
	s.applyProfiles = applyFn
	s.mu.Unlock()
}

func (s *Server) handleProfilesPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(profilesHTML))
}

func (s *Server) handleProfilesAPI(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	fn := s.getProfiles
	s.mu.Unlock()
	var st config.ProfileStore
	if fn != nil {
		st = fn()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}

func (s *Server) handleProfilesSaveAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var st config.ProfileStore
	if err := json.NewDecoder(r.Body).Decode(&st); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	fn := s.applyProfiles
	s.mu.Unlock()
	if fn != nil {
		if err := fn(st); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

const profilesHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8"/>
<title>OwlKVM — Profiles &amp; Role</title>
<style>
  :root {
    --bg: #070b14;
    --panel: rgba(15, 23, 42, 0.85);
    --border: rgba(56, 189, 248, 0.22);
    --accent: #38bdf8;
    --accent2: #a855f7;
    --ok: #34d399;
    --warn: #fbbf24;
    --danger: #f87171;
    --text: #e2e8f0;
    --muted: #94a3b8;
  }
  * { box-sizing: border-box; font-family: -apple-system, BlinkMacSystemFont, "SF Pro Display", Inter, sans-serif; }
  body {
    margin: 0; padding: 20px; background: radial-gradient(circle at 20% 0%, #0f1c38, var(--bg) 60%);
    color: var(--text); min-height: 100vh;
  }
  .header { display: flex; align-items: center; justify-content: space-between; margin-bottom: 18px; }
  .title { font-size: 18px; font-weight: 700; letter-spacing: 0.4px; color: #f8fafc; }
  .badge { font-size: 11px; padding: 4px 10px; border-radius: 999px; background: rgba(56,189,248,0.16); color: var(--accent); border: 1px solid var(--border); }
  .grid { display: grid; grid-template-columns: 270px 1fr; gap: 16px; }
  .card { background: var(--panel); border: 1px solid var(--border); border-radius: 14px; padding: 16px; backdrop-filter: blur(12px); }
  .prof-list { display: flex; flex-direction: column; gap: 8px; }
  .prof-item {
    padding: 10px 12px; border-radius: 10px; border: 1px solid rgba(148,163,184,0.18);
    background: rgba(15,23,42,0.6); cursor: pointer; transition: border-color 0.15s, background 0.15s;
  }
  .prof-item.selected { border-color: var(--accent); background: rgba(56,189,248,0.12); }
  .prof-name { font-weight: 600; font-size: 13px; display: flex; align-items: center; justify-content: space-between; gap: 6px; }
  .prof-meta { font-size: 11px; color: var(--muted); margin-top: 4px; display: flex; align-items: center; gap: 6px; }
  .pill { font-size: 10px; font-weight: 700; padding: 2px 7px; border-radius: 999px; text-transform: uppercase; }
  .pill-server { background: rgba(168,85,247,0.2); color: #d8b4fe; border: 1px solid rgba(168,85,247,0.4); }
  .pill-client { background: rgba(56,189,248,0.2); color: #7dd3fc; border: 1px solid rgba(56,189,248,0.4); }
  .pill-active { background: rgba(52,211,153,0.2); color: var(--ok); border: 1px solid rgba(52,211,153,0.4); }
  .field { margin-bottom: 12px; }
  label { display: block; font-size: 11px; color: var(--muted); margin-bottom: 5px; text-transform: uppercase; letter-spacing: 0.5px; }
  input[type=text], input[type=password], select {
    width: 100%; padding: 9px 11px; border-radius: 8px; border: 1px solid rgba(148,163,184,0.25);
    background: rgba(2,6,23,0.7); color: var(--text); font-size: 13px; outline: none;
  }
  input:focus, select:focus { border-color: var(--accent); }
  .role-toggle { display: grid; grid-template-columns: 1fr 1fr; gap: 10px; margin-bottom: 14px; }
  .role-btn {
    padding: 12px; border-radius: 10px; border: 1px solid rgba(148,163,184,0.25);
    background: rgba(2,6,23,0.6); color: var(--text); cursor: pointer; text-align: left;
  }
  .role-btn.active { border-color: var(--accent); background: rgba(56,189,248,0.14); }
  .role-btn.server-active { border-color: var(--accent2); background: rgba(168,85,247,0.16); }
  .role-title { font-weight: 700; font-size: 13px; }
  .role-sub { font-size: 11px; color: var(--muted); margin-top: 3px; }
  .row { display: flex; gap: 8px; align-items: center; }
  .btn {
    padding: 9px 14px; border-radius: 9px; border: 1px solid var(--border);
    background: rgba(56,189,248,0.16); color: #e0f2fe; font-weight: 600; font-size: 12px; cursor: pointer;
  }
  .btn:hover { background: rgba(56,189,248,0.26); }
  .btn-primary { background: linear-gradient(135deg, #0284c7, #7c3aed); border: none; color: #fff; }
  .btn-danger { background: rgba(248,113,113,0.14); border-color: rgba(248,113,113,0.4); color: #fecaca; }
  .hint { font-size: 11px; color: var(--muted); margin-top: 4px; }
  .status { font-size: 12px; color: var(--ok); min-height: 18px; margin-top: 10px; }
  .chk { display: flex; align-items: center; gap: 8px; font-size: 12px; color: var(--text); margin: 6px 0; cursor: pointer; }
</style>
</head>
<body>
  <div class="header">
    <div class="title">🦉 OwlKVM // Profiles &amp; Role</div>
    <div class="badge" id="activeBadge">Loading...</div>
  </div>
  <div class="grid">
    <div class="card">
      <div class="row" style="justify-content:space-between;margin-bottom:10px;">
        <span style="font-size:12px;font-weight:700;color:var(--muted);">PROFILES</span>
        <button class="btn" id="newBtn">+ New</button>
      </div>
      <div class="prof-list" id="profList"></div>
    </div>
    <div class="card" id="editor">
      <div class="field">
        <label>Profile Name</label>
        <input type="text" id="pName" placeholder="e.g. Mac-to-Mac Studio"/>
      </div>
      <label>Computer Role</label>
      <div class="role-toggle">
        <button type="button" class="role-btn" id="roleClient">
          <div class="role-title">💻 Client Mode</div>
          <div class="role-sub">Controlled by another Mac or Linux Server</div>
        </button>
        <button type="button" class="role-btn" id="roleServer">
          <div class="role-title">🖥️ Server Mode</div>
          <div class="role-sub">This Mac controls other Macs, Linux, or Pi</div>
        </button>
      </div>
      <div class="field">
        <label>Device Name (on LAN)</label>
        <input type="text" id="pDevice" placeholder="e.g. macbook-pro"/>
      </div>
      <div class="field" id="serverAddrWrap">
        <label>Server Address (Client Mode)</label>
        <input type="text" id="pServerAddr" placeholder="Leave blank for automatic mDNS discovery (or 10.10.20.50:24800)"/>
        <div class="hint">Tip: Leave empty to auto-discover another OwlKVM Mac/Linux Server on the same Wi-Fi/LAN!</div>
      </div>
      <div class="field" id="listenAddrWrap" style="display:none;">
        <label>Listen Address (Server Mode)</label>
        <input type="text" id="pListenAddr" placeholder="0.0.0.0:24800"/>
        <div class="hint">Other Macs, Linux PCs, or Raspberry Pis connect to this Mac's IP on port 24800 (auto-advertised via Bonjour/mDNS).</div>
      </div>
      <div class="field">
        <label>Shared Secret Token</label>
        <div class="row">
          <input type="text" id="pToken" placeholder="Same token on both machines"/>
          <button type="button" class="btn" id="genTokBtn">Generate</button>
          <button type="button" class="btn" id="copyTokBtn">Copy</button>
        </div>
      </div>
      <label class="chk"><input type="checkbox" id="pTLS"/> Enable TLS 1.3 Encryption (recommended)</label>
      <label class="chk" id="tofuWrap"><input type="checkbox" id="pTOFU"/> Trust Server Certificate on First Use (TOFU)</label>
      <label class="chk" id="edgeWrap" style="display:none;"><input type="checkbox" id="pEdge"/> Enable 2D Mouse Edge-Switching (Server)</label>

      <div class="row" style="margin-top:16px;justify-content:space-between;">
        <div class="row">
          <button type="button" class="btn btn-primary" id="activateBtn">⚡ Save &amp; Activate Live</button>
          <button type="button" class="btn" id="saveBtn">Save Only</button>
        </div>
        <button type="button" class="btn btn-danger" id="delBtn">Delete</button>
      </div>
      <div class="status" id="statusMsg"></div>
    </div>
  </div>
<script>
let store = { active_profile: "", profiles: [] };
let selId = "";

function curProfile() {
  return store.profiles.find(p => p.id === selId) || store.profiles[0];
}

function renderList() {
  const list = document.getElementById("profList");
  list.innerHTML = "";
  const active = store.profiles.find(p => p.id === store.active_profile);
  document.getElementById("activeBadge").textContent = active
    ? ("ACTIVE: " + active.role.toUpperCase() + " · " + active.name)
    : "No Active Profile";

  store.profiles.forEach(p => {
    const div = document.createElement("div");
    div.className = "prof-item" + (p.id === selId ? " selected" : "");
    const isAct = p.id === store.active_profile;
    div.innerHTML =
      '<div class="prof-name"><span>' + escapeHtml(p.name || p.id) + '</span>' +
      (isAct ? '<span class="pill pill-active">ACTIVE</span>' : '') + '</div>' +
      '<div class="prof-meta"><span class="pill ' + (p.role === "server" ? "pill-server" : "pill-client") + '">' +
      p.role + '</span><span>' + escapeHtml(p.role === "server" ? (p.listen_addr || ":24800") : (p.server_addr || "mDNS auto")) + '</span></div>';
    div.onclick = () => { selId = p.id; renderList(); renderEditor(); };
    list.appendChild(div);
  });
}

function renderEditor() {
  const p = curProfile();
  if (!p) return;
  selId = p.id;
  document.getElementById("pName").value = p.name || "";
  document.getElementById("pDevice").value = p.device_name || "";
  document.getElementById("pServerAddr").value = p.server_addr || "";
  document.getElementById("pListenAddr").value = p.listen_addr || "0.0.0.0:24800";
  document.getElementById("pToken").value = p.token || "";
  document.getElementById("pTLS").checked = p.tls_enabled !== false;
  document.getElementById("pTOFU").checked = p.trust_on_first_use !== false;
  document.getElementById("pEdge").checked = p.edge_enabled !== false;
  updateRoleUI(p.role || "client");
}

function updateRoleUI(role) {
  const isSrv = role === "server";
  document.getElementById("roleClient").className = "role-btn" + (!isSrv ? " active" : "");
  document.getElementById("roleServer").className = "role-btn" + (isSrv ? " server-active" : "");
  document.getElementById("serverAddrWrap").style.display = isSrv ? "none" : "block";
  document.getElementById("listenAddrWrap").style.display = isSrv ? "block" : "none";
  document.getElementById("tofuWrap").style.display = isSrv ? "none" : "flex";
  document.getElementById("edgeWrap").style.display = isSrv ? "flex" : "none";
}

function pullEditor() {
  const p = curProfile();
  if (!p) return;
  p.name = document.getElementById("pName").value.trim() || "Profile";
  p.device_name = document.getElementById("pDevice").value.trim() || "mac";
  p.server_addr = document.getElementById("pServerAddr").value.trim();
  p.listen_addr = document.getElementById("pListenAddr").value.trim() || "0.0.0.0:24800";
  p.token = document.getElementById("pToken").value.trim();
  p.tls_enabled = document.getElementById("pTLS").checked;
  p.trust_on_first_use = document.getElementById("pTOFU").checked;
  p.edge_enabled = document.getElementById("pEdge").checked;
}

document.getElementById("roleClient").onclick = () => { const p = curProfile(); if (p) { p.role = "client"; updateRoleUI("client"); renderList(); } };
document.getElementById("roleServer").onclick = () => { const p = curProfile(); if (p) { p.role = "server"; updateRoleUI("server"); renderList(); } };

document.getElementById("newBtn").onclick = () => {
  const id = "prof-" + Math.random().toString(36).slice(2, 8);
  const existing = curProfile();
  store.profiles.push({
    id, name: "New Profile", role: "client", device_name: "mac-2",
    server_addr: "", listen_addr: "0.0.0.0:24800",
    token: existing ? existing.token : "", tls_enabled: true, trust_on_first_use: true, edge_enabled: true
  });
  selId = id;
  renderList();
  renderEditor();
};

document.getElementById("genTokBtn").onclick = () => {
  const arr = new Uint8Array(16);
  crypto.getRandomValues(arr);
  document.getElementById("pToken").value = Array.from(arr, b => b.toString(16).padStart(2, "0")).join("");
};
document.getElementById("copyTokBtn").onclick = () => {
  navigator.clipboard.writeText(document.getElementById("pToken").value);
  setStatus("Token copied to clipboard!");
};

async function persist(activate) {
  pullEditor();
  if (activate) store.active_profile = selId;
  setStatus(activate ? "Switching profile live..." : "Saving...");
  const r = await fetch("/api/profiles/save", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(store)
  });
  if (!r.ok) {
    setStatus("Error: " + await r.text(), true);
    return;
  }
  renderList();
  setStatus(activate ? "Profile activated live!" : "Saved!");
}

document.getElementById("activateBtn").onclick = () => persist(true);
document.getElementById("saveBtn").onclick = () => persist(false);
document.getElementById("delBtn").onclick = () => {
  if (store.profiles.length <= 1) { setStatus("Cannot delete the last profile.", true); return; }
  store.profiles = store.profiles.filter(p => p.id !== selId);
  if (store.active_profile === selId) store.active_profile = store.profiles[0].id;
  selId = store.profiles[0].id;
  renderList();
  renderEditor();
  persist(false);
};

function setStatus(msg, isErr) {
  const el = document.getElementById("statusMsg");
  el.style.color = isErr ? "#f87171" : "#34d399";
  el.textContent = msg;
}
function escapeHtml(s) {
  return String(s).replace(/[&<>"]/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;"}[c]));
}

fetch("/api/profiles").then(r => r.json()).then(data => {
  store = data;
  selId = store.active_profile || (store.profiles[0] && store.profiles[0].id) || "";
  renderList();
  renderEditor();
});
</script>
</body>
</html>`
