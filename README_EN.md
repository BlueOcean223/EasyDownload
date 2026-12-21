# EasyDownload

English | [简体中文](README.md)

A simple and easy-to-use desktop video downloader that supports downloading content from multiple platforms including WeChat Channels, Bilibili, Xiaohongshu (RedNote), and Douyin (TikTok China).

## Features

- **Unified Link Downloader (Home)**: Single entry point that automatically detects Bilibili, Douyin, Xiaohongshu, and **WeChat Channels share links (`weixin.qq.com/sph/...`)**, share texts, and bare IDs and renders the matching platform workspace
- **Dual-Track WeChat Channels Download**:
  - **Zero-Cert Share-Link Mode (Recommended)**: Paste WeChat Channels share links directly on the Home screen for anonymous metadata preview, or sign in with a personal Tencent Yuanbao account (live in-app Chrome/Edge QR scan or Cookie / Copy as cURL paste) to download unencrypted H.264/H.265 MP4 videos (with size probing), image carousels, and BGM without installing CA certificates or changing system proxy settings
  - **On-Demand MITM Sniffer & Offline Decryption**: Dedicated WeChat Channels page for browsing capture and multi-bitrate original spec selection; macOS defaults to User Keychain (`login.keychain-db`) single-prompt CA installation with cross-platform orphan detection/cleanup; supports **Global / PAC / Listen-only (`manual`)** proxy modes with automatic Clash/Mihomo/Surge upstream chaining (including PAC coexistence), `proxy_restore.json` crash recovery, and fail-safe `StopProxy` protection against blackholing; includes a live 3-step proxy diagnostics strip and a fast-fail **offline video decryption utility**
- **Bilibili Download**: Supports BV/av IDs, b23 short links, ordinary/festival video URLs, bangumi/PGC (`ep`/`ss`/`md`), space collections/series/medialists, Cheese courses, and Gongfang digital orders with quality and multi-item selection
- **Douyin Download**: Supports Douyin video download and slideshow preview & partial download (comment image extraction via `douyin-open-cli` is temporarily hidden because upstream removed the comment commands; code retained pending observation)
- **Xiaohongshu Download**: Supports downloading videos and image notes from Xiaohongshu
- **Precision Native UI**: Centered top segmented navigation, high-contrast dark & light themes, and a unified platform Account Hub
- **Reliable Downloads**: Built-in queueing, resume support, state persistence, and failed/canceled grouping
- **Local Security Boundary**: Internal API and proxy bind to `127.0.0.1` by default, with token checks for browser-facing routes
- **Installers & In-App Auto-Update**: Ships Windows per-user NSIS installer (no UAC), macOS drag-to-Applications DMG, and signed in-app auto-updates (Ed25519 manifest signature + SHA-256 verification, with automatic fallback to opening the installer in restricted environments)

## Screenshots

### Unified Home (Dark & Light Themes)

| Dark Theme | Light Theme |
| :---: | :---: |
| ![Dark Theme Home](assets/images/home-dark.png) | ![Light Theme Home](assets/images/home-light.png) |

### Supported Platforms Overview
![Supported Platforms Modal](assets/images/supported-platforms.png)

### Bilibili Workspace
![Bilibili Parse Workspace](assets/images/bilibili-parse.png)

### Douyin Workspace (Comment Image Extraction Temporarily Hidden)
![Douyin Parse Workspace Preview](assets/images/douyin-parse.png)

### Unified Download Queue
![Download Queue](assets/images/downloads.png)

### On-Demand WeChat Channels Sniffer
![WeChat Channels Onboarding](assets/images/wechat-channels.png)


## Tech Stack

- **Frontend**: Vue 3 + TypeScript + Naive UI + Tailwind CSS
- **Backend**: Go
- **Desktop Framework**: Wails v2

## Usage

### Unified Link Download (Bilibili / Douyin / Xiaohongshu / WeChat Channels Share Links)

EasyDownload opens directly to the unified **Link Download** home screen:

