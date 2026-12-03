<div align="center">
  <img src="assets/icons/mywa.svg" alt="myWA Logo" width="84" height="84">
  <h1>myWA — Personal WhatsApp Daily Greeting Sender</h1>
  <p>
    A lightweight, single-binary, portable Go desktop-web app for sending personalized daily WhatsApp greetings (text + image) with human-like pacing, Gemini AI daily illustrations, and zero external dependencies.
  </p>

  <p>
    <a href="https://crysanthus.github.io/myWA/"><img src="https://img.shields.io/badge/Website-myWA%20Promo%20Page-16804b?style=flat" alt="Promotional Website"></a>
    <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.23+-00ADD8?style=flat&logo=go" alt="Go Version"></a>
    <img src="https://img.shields.io/badge/Build-Pure%20Go%20(CGO__ENABLED%3D0)-emerald?style=flat" alt="Pure Go">
    <img src="https://img.shields.io/badge/Binary%20Size-~19%20MB-blue?style=flat" alt="Binary Size">
    <img src="https://img.shields.io/badge/Platforms-Linux%20%7C%20Windows%20%7C%20macOS-lightgrey?style=flat" alt="Cross-Platform">
    <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-purple?style=flat" alt="License: MIT"></a>
  </p>
  <p>
    <a href="https://crysanthus.github.io/myWA/"><strong>Visit the Promotional Website &rarr;</strong></a>
  </p>
</div>

---

## 🎨 Promotional Brochure & App Preview

<p align="center">
  <a href="docs/assets/mywa-cartoon-brochure.png">
    <img src="docs/assets/mywa-cartoon-brochure.png" alt="myWA Hi-Def Cartoon Promotional Brochure" width="460">
  </a>
</p>

<table>
  <tr>
    <td align="center" width="50%">
      <strong>Compose &amp; Send (Dark Mode)</strong><br>
      <sub>Collapsible cards, Gemini AI daily image, spintax &amp; live preview</sub>
      <br><br>
      <img src="docs/screenshots/compose-dark.png" alt="myWA Compose & Send Dark Mode">
    </td>
    <td align="center" width="50%">
      <strong>Lists &amp; Contacts (Light Mode)</strong><br>
      <sub>Contact avatars, custom <code>{{name}}</code> salutations &amp; CSV sync</sub>
      <br><br>
      <img src="docs/screenshots/lists-light.png" alt="myWA Lists & Contacts Light Mode">
    </td>
  </tr>
  <tr>
    <td colspan="2" align="center">
      <strong>Built-in Quick Guide &amp; Help Brochure</strong><br>
      <img src="docs/screenshots/help-brochure.png" alt="myWA Help Brochure Modal" width="760">
    </td>
  </tr>
</table>

---

## 🚀 Key Features

* **🔗 Native WhatsApp Linked Device (`whatsmeow`):**
  * Scan a QR code once inside **Settings** — no fragile browser automation, no DOM selectors breaking when WhatsApp Web updates.
  * Automatically fetches and caches **WhatsApp contact & group profile photos** on disk (`data/avatars/`) with colorful initials fallbacks.
* **👥 Smart Lists & Multi-Search Picker:**
  * Organize recipients into custom lists (**Friends**, **Work**, **Family**, etc.) or import/export via CSV.
  * **Multi-Search WhatsApp Picker:** Search for one friend, check them, search again for another friend or group — selections persist in a removable chip bar until you add everyone at once.
  * Per-contact **custom salutations** (`{{name}}`) so formal names like *"Dr. Rao"* or *"Uncle Raj"* become *"Dr. Rao"* or *"Uncle"*, with `"everyone"` default for groups.
* **✨ Personalization & Spintax Engine:**
  * Variables: `{{name}}`, `{{full_name}}`, `{{day}}`, `{{date}}`.
  * Inline variation syntax: `{Good morning|Happy {{day}}|Warm wishes} {{name}}!` picks a fresh opener per recipient.
  * Pre-send **Recipient Preview** flags contacts already messaged today to prevent accidental double-sends.
