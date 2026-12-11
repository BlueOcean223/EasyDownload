# CLAUDE.md

Read and follow `AGENTS.md` before making changes. `AGENTS.md` is the authoritative source for repository-wide commands, generated-file rules, validation gates, coding conventions, documentation expectations, and pull-request guidance. Read `CONTEXT.md` before changing task lifecycle, persistence, settings, detection, updater, or Wails-boundary semantics.

## Current Architecture

EasyDownload is a Wails v2.11.0 desktop application using Go 1.23.x and a Vue 3 + TypeScript frontend on Node.js 20.

### Application Boundary

- `main.go` dispatches headless updater helper CLI modes (`--apply-update` / `--cleanup-update`) via `updater.HandleHelperCLI` before configuring and starting Wails (frameless on Windows, `TitleBarHiddenInset` on macOS).
- `app.go` composes backend services and exposes the Wails-bound application API.
- Frontend RPCs are generated into `frontend/wailsjs/`. Never edit those files manually.
- The frontend uses a unified 4-tab layout (`Home.vue`, `WechatChannels.vue`, `Downloads.vue`, `Settings.vue`), with platform workspaces under `frontend/src/components/platform/` (`BilibiliResult.vue`, `DouyinResult.vue`, `XiaohongshuResult.vue`), Naive UI theme overrides in `frontend/src/theme/naive.ts`, and feature flags in `frontend/src/utils/features.ts`.
- `frontend/src/stores/app.ts` (settings, downloads, detection) and `frontend/src/stores/updater.ts` (revisioned updater state) are the primary Wails DTO normalization boundaries; `frontend/src/stores/accounts.ts` manages Account Hub status with request-sequence fencing.
- `frontend/settings-bindings.denylist.txt` and `frontend/src/settings-bindings.test.ts` lock reviewed settings, detection, download, and updater fields, types, optionality, and key RPC signatures.
- Douyin `douyin-open-cli` auth and comment-image extraction are currently gated off (`douyinCLIFeatureEnabled = false` in `app.go`, `DOUYIN_CLI_COMMENTS_ENABLED = false` in `frontend/src/utils/features.ts`) while upstream CLI command removals are observed; underlying code and Wails signatures are intentionally retained.

### Download Runtime

- `internal/download/downloader.go` coordinates task creation and execution; lifecycle, task storage (`downloads.v2.json` + `.lkg`), output allocation, atomic no-replace publication, recovery, speed calculation, and runtime configuration live in focused files within the same package.
- `internal/download/task/` defines `PlatformAdapter`, `TaskExecutionContext`, task snapshots, progress updates, artifacts, checkpoints, errors, and stop reasons.
- `internal/download/fetch/` owns shared HTTP transfer behavior, including sequential transfer, logical-key (`ResourceIdentity.Key`) resumable sidecars across refreshed signed CDN URLs, `416` 1-byte tail verification, validator/`If-Range` checks, retries, limits, and explicitly enabled resumable multipart transfer (`.multipart` / `.partial`, 4 MiB parts / 8 MiB threshold / 4 concurrency across adapters).
- Platform packages (`bilibili/`, `douyin/`, `wechat/`, `xiaohongshu/`) own parsing, credentials, metadata, candidate selection, fallback, post-processing, and cleanup. Each platform enters the runtime through an adapter:
  - `bilibili/` supports ordinary/multi-P/festival videos, `b23.tv` expansion, bangumi/PGC, space collections/series/medialists, Cheese (PUGV) courses, Gongfang orders, `try_look=1`, lazy `buvid3`/`buvid4` retry, and context-aware FFmpeg muxing (`+faststart`).
  - `wechat/` validates and decrypts the leading prefix in memory (`DecryptPrefix`) before single-pass streaming decrypt + SHA-256 to a derived temporary.
  - `douyin/` and `xiaohongshu/` persist album state atomically (`internal/utils/album_state.go`), package ZIPs via cancelable `WriteZipAtomicContext` (`zip.Store`), and clean temporary directories best-effort after `PublishFinal`.
- The download manager owns lifecycle and persistence but does not parse platform payloads or platform error strings.

### Settings and Detection

- `internal/settings/` provides transactional settings updates. It validates the complete candidate snapshot, runs critical reversible effects before commit, reports deferred `restartRequirements` (`scope=proxy` / `scope=app`), and surfaces best-effort warnings without undoing committed settings.
- `internal/detection/` owns stable detected-media identity, merge rules, revision ordering, bounded session state (max 100 items), and public snapshots.
- `internal/detection/wechatadapter/` translates WeChat proxy callbacks into the detection model while keeping signed URLs, headers, decode keys, and raw platform IDs private on the backend.
- Frontend code consumes authoritative settings and detection snapshots; it must not duplicate backend merge, validation, or ordering policy.

