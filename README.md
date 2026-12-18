# megavolt

A lightweight, high-performance native desktop GUI download client for MEGA (`mega.nz`) and MegaCrypter, built in Go with a pure native GTK4 interface (zero WebKit, zero JVM, zero Electron, zero external Go dependencies).

> **Important:** Use `megavolt` only in compliance with [MEGA's Terms of Service](https://mega.io/terms) and applicable copyright laws.

---

## Features

- **Pure Native GTK4 Desktop GUI**
  - Single-process GPU-accelerated GTK4 application with native folder-picker dialogs (`GtkFileDialog` / XDG desktop portal), kinetic scrolling, and dirty-checked in-place row updates.
- **Persistent Download Tracking + Pause / Resume**
  - Tracks all active, paused, queued, quota-waiting, completed, and failed downloads in `~/.config/megavolt/downloads.json`.
  - Per-item and global **Pause / Resume / Retry / Remove**, plus crash-safe `.mvpart` + `.mvstate` chunk resumption.
  - Set and persist your **Default Download Folder** directly from the status strip or Settings.
- **Quota Limit Notification → VPN Switch → Auto-Resume**
  - When MEGA returns a bandwidth quota limit (`HTTP 509` or `-17 EOVERQUOTA`), `megavolt`:
    1. Cleanly pauses active downloads into `quota_wait` (preserving completed chunks).
    2. Displays an alert banner in the UI and sends a native OS desktop notification (`notify-send`) showing the blocked IP.
    3. Polls your public IP periodically (or immediately via **Check IP Now**).
    4. As soon as you switch VPN servers and a new IP is detected, automatically notifies you and resumes all waiting downloads!
- **Password-Protected Links & Folder Selection**
  - Native MEGA `#P!` / `/P!` links (files & folders, Algorithm 1 & 2, `PBKDF2-HMAC-SHA512` + `HMAC-SHA256`) with automatic password prompt modal.
  - MegaCrypter password-protected links (`PBKDF2-HMAC-SHA256` + `AES-256-CBC-PKCS7`).
  - Interactive folder file picker modal to filter and select which files inside a MEGA folder to download.
- **High-Performance Streaming Engine**
  - Parallel HTTP range workers, in-flight `AES-128-CTR` decryption, in-flight `CBC-MAC` verification, positional `WriteAt` I/O, and live shared speed limiting.

---

## Building & Running (Nix Flakes)

```bash
cd megavolt

# Build & run with Nix
nix --extra-experimental-features 'nix-command flakes' run .

# Or build binary into ./result/bin/megavolt
nix --extra-experimental-features 'nix-command flakes' build .

# Or enter dev shell and build locally
nix --extra-experimental-features 'nix-command flakes' develop
go build -ldflags="-s -w" -o megavolt ./cmd/megavolt
./megavolt
```

### Launch Options
```bash
./megavolt                       # Launch native GTK4 desktop window
./megavolt --config-dir /path    # Override ~/.config/megavolt
./megavolt --version             # Print version
```
