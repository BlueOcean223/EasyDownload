# Repository Guidelines

## Project Structure & Module Organization

`EasyDownload` is a Wails v2 desktop app with a Go backend and a Vue 3 + TypeScript frontend. Root file `main.go` handles headless updater helper flags (`--apply-update` / `--cleanup-update`) via `updater.HandleHelperCLI` before configuring Wails (frameless on Windows, `TitleBarHiddenInset` on macOS). `app.go` composes backend services and exposes the primary Wails-bound application surface, while `app_wechat_yuanbao.go` exposes the zero-cert Tencent Yuanbao share-link parsing/download, CDP QR login, and offline video decryption RPCs. Release tooling lives in `cmd/update-tool/` (Ed25519 keygen, manifest generation, signing, and verification), with packaging assets in `build/` (including per-user NSIS templates in `build/windows/installer/`) and `scripts/build-macos-dmg.sh`.

Backend code lives in `internal/`:

- `download/` owns durable task lifecycle, revisioned persistence (`downloads.v2.json`), adapter registration, output allocation, and atomic no-replace final artifact publication.
- `download/task/` defines platform adapter, execution-context, task snapshot, progress, artifact, and error contracts.
- `download/fetch/` is the shared HTTP transport layer for sequential, logical-key resumable, and explicitly enabled resumable multipart transfers.
- `download/bilibili/`, `douyin/`, `wechat/`, and `xiaohongshu/` contain platform parsing, metadata, selection, fallback, and adapter logic. `download/wechat/` also houses zero-cert Tencent Yuanbao share-link parsing (`yuanbao.go`) and optional local headless Chrome/Edge CDP QR login (`yuanbao_cdp.go`, `yuanbao_cdp_unix.go`, `yuanbao_cdp_windows.go`).
- `detection/` owns the bounded, revisioned in-memory store for detected media and source adapters (`wechatadapter/`).
- `settings/` validates complete candidate settings and coordinates critical reversible, deferred (`restartRequirements`), and best-effort runtime effects.
- `updater/` owns signed in-app update checks, Ed25519 + SHA-256 verification, platform atomic replacement or installer handoff, and restricted-environment fallback.
- `version/` is the single build-time source of version, commit, build time, and embedded Ed25519 update public key (`-ldflags`).
- `proxy/` handles loopback MITM (`server.go`, `RedactProxyURL`, `ProxyDiagnostics`), cached ECDSA P-256 leaf signing (`cert_signer.go`), cross-platform CA certificate trust/orphan management (`cert.go`, `cert_darwin.go`, `cert_windows.go`), WeChat 4.x response rewriting & modular `//go:embed` JS injection (`injector.go`, `scripts/*.js`), `proxyMode` (`global`/`pac`/`manual`) system-proxy coexistence (`sysproxy_darwin.go`, `sysproxy_windows.go`), and durable `proxy_restore.json` crash recovery (`sysproxy_restore.go`); `api/` receives internal detection callbacks and serves token- and SSRF-protected image/media proxy endpoints.
- `config/`, `infra/` (`logger/`, `ffmpeg/`, `credential/`, `douyincli/`), `tray/`, `platformfix/`, and `utils/` contain persistence and platform support code.

Frontend code lives in `frontend/src/` with 4 top-level `views/` (`Home.vue`, `WechatChannels.vue`, `Downloads.vue`, `Settings.vue`), platform result workspaces under `components/platform/` (`BilibiliResult.vue`, `DouyinResult.vue`, `WechatResult.vue`, `XiaohongshuResult.vue`), shared modals/widgets under `components/` (including `AccountHubModal.vue`, `YuanbaoLogin.vue`, `BilibiliLogin.vue`, `DouyinLogin.vue`, `UpdateModal.vue`), `stores/` (`app.ts`, `accounts.ts`, `updater.ts`), `router/`, `theme/`, `types/`, `utils/` (`platformDetector.ts`, `features.ts` defining `DOUYIN_CLI_COMMENTS_ENABLED` and `WECHAT_YUANBAO_LINK_ENABLED`, `errors.ts`), and `composables/`. Treat `frontend/wailsjs/` and `frontend/dist/` as generated output; do not hand-edit them. Use `CONTEXT.md` as the canonical glossary for task lifecycle, settings, detection, updater, and Wails-boundary terminology.

## Toolchain, Build, and Development Commands

The supported toolchain is Go 1.23.x, Node.js 20, and Wails v2.11.0. Pin the Wails CLI rather than installing `@latest`:

```bash
go install github.com/wailsapp/wails/v2/cmd/wails@v2.11.0
```

Use `wails dev` for Go + Vite hot reload and `wails build` for production binaries in `build/bin/`. Platform packaging commands:

- Windows NSIS per-user installer: `wails build -platform windows/amd64 -nsis`
- macOS universal app & DMG: `wails build -platform darwin/universal` followed by `bash scripts/build-macos-dmg.sh build/bin/EasyDownload.app EasyDownload-macos-universal.dmg`
- Update manifest/signing helper: `go run ./cmd/update-tool <keygen|pubkey|manifest|sign|verify>`

Keep dependency locks reproducible: use `npm ci` for clean frontend installs and commit both `go.sum` and `frontend/package-lock.json`.

Primary validation commands:

```bash
go test -count=1 ./...
go vet ./...
go mod verify

cd frontend
npm run test
npm run typecheck
npm run build
```

Run `go test -race ./internal/download/...` on a CGO-capable environment. Note that `.github/workflows/build.yml` only builds/packages macOS and Windows desktop artifacts and publishes tagged GitHub Releases (extracting notes from `CHANGELOG.md` and signing `latest.json` via `cmd/update-tool`); it does not run Go/frontend unit tests or the race detector, so run the full validation set locally before pushing or releasing.