### Auto-Update, Versioning, and Packaging

- `internal/version/` is the single build-time source of `Version`, `Commit`, `BuildTime`, and `UpdatePublicKey` injected via `-ldflags`. `GetAppInfo()` uses it rather than stale `config.json` values.
- `internal/updater/` manages revisioned `update:state` events, fetches `latest.json` + `latest.json.sig` via GitHub Release static URLs (reusing `upstreamProxy` or system proxy), enforces HTTPS + official GitHub host allowlists across redirects, fails closed on Ed25519 signature or SHA-256 mismatch, and hands off to Windows NSIS silent upgrade (`/S /RELAUNCH /D=...`), headless `--apply-update` atomic swap (Windows portable / macOS `.app`), or manual fallback in restricted environments.
- `cmd/update-tool/` is the pure-Go CLI for Ed25519 keygen, manifest/checksum generation, signing, and verification in CI.
- `build/windows/installer/` holds the custom per-user NSIS installer templates (no UAC), and `scripts/build-macos-dmg.sh` builds the verified macOS drag-to-Applications DMG.

### Supporting Services

- `internal/proxy/` contains loopback MITM, CA certificate (`0600` key), WeChat 4.x compatibility (`Accept-Encoding` normalization, `Alt-Svc` stripping, brace-balanced JS injection, per-session `X-EasyDownload-WeChat-Token` anti-CSRF), HTTP/HTTPS/SOCKS5 upstream `CONNECT` chaining, and system-proxy management (with Windows `InternetSetOptionW` refresh).
- `internal/api/` receives internal detection callbacks (header-only `X-EasyDownload-Token` + 1 MiB body limit on `/api/detect`) and serves SSRF-checked `/api/proxy-image` (bitmap allowlist, SVG blocked, sandbox CSP) and `/api/proxy-media` routes.
- `internal/config/` persists configuration atomically.
- `internal/infra/` contains logging, FFmpeg, secure credential storage, and `douyincli/` (`douyin-open-cli` discovery/install/auth wrapper).
- `internal/tray/`, `internal/platformfix/`, and `internal/utils/` contain desktop and platform support (including safe `ShellExecuteW` file opening and injection-safe Windows notifications).

## Non-Negotiable Invariants

1. Platform adapters use `TaskExecutionContext.Fetcher()` and the recorded output policy. They do not allocate a different final path or create an unmanaged fetch client.
2. Final publication is atomic and no-replace. Existing user files must never be overwritten by a race between allocation and commit.
3. After a final artifact becomes visible, sync or temporary-cleanup failures are persisted as cleanup diagnostics; they do not regress the task from completed to failed.
4. Task instance, generation, revision, and lifecycle-operation identifiers fence stale commands and events. Preserve these checks across backend, Wails DTOs, and the frontend store.
5. Platform data and checkpoints remain versioned and platform-owned. The manager may persist them but must not infer their schema.
6. Settings changes use the unified patch transaction; do not reintroduce field-by-field Wails setters.
7. Detection snapshots are authoritative and revisioned; do not add frontend source-specific deduplication.
8. Do not use broad TypeScript assertions (`as any`, `as unknown as`) to force generated Wails results into local domain types. Add or update an explicit normalizer in `stores/app.ts` or `stores/updater.ts` and keep `settings-bindings.test.ts` updated.
9. Preserve local security boundaries: loopback-only binding (`127.0.0.1`), header-only token on read/write API routes, per-session anti-CSRF token on `/res-downloader/wechat`, SSRF dial checks on image/media proxies, and no shell interpolation in OS open/notification paths.
10. Keep `internal/version` as the sole runtime version source and preserve fail-closed Ed25519 + SHA-256 verification, official GitHub HTTPS allowlists, fixed-scope `--cleanup-update` cleanup, and `RequestQuit()` shutdown ordering in `internal/updater/`.

## Working Practices

- Use the pinned Wails v2.11.0 generation command from `AGENTS.md`; never install or generate with `@latest` for repository changes.
- Use `npm ci` for clean installs and keep `go.sum` plus `frontend/package-lock.json` committed.
- Run focused tests while iterating, then complete Go tests/vet/module verification, download `-race` tests, and frontend tests/typecheck/build locally (`.github/workflows/build.yml` only builds/packages releases and does not run unit or race tests).
- Prefer deterministic synchronization in concurrency tests. Do not rely on arbitrary sleeps to prove event or retry ordering.
- Update platform principle docs, package `doc.go` files, `docs/security-and-download-reliability.md`, `CONTEXT.md`, READMEs, and `CHANGELOG.md` when their contracts or user-visible behavior change.
