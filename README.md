# 🦉 OwlKVM

> **A fast, native, TLS 1.3 software KVM & Extended Display suite for Linux (Wayland/COSMIC & X11), macOS, and headless Raspberry Pi TTYs — featuring Apple Vision gaze switching, pixel-exact 2D multi-monitor edge crossing, hardware-accelerated Extended Display over LAN, and OwlWatch 3D on-device desk security.**

[![Release](https://img.shields.io/github/v/release/r4dn3t/OwlKVM?include_prereleases&style=flat-square)](https://github.com/r4dn3t/OwlKVM/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg?style=flat-square)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.24%2B-00ADD8?style=flat-square&logo=go)](go.mod)

---

## ✨ Why OwlKVM?

Traditional software KVMs (Barrier, Input-Leap, Synergy) struggle on modern Wayland compositors like **Pop!_OS COSMIC** (where `InputCapture` portals are unavailable), lack headless **Raspberry Pi TTY** support, and don't take advantage of Apple Silicon's on-device **Vision** engine.

**OwlKVM** solves all of these with a single lightweight Go binary + native macOS menu bar app:

- **Works natively on Wayland (COSMIC, GNOME, KDE), X11, macOS, and headless Linux TTYs** via Linux `evdev`/`uinput` and macOS `CoreGraphics`/`CGEventTap`.
- **Bidirectional Server/Client:** Run either Linux *or* macOS as the input server controlling any number of Linux, macOS, or Raspberry Pi clients.
- **👁️ Neural Gaze Studio (macOS):** Uses Apple Vision (`VNDetectFaceLandmarksRequest`) to track continuous head yaw/pitch + pupil offsets and switch screens automatically simply by looking at them — with a futuristic dark-glass live orbital radar HUD.
- **🖥️ 2D Multi-Monitor Desk Layout & Pixel-Exact Wayland Edge-Switching:** Auto-detects all attached monitors (`cosmic-randr`, `xrandr`, DRM, `CGDisplayBounds`, framebuffer), lets you drag-and-drop your real desk geometry with magnetic snapping, uses 1px `zwlr_layer_shell_v1` Wayland edge barriers for zero-drift edge crossing, and smoothly warps the cursor across edges via `/dev/uinput`.
- **📺 Hardware-Accelerated Extended Display over LAN:** Turn any attached Linux monitor into a native macOS extended display — creates a real `CGVirtualDisplay` with exact physical dimensions, native `(Default)` resolution & HiDPI modes, captures in native NV12 via `ScreenCaptureKit`, encodes with Apple VideoToolbox Low-Latency Rate Control over a dedicated TLS 1.3 video socket, and renders fullscreen pinned to the exact target monitor via NVIDIA NVDEC (`max-display-delay=0`) + GTK3 Wayland.
- **🦉 Native Linux & macOS Toolbar Menus:** Pure-Go D-Bus `StatusNotifierItem` Owl tray for Pop!_OS COSMIC, GNOME, and KDE alongside the native macOS menu bar app — control Edge-Switching, Gaze Tracking, OwlWatch, Quick Switch, 2D Desk Layout, and Extend Display from either machine.
- **🦉 OwlWatch (3D Multi-Angle Face Guard):** 100% on-device Apple Vision face recognition (`VNGenerateImageFeaturePrintRequest`). Enroll your face from multiple desk angles (Front, Pop!_OS, Pi) — when you stand up and leave, OwlKVM automatically locks your Mac, locks Linux (`loginctl`), and blanks your Pi TTY. When you return, all displays wake automatically.
- **🔐 Secure & Zero-Config by Default:** TLS 1.3 with auto-generated ECDSA P-256 certificates, SHA-256 fingerprint pinning (`pair` command), mDNS/Bonjour auto-discovery (`_lankvm._tcp.local`), optional server-side IP pinning, and non-root `systemd` + `udev` hardening.
- **📋 Rich Clipboard Sync:** Bidirectional UTF-8 text **and** PNG image/screenshot clipboard sync across Wayland (`wl-clipboard`), X11 (`xclip`/`xsel`), and macOS (`NSPasteboard`).

---

## 🏗️ Architecture

```mermaid
flowchart LR
    subgraph Server["Input Server (Linux evdev OR macOS CGEventTap)"]
        KBD["Keyboard & Mouse"] --> ENG["OwlKVM Server\n(TLS 1.3 + mDNS + 2D Layout)"]
        WARP["/dev/uinput Cursor Warp\n& loginctl Lock/Unlock"] --- ENG
    end

    subgraph Mac["macOS Client / OwlKVM.app"]
        CG["CoreGraphics Input\n& IOKit Keep-Awake"]
        VIS["Apple Vision\n(Gaze Studio + OwlWatch 3D)"]
        HUD["Native Menu Bar\n& Dark-Glass WKWebView HUD"]
    end

    subgraph Pi["Raspberry Pi / Linux Client"]
        UIN["/dev/uinput Virtual\nKeyboard & Mouse (TTY/GUI)"]
    end

    ENG <-->|"TLS 1.3 (Port 24800)\nInput · Clipboard · Layout · DeskActions"| CG
    VIS -->|"Switch / Lock / Wake"| ENG
    ENG <-->|"TLS 1.3"| UIN
```

---

## 🚀 Quick Start

### 1. Build from Source

```bash
git clone https://github.com/r4dn3t/OwlKVM.git
cd OwlKVM

# Build macOS .app bundle + Linux amd64 + Raspberry Pi arm64
make build
```

### 2. Linux Server Setup (Pop!_OS / Ubuntu / Fedora / Arch)

```bash
sudo install -m 0755 bin/owlkvm-linux-amd64 /usr/local/bin/lankvm
sudo mkdir -p /etc/lankvm
sudo cp configs/server.example.yaml /etc/lankvm/server.yaml
# Edit /etc/lankvm/server.yaml and set a strong shared `token`

# Least-privilege input permissions + polkit lock/unlock rule
sudo cp deploy/99-lankvm.rules /etc/udev/rules.d/
sudo cp deploy/50-lankvm.rules /etc/polkit-1/rules.d/
sudo usermod -aG input $USER
sudo udevadm control --reload-rules && sudo udevadm trigger

# Install & start systemd service + native desktop Owl tray
sudo cp deploy/lankvm-server.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now lankvm-server.service
cp deploy/owlkvm-tray.desktop ~/.config/autostart/
```

### 3. macOS Client App (`OwlKVM.app`)

1. Copy `bin/OwlKVM.app` to `/Applications/`.
2. Copy `configs/client.example.yaml` to `~/.config/lankvm/client.yaml` and set the same `token`.
3. Pin the server's TLS 1.3 certificate fingerprint once (auto-discovers via mDNS):
   ```bash
   /Applications/OwlKVM.app/Contents/MacOS/OwlKVM pair -config ~/.config/lankvm/client.yaml
   ```
4. Launch **OwlKVM** from `/Applications/` and grant **Accessibility** (required for input control), **Screen Recording** (optional, for Extended Display), and **Camera** (optional, for Gaze Studio & OwlWatch) in *System Settings → Privacy & Security*.

### 4. Raspberry Pi / Headless Linux Client

```bash
sudo install -m 0755 bin/lankvm-linux-arm64 /usr/local/bin/lankvm
sudo mkdir -p /etc/lankvm
sudo cp configs/client.example.yaml /etc/lankvm/client.yaml
# Set `name: "pi"` and your shared `token`, then pair:
sudo lankvm pair -config /etc/lankvm/client.yaml

sudo cp deploy/lankvm-client.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now lankvm-client.service
```

---

## ⌨️ Hotkeys & Menu Bar Controls

| Shortcut | Action |
| :--- | :--- |
| **Double-tap Right Ctrl** | Cycle to next connected device |
| **Double-tap Right Ctrl + `1`–`9`** | Jump directly to device assigned to slot `1`–`9` (customizable in **Clients & Shortcuts…**) |
| **Double-tap Right Ctrl + `G`** | Toggle **Gaze Tracking** ON/OFF (releases MacBook camera immediately) |
| **Double-tap Right Ctrl + `O`** | Toggle **OwlWatch** (3D Face Auto-Lock) ON/OFF |
| **`Left Ctrl + Left Alt + G`** | Direct Gaze Tracking ON/OFF toggle |

From the **Owl menu bar icon** on macOS, you can open:
- **Calibrate Gaze…** — Live orbital radar, per-screen 1-click calibration, dwell & deadzone tuning.
- **OwlWatch Settings…** — 3-step **3D Multi-Angle Face Scan**, **+ Add Current Angle**, away timeout, and Linux auto-unlock toggle.
- **Clients & Shortcuts…** — Live connected devices, LAN IPs, optional IP pinning, and `Ctrl+Ctrl+[1–9]` slot assignment (saved straight to `server.yaml`).
- **Desk Layout & Edges…** — Drag-and-drop multi-monitor 2D desk arranger with magnetic snapping and Mouse Edge-Switching toggle.
- **Extend Display To ▸ `<Device>` ▸ `<Monitor>`** — Instantly extend your macOS desktop onto any remote Linux monitor at its exact native resolution & physical scale (click **⏹ Stop Extending Display** to disconnect).

---

## 🛠️ Troubleshooting

- **macOS says Accessibility is not granted even when ticked:** Rebuild/sign with a consistent Developer identity (`make build-mac-app` automatically signs with your `Apple Development` cert if present), or run `tccutil reset Accessibility com.owlkvm.app` and re-tick OwlKVM.
- **Linux auto-lock/unlock fails under non-root systemd:** Make sure `deploy/50-lankvm.rules` is installed in `/etc/polkit-1/rules.d/` with your username.
- **macOS Auto-Unlock:** For security, macOS does not permit third-party apps to bypass the lock screen password/Touch ID. OwlWatch locks all screens when you leave, wakes all displays on return, and can optionally unlock Linux (`unlock_linux: true`).
- **Webcam green LED during video calls:** Press **Double-RightCtrl + G** (and **Double-RightCtrl + O** if OwlWatch is on) — OwlKVM completely stops the `AVCaptureSession` so the camera LED turns off immediately.

---

## 📄 License

Released under the [MIT License](LICENSE).
