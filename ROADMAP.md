# lankvm Public Release Roadmap & Checklist

A step-by-step checklist to turn `lankvm` into a polished, secure, open-source Linux ↔ macOS software KVM with native gaze auto-switching.

---

## Phase 1 — Security & Zero-Config Networking
- [x] **TLS encryption & certificate pinning / pairing:** Encrypt all TCP traffic (keystrokes, mouse, clipboard) with TLS 1.3 and a simple pairing flow (auto-generated cert + 6-digit pairing code or SHA-256 fingerprint verification).
- [x] **mDNS / Bonjour auto-discovery:** Advertise `_lankvm._tcp.local` from the Linux server so the macOS client discovers it automatically on the LAN (no manual IP needed, with manual IP fallback).

## Phase 2 — Linux Hardware Reliability
- [x] **USB & Bluetooth hotplugging:** Watch `/dev/input/` via `inotify` so reconnecting a wireless dongle, USB mouse, or Bluetooth keyboard works automatically without restarting the server.
- [x] **Least-privilege Linux permissions:** Ship a `udev` rule + dedicated `input` group setup so the server does not require full `root` privileges.
- [x] **X11 + Wayland clipboard fallback:** Auto-detect `wl-copy`/`wl-paste` (Wayland) or `xclip`/`xsel` (X11) gracefully.

## Phase 3 — Richer Input & Clipboard Experience
- [x] **Bidirectional control (Mac → Linux):** Add macOS `CGEventTap` input capture + Linux `/dev/uinput` virtual keyboard/mouse injection so either machine can act as Server or Client.
- [x] **Image clipboard sync:** Sync PNG images/screenshots in addition to plain UTF-8 text.
- [x] **Extended keyboard support:** ISO/non-US keys, media/volume/brightness keys, and configurable per-key remapping.
- [x] **Optional screen-edge switching:** Support 2D multi-monitor desk layout & edge-based switching (with seamless cursor warping) alongside Hotkey and Gaze switching.
- [x] **OwlWatch & Client Management:** On-device 3D multi-angle face recognition auto-lock/wake, server-side client registry with optional IP pinning, and customizable `Ctrl+Ctrl+[1–9]` shortcuts.

## Phase 4 — Gaze Tracking Polish
- [x] **Live visual calibration meter:** Show a real-time `[Mac <---|---> Linux]` indicator bar during `calibrate-gaze` so users can immediately verify head/eye tracking accuracy.
- [x] **Camera privacy & video-call friendliness:** Add a quick toggle/hotkey to completely release the webcam (turning off the green LED) when joining Zoom/Meet/FaceTime calls.
- [x] **Multi-client / multi-monitor support:** Support 1 server controlling multiple clients or multi-monitor layouts.

## Phase 5 — Native Packaging & macOS Menu Bar App
- [x] **macOS Menu Bar `.app` bundle:** Native menu bar icon showing connection state, active screen (Mac/Linux), Gaze ON/OFF toggle, "Calibrate Gaze", "Launch at Login", and clean macOS Accessibility/Camera permission onboarding.
- [x] **Automated releases & packages:** Set up GitHub Actions + GoReleaser to publish `.deb`, `.rpm`, AUR `PKGBUILD`, and a Homebrew Cask (`brew install --cask ...`).

## Phase 6 — Open-Source Launch
- [x] **Branding, license, and docs:** Rebranded to **OwlKVM**, added MIT `LICENSE`, architecture diagram, setup guides, and troubleshooting docs in `README.md`.
- [x] **Beta release (`v0.1.0-beta.2`):** Published beta release on GitHub (`r4dn3t/OwlKVM`) with pixel-exact Wayland `zwlr_layer_shell_v1` edge barriers, CI, and GoReleaser automation.