1. Paste any Bilibili, Douyin, Xiaohongshu, or WeChat Channels link, share text, or bare ID (`BV...`, `b23.tv`, `v.douyin.com`, Douyin `aweme_id`, `xhslink.com`, 24-hex Xiaohongshu note ID, or `weixin.qq.com/sph/...` WeChat Channels share link). The platform badge detects the source automatically.
2. Press Enter or click **Parse** to open the platform-specific workspace:
   - **WeChat Channels (Zero-Cert Direct Download)**: Supports `weixin.qq.com/sph/...` and `channels.weixin.qq.com/finder-preview/pages/sph?id=...` share links. Preview author, cover, and stats anonymously, or sign in with a personal Tencent Yuanbao account (via in-app Chrome/Edge QR scan or manual Cookie / `Copy as cURL` paste in the **Account Hub** or result prompt) to download unencrypted H.264/H.265 MP4 videos, image carousels, and BGM directly without any CA certificate or proxy setup.
   - **Bilibili**: Download videos, multi-P parts, bangumi, collections/playlists, Cheese courses, or Gongfang orders (ZIP or individual files); sign in from the top-right **Account Hub** to unlock 1080P/4K streams.
   - **Douyin**: Preview and download videos and slideshows directly without sign-in, with quality selection and partial album export.
   - **Xiaohongshu**: Parse and download video or image notes directly without sign-in.

### WeChat Channels Sniffer (On-Demand MITM & Offline Decryption)

> For public Channels posts, the zero-cert share-link flow on the Home screen is recommended (and avoids WeChat 4.2 LiteApp grayscale issues). Use this MITM mode when you need browsing capture, multi-bitrate original specs, or videos without share links.

1. Switch to the **WeChat Channels** tab in the top navigation bar.
2. On first visit without a trusted CA certificate, follow the inline 2-step setup: **Install CA Root Certificate → Start Local Proxy**. On macOS, the CA installs into the User Keychain (`login.keychain-db`) with a single native Touch ID / password prompt, and Settings provides orphan-cert detection/cleanup and quick cert-folder access.
3. Choose a **Proxy Mode** under **Settings → WeChat Proxy & Certificate**:
   - **Global (`global`)**: Configures OS HTTP/HTTPS proxy and automatically detects & chains pre-existing proxies such as Clash, Mihomo, or Surge as an ephemeral upstream proxy.
   - **PAC (`pac`)**: Routes only allowlisted Channels page/script domains through EasyDownload while chaining other external traffic to any active upstream proxy (such as Clash/Mihomo) or `DIRECT` (loopback and private LAN hosts always stay `DIRECT`).
   - **Listen-only (`manual`)**: Listens on `127.0.0.1:<port>` without touching OS proxy settings (zero OS prompts — ideal for custom Clash/Surge rules).
4. While the proxy is running, a status capsule appears in the top bar and a live 3-step diagnostics strip (**Traffic Received → Script Injected → Video Captured**) surfaces contextual troubleshooting hints. Browse Channels in the **WeChat PC client** to capture and download decrypted videos, then stop the proxy in one click when finished.
5. Need to decrypt an already-downloaded encrypted file with a `decodeKey`? Use the built-in **Offline Decrypt** utility on the WeChat Channels toolbar (validates the key against the encrypted prefix in memory first for fast failure, then streams into a new non-clobbering `.mp4` without modifying the original file).

> The proxy and internal API bind strictly to `127.0.0.1`. MITM is restricted to `channels.weixin.qq.com`, `res.wx.qq.com`, and `res2.wx.qq.com`; video CDNs and unrelated HTTPS traffic pass through untouched. Pre-change OS proxy settings are backed up atomically to `proxy_restore.json` for automatic crash recovery, and if disabling the OS proxy fails during `StopProxy` (for example, canceling the macOS authorization prompt), EasyDownload keeps the local listener running so network connectivity is never blackholed.

## Download and Security Notes

- Download tasks are handled by a shared queue; tasks above the concurrency limit stay pending instead of being dropped.
- New task state is stored as `downloads.v2.json` under the app data directory. Ordinary URL, WeChat, Bilibili, Douyin, and Xiaohongshu tasks can all recover from persisted `PlatformData`. The legacy `downloads.json` is not imported or modified; the Downloads page shows a one-time preservation and rollback notice.
- Personal Tencent Yuanbao credentials retain only `hy_user`, `hy_token`, and `hy_source` inside the OS keyring (or encrypted fallback file), are sent exclusively to Yuanbao's parse endpoint (never to WeChat Channels or CDNs), and are never exposed back to the frontend.
- The image proxy blocks localhost, private, link-local, metadata-style and other unsafe addresses to avoid internal network probing.
- See [WeChat Channels Detection & Download Architecture](docs/wechat-channels-download-principle.md) and [Security Boundary and Download Reliability](docs/security-and-download-reliability.md) for implementation details.