* **🎨 Greeting Images (2 Flexible Modes):**
  * **Gemini AI Daily Mode:** Add your Google AI Studio API key (`https://aistudio.google.com/apikey`) to generate & cache **one illustration per day** (with an optional **Regenerate** button).
  * **Zero-Friction `Ctrl+V` Paste:** Copy any image directly from `gemini.google.com` and press `Ctrl+V` (or drag & drop) into **Compose**.
* **🛡️ Anti-Lock Pacing & Live Queue Controls:**
  * Randomized inter-message delays (default `18–45s`), batch cool-down pauses (`2–4m` every `10` messages), simulated typing presence (`2–5s`), and optional shuffle.
  * Real-time **Server-Sent Events (SSE)** progress bar with countdown timer, **Pause / Resume / Abort**, and one-click **Retry Failed**.
* **🧳 Portable Mode & Clean Browser Lifecycle:**
  * Stores `session.db`, `mywa.db`, `media/`, and `avatars/` inside `./data/` next to the executable (override with `--data`).
  * Binds strictly to `127.0.0.1` with a per-run CSRF token (`X-MyWA-Token`).
  * Closing the last `myWA` browser tab automatically shuts down the background process after a 4-second refresh grace period (use `--keep-alive` to keep running).

---

## 📊 Technical Specifications

| Metric | Specification |
| :--- | :--- |
| **Runtime Footprint** | **~20–30 MB RAM**, zero external runtime dependencies |
| **Binary Size** | **~19 MB** static executable (`CGO_ENABLED=0`, embedded Web UI & SVG sprite) |
| **Backend Stack** | Go 1.23+, `go.mau.fi/whatsmeow`, `modernc.org/sqlite` (pure Go SQLite) |
| **Frontend Stack** | Vanilla HTML5 / CSS3 (`light-dark()`, native `<dialog>`, `<details>`) + JS + SSE |
| **Security** | Loopback-only (`127.0.0.1`) + `Host` check + per-run `X-MyWA-Token` header |

---

## 📦 Installation & Quick Start

### 🐧 Linux (Ubuntu / GNOME & Desktop)
```bash
# Install into ~/.local/share/mywa with App Launcher icon & .desktop entry
./install/install-linux.sh

# Or keep launcher pointing directly at dist/mywa-linux-amd64 (preserves dist/data/)
./install/install-linux.sh --in-place
```
Or run the standalone binary directly:
```bash
./dist/mywa-linux-amd64
```

### 🪟 Windows
`dist/mywa-windows-amd64.exe` embeds the multi-resolution `.ico` directly inside the `.exe` and launches cleanly as a GUI app (no black console window).
- Double-click **`install\Install-myWA-Windows.bat`** (or run `install\install-windows.ps1`) to install to `%LOCALAPPDATA%\myWA\myWA.exe` with Start Menu and Desktop shortcuts.

### 🍎 macOS
`dist/myWA-macos-arm64.app` (Apple Silicon) and `dist/myWA-macos-amd64.app` (Intel) are complete `.app` bundles with `AppIcon.icns`.
```bash
./install/install-macos.sh           # Installs to ~/Applications/myWA.app
./install/install-macos.sh --system  # Installs to /Applications/myWA.app
```

### 🔐 Verifying Downloads & First Launch (Unsigned Open-Source Builds)

GitHub Releases are compiled directly from public source via GitHub Actions with `SHA256SUMS.txt` and cryptographic **GitHub Build Provenance Attestations**:

```bash
# 1. Verify SHA-256 checksum
sha256sum -c SHA256SUMS.txt

# 2. Verify GitHub Actions build provenance (requires GitHub CLI `gh`)
gh attestation verify mywa-linux-amd64.tar.gz --owner crysanthus
```