## Architecture Invariants

- Platform packages implement the contracts in `internal/download/task/`; the download manager must not interpret platform-specific payloads or error strings.
- Platform adapters use the recorded output policy and the fetcher supplied by `TaskExecutionContext`. They must not independently choose final paths or instantiate an unmanaged transport client.
- Final artifacts are published atomically without replacing an existing file. Once the final artifact is visible, directory-sync or temporary-cleanup failures are diagnostics and must not turn a successful download into a failed task.
- Task instance, generation, and revision fences protect lifecycle commands and frontend event ordering. Do not replace them with status-only checks.
- Settings changes go through the unified settings patch transaction. Validation considers the complete candidate snapshot before persistence or runtime effects.
- Detection snapshots are revisioned and authoritative. The frontend should not recreate source-specific merge or deduplication rules.
- Wails-generated DTOs are normalized at the frontend store boundaries (`frontend/src/stores/app.ts` and `frontend/src/stores/updater.ts`). Do not bypass generated contracts with `as unknown as`, `as any`, or broad RPC-result assertions.
- Local proxy and internal API servers bind only to `127.0.0.1`. Read/write internal API routes require header-only `X-EasyDownload-Token` (query token is restricted to `/api/proxy-image` and `/api/proxy-media`), `/res-downloader/wechat` enforces per-session `X-EasyDownload-WeChat-Token`, media proxies enforce SSRF dial checks and safe MIME/CSP rules (blocking `image/svg+xml`), upstream proxy credentials are redacted via `RedactProxyURL` before logging or diagnostics, Tencent Yuanbao credentials and `X-Id`/`T-Userid` headers are sent exclusively to `yuanbao.tencent.com` (never to `channels.weixin.qq.com` or media CDNs), `StopProxy` keeps the local listener running if OS proxy restoration fails so traffic is not blackholed, and OS open/notification helpers must not interpolate shell commands.
- Runtime version metadata comes solely from `internal/version` (injected via `-ldflags`), not stale `config.json`. In-app updates fail closed on missing or invalid Ed25519 signatures or SHA-256 mismatches, enforce HTTPS and the official GitHub host allowlist across redirects, restrict `--cleanup-update` to fixed app-managed paths, and exit through `RequestQuit()` before applying updates so system proxy state and queues are cleanly restored/persisted.
- Feature gates in `frontend/src/utils/features.ts` (`DOUYIN_CLI_COMMENTS_ENABLED`, `WECHAT_YUANBAO_LINK_ENABLED`) and backend gates (`douyinCLIFeatureEnabled` in `app.go`) control UI/RPC exposure; temporarily gated features intentionally retain underlying code and exported Wails signatures while gated off.

## Generated Bindings and Dependency Locks

When an exported Wails method or DTO changes, regenerate bindings with the pinned CLI and commit the resulting `frontend/wailsjs/` files plus `frontend/package.json.md5`:

```bash
go run github.com/wailsapp/wails/v2/cmd/wails@v2.11.0 generate module -nocolour
```

Do not manually format or patch generated binding files. Keep `frontend/settings-bindings.denylist.txt` and `frontend/src/settings-bindings.test.ts` aligned with intentionally exposed settings, detection, download, and updater fields, field types, optionality, and RPC signatures.

## Coding Style & Naming Conventions

Format Go code with `gofmt`; keep packages lowercase and use build-tag/platform suffixes such as `_windows.go`, `_linux.go`, `_darwin.go`, and `_other.go`. Keep Vue/TypeScript formatting consistent with the current codebase: 2-space indentation, no semicolons, and `@/` imports for `frontend/src`. Name Vue SFCs and reusable UI pieces in PascalCase and keep route/view names aligned with feature pages.

Prefer cohesive feature modules over one-function wrapper files. Small OS-specific files are appropriate when build tags or platform APIs require them. Before adding a new abstraction, confirm it has a production caller and owns a meaningful boundary.

## Documentation Guidelines

When changing platform parsing, metadata fetching, stream selection, or download behavior, update the corresponding `docs/*-link-download-principle.md` or `docs/wechat-channels-download-principle.md` file and any affected `internal/download/<platform>/doc.go`. Update `docs/security-and-download-reliability.md` and `internal/{api,proxy,download}/doc.go` for lifecycle, persistence, fetch, publication, updater, or security-boundary changes. Update `CONTEXT.md` when introducing or changing domain terminology, keep `README.md` and `README_EN.md` synchronized with user-visible behavior, and record release changes in `CHANGELOG.md` (used by `.github/workflows/build.yml` for GitHub Release notes).

## Testing Guidelines

Backend tests are colocated with source and use Go `testing`, `testify`, and where appropriate `gopter`; name them `*_test.go`. Frontend tests use Vitest, `@vue/test-utils`, and `fast-check`; place specs beside the relevant feature using `*.test.ts`.

Run the narrowest affected package first, then the full validation set above. Concurrency and timeout tests should use deterministic barriers or channel handshakes rather than fixed sleeps. For Wails-surface changes, also regenerate bindings and run the binding contract tests.

## Commit & Pull Request Guidelines

Use Conventional Commits with optional scopes, for example `feat:`, `fix:`, `refactor:`, `docs:`, and `feat(frontend):`. Keep subjects imperative and specific. PRs should summarize behavior and architecture impact, list validation commands, link relevant issues, and include screenshots or recordings for UI changes. Call out platform-specific impact when touching proxy, certificate, tray, filesystem publication, updater, installer/packaging, or FFmpeg code.