## Development

### Requirements

- Go 1.23+
- Node.js 20+
- Wails CLI v2.11.0

### Install Wails CLI

```bash
go install github.com/wailsapp/wails/v2/cmd/wails@v2.11.0
```

### Development Mode

```bash
wails dev
```

### Build & Installers

```bash
wails build
```

Build output is located in the `build/bin/` directory:

- **Windows NSIS Installer**: Run `wails build -platform windows/amd64 -nsis` (per-user installation by default, supporting UAC-free silent in-app updates)
- **macOS DMG Installer**: Run `wails build -platform darwin/universal`, then:

```bash
bash scripts/build-macos-dmg.sh build/bin/EasyDownload.app EasyDownload-macos-universal.dmg
```

### Auto-Update Signing Key Setup (Maintainers)

The GitHub Actions release workflow uses `cmd/update-tool` to generate and sign `latest.json` / `latest.json.sig` with Ed25519 and embeds the derived public key into release builds:

```bash
go run ./cmd/update-tool keygen
```

Save the generated `UPDATE_SIGNING_KEY` in GitHub **Settings → Secrets and variables → Actions → New repository secret** to enable verified one-click auto-updates.

### Settings / Wails binding contract

User settings are read and written only through `GetSettings` / `UpdateSettings`; `GetAppInfo` returns runtime metadata only. After changing backend bindings, run:

```bash
go run github.com/wailsapp/wails/v2/cmd/wails@v2.11.0 generate module -nocolour
git diff --exit-code -- frontend/wailsjs
```

Do not hand-edit `frontend/wailsjs/`. `frontend/settings-bindings.denylist.txt` and the frontend tests prevent removed field-level settings bindings from being reintroduced.

`UpdateSettings` is transactional: critical runtime effects are rolled back when commit fails; changing `proxyPort` or `proxyMode` of a running proxy returns `restartRequirements(scope=proxy)` so the proxy can be stopped and started explicitly; best-effort synchronization failures do not undo durable settings and are returned through `warnings`. Frontend callers must surface both `warnings` and `restartRequirements`.

## Project Structure

```text
EasyDownload/
├── main.go                     # Entry point and headless updater helper dispatch
├── app.go                      # Wails application boundary and service wiring
├── app_wechat_yuanbao.go       # WeChat Channels zero-cert Yuanbao parsing, QR login & offline decrypt RPCs
├── cmd/
│   └── update-tool/            # Ed25519 keygen, release manifest, and signing CLI
├── internal/
│   ├── api/                    # Loopback internal API and SSRF-safe media proxies
│   ├── config/                 # Atomic configuration persistence
│   ├── detection/              # Bounded revisioned detection store and adapters
│   ├── download/               # v2 download manager, shared Fetch, platform adapters
│   ├── infra/                  # Logger, FFmpeg, secure credentials, douyin-open-cli
│   ├── platformfix/            # OS-specific compatibility fixes
│   ├── proxy/                  # Loopback MITM proxy, CA certs, system proxy
│   ├── settings/               # Transactional settings validation and effects
│   ├── tray/                   # System tray and desktop notifications
│   ├── updater/                # Signed in-app auto-updater and atomic swap helper
│   ├── utils/                  # Shared helpers (atomic writes, ZIP, safe open)
│   └── version/                # Single build-time version and update public key
├── frontend/
│   ├── src/
│   │   ├── views/              # Top-level views (Home / WechatChannels / Downloads / Settings)
│   │   ├── components/         # Shared UI components and platform/ workspaces
│   │   ├── stores/             # Pinia stores and Wails DTO normalization boundaries
│   │   ├── router/             # Vue Router definitions
│   │   ├── theme/              # Naive UI dark/light theme overrides
│   │   ├── utils/              # Platform detection, feature flags, error helpers
│   │   ├── composables/        # Reusable Vue composables
│   │   └── types/              # TypeScript domain types
│   └── wailsjs/                # Wails-generated bindings (do not hand-edit)
├── scripts/                    # Packaging scripts (e.g. macOS DMG builder)
├── docs/                       # Platform architecture and security/reliability docs
└── build/                      # Installer templates (Windows NSIS) and build output
```

## Disclaimer

This project is for learning and technical research purposes only. Please comply with relevant laws and regulations and respect the rights of content creators. Downloaded content is for personal learning use only and should not be used for commercial purposes or illegal distribution.

## License

[MIT](LICENSE)