Because `myWA` is free open-source software without a paid commercial code-signing certificate:
- **Windows:** If SmartScreen shows *"Windows protected your PC"*, click **More info** → **Run anyway**.
- **macOS:** If Gatekeeper blocks `myWA.app`, open **System Settings → Privacy & Security → Open Anyway**, or run `xattr -dr com.apple.quarantine myWA.app`.

### CLI Flags

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--port` | `8765` | Localhost HTTP port |
| `--data` | `./data` | Override portable data directory |
| `--no-open` | `false` | Do not open browser automatically on launch |
| `--keep-alive` | `false` | Keep process running after all browser tabs close |
| `--debug` | `false` | Enable verbose `whatsmeow` protocol debug tracing to stdout and Settings |

---

## 🔨 Building from Source

Requires **Go 1.23+** (pure Go, `CGO_ENABLED=0` — no C compiler needed for cross-compilation):

```bash
# Run unit tests & vet
make test
make vet

# Build host binary -> dist/mywa
make build

# Generate icons, Windows .syso resource, all OS binaries & macOS .app bundles -> dist/
./build.sh
```

---

## 📁 Project Structure

```
myWA/
├── cmd/mywa/
│   ├── main.go                    # CLI flags, single-instance check, portable data dir, shutdown
│   └── rsrc_windows_amd64.syso    # Embedded Windows .ico resource
├── internal/
│   ├── db/                        # Pure-Go SQLite store (lists, members, templates, logs, settings)
│   ├── gemini/                    # Gemini REST API daily image generator & cache
│   ├── scheduler/                 # Anti-lock pacing queue, pause/resume/abort, SSE snapshots
│   ├── template/                  # {{name}}, {{full_name}}, {{day}}, {{date}} & spintax engine
│   ├── wa/                        # whatsmeow session manager, thumbnails & cached avatar fetcher
│   └── web/                       # Localhost HTTP/SSE server + go:embed static UI
│       └── static/                # index.html (inline SVG sprite & Help Brochure), styles.css, app.js
├── tools/genicons/                # Pure-Go renderer producing PNG, .ico, .icns & .svg icons
├── install/                       # Linux, Windows & macOS install/uninstall scripts
├── assets/icons/                  # Generated platform icons & dark-chocolate.svg
├── docs/                          # GitHub Pages promo website, cartoon brochure & screenshots
├── build.sh & Makefile            # Cross-platform CGO_ENABLED=0 build pipeline
├── LICENSE                        # MIT License
└── THIRD_PARTY_LICENSES.md        # Open-source dependency attributions
```

---

## 🍫 Support & Donate

<p align="left">
  <img src="assets/icons/dark-chocolate.svg" alt="Funny Dark Chocolate Bar" width="48" height="48" align="left" hspace="12">
  No subscriptions, no ads, no tracking. If <strong>myWA</strong> brightens your mornings and saves you time, buy me a <strong>Dark Chocolate Bar</strong>!
</p>
<br clear="left">

[![Buy me a Dark Chocolate Bar](https://img.shields.io/badge/Buy%20me%20a%20Dark%20Chocolate%20Bar-PayPal-0070BA?style=for-the-badge&logo=paypal)](https://www.paypal.com/donate/?business=A6ARG7UGPSFD2&no_recurring=0&item_name=Buy+me+a+Dark+Chocolate+Bar+for+myWA%21&currency_code=USD)

---

## 📄 License & Responsible Use

&copy; 2026 | [crysanthus@gmail.com](mailto:crysanthus@gmail.com) | Built with Google Gemini. Distributed under the **MIT License** — see [LICENSE](LICENSE) and [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).

> **Personal Use Disclaimer:** `myWA` is built strictly for personal greetings to people who know you. Automated messaging on personal WhatsApp accounts is subject to WhatsApp's Terms of Service — keep daily volumes modest and delays conservative.
