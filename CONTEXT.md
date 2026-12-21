# EasyDownload Context

## Glossary

### Download Task

A user-visible download intent tracked by the application, not a transport resource. A download task has a lifecycle, progress, artifacts, and errors. A single download task may internally fetch multiple resources and produce temporary artifacts before producing its user-visible result.

### Transport Resource

A concrete network resource fetched as part of a download task, such as a video stream, audio stream, image, or metadata response. Transport resources are internal to platform-specific download execution and are not shown as separate download tasks.

### Task Artifact

A file, directory, or manifest produced by a download task. Temporary artifacts support execution and cleanup; final artifacts are the user-visible result of the task.

### Final Task Artifact

The user-visible result produced by a download task. A task may create many temporary artifacts while running, but completion is judged by the presence and recorded metadata of its final task artifact.

### Output Policy

The planned filesystem output decision recorded when a download task is created. It includes the output directory, planned final filename, planned final path, and conflict strategy. Platform adapters must use the recorded output policy rather than recomputing final paths during execution.

### Output Conflict Strategy

The rule used when a planned output path already exists. The default strategy is automatic renaming, which preserves existing files by selecting a non-conflicting filename instead of overwriting.

### Album Download

A download task whose user-visible result is assembled from multiple media resources, such as a Douyin album or Xiaohongshu image note. Album downloads produce one final archive artifact by default rather than exposing each media resource as a separate task.

### Task Restoration

Loading a saved download task after the application restarts so the task can be managed again.

### Task Snapshot

The current recorded state of a download task, including lifecycle state, progress summary, artifacts, errors, and platform-specific execution data needed for restoration.

### Platform Data

The platform-owned execution data inside a task snapshot. Platform data contains the request details, resource identifiers, temporary artifact paths, post-processing choices, and other fields that only the platform adapter is allowed to interpret.

### Platform Checkpoint

The platform-owned restoration checkpoint recorded while a task is running. A platform checkpoint contains only runtime-discovered data needed to resume or restore execution, and is updated through the task execution context rather than by mutating the task snapshot directly.

### Display Source

A user-facing description of where a download task came from, such as an original page URL or detected source label. Display source is for presentation and is not execution input for the download manager.

### Task Store

The durable collection of task snapshots used to restore user-confirmed download tasks after application restart.

### Task Progress Summary

The compact progress state stored on a download task for list display, event publication, and throttled persistence. It contains overall percent, optional byte totals, and the current stage identifier or label.

### Task Progress Update

A structured progress report emitted while a task runs. It identifies the current execution stage and may include stage percent, item counts, byte counts, and an optional overall percent. Platform adapters translate resource-level progress into task progress updates.

### Progress Stage

A named phase of task execution, such as downloading media, merging streams, decrypting output, packaging an album archive, or writing the final artifact. Progress stages explain a task's current work without exposing transport resources as separate tasks.

### Task Error

A structured error recorded on a download task. A task error has a stable code, category, retryability hint, optional user action, and diagnostic cause. The download manager records task errors but does not parse error strings or platform-specific error messages.

### Fetch Error

A structured transfer-layer error produced by the file fetcher, such as timeout, HTTP status failure, range unsupported, checksum mismatch, filesystem write failure, or cancellation. Platform adapters may wrap fetch errors into task errors without leaking platform semantics into the download manager.

### Task Resumption

Continuing transfer work from already downloaded partial artifacts.

### Task Retry

Starting another attempt for the same download task after failure or cancellation. A retry may or may not reuse partial artifacts.

### Transport Retry

A short retry of one transport resource performed by the file fetcher for transient transfer-layer failures, such as timeouts, temporary server errors, or interrupted connections. Transport retries must honor task cancellation and do not represent a user-level task retry.

### Platform Fallback

A platform-owned attempt to use an alternate resource, stream, quality, API path, or candidate URL when executing a platform-specific download. Platform fallback is decided by the platform adapter, not by the download manager or fetcher.

### Task Stop Reason

The business reason that a running download task execution stopped. Stop reasons are separate from the task lifecycle state and distinguish pause, cancellation, application shutdown, failure, and task removal.

### Task Pause

A user action that stops current task execution while preserving partial artifacts and restoration data so the same download task can continue later.

### Task Cancellation

A user action that abandons a download task execution and allows temporary execution artifacts to be cleaned up. Cancellation is different from pausing and different from removing the task record.

### Task Removal

A user action that removes a download task from the application's task list and persistent task store. Task removal cleans temporary artifacts but does not imply deleting already produced final artifacts unless the user explicitly asks for file deletion.

### Logical Resource Key

An optional platform-supplied stable identifier (`ResourceIdentity.Key`) representing a single logical byte entity independent of short-lived signed CDN URLs. When set, the file fetcher matches resumable sidecars by key and prefers the previous mirror while still requiring strong `ETag`/`Last-Modified` validators, `If-Range`, `Content-Range`, and total length consistency.

### Resumable Multipart Transfer

An explicitly enabled chunked transfer mode in `internal/download/fetch/` that splits large resources into fixed-size parts under a task-scoped `.multipart` directory (writing each part to `.partial` before atomic part commit and final atomic assembly). Multipart is gated by `GET Range` probing, shared validator/size checks across all parts, and is preserved across pause or transient network drops when resume is enabled.

### Publish Intent

A durable pre-commit record persisted by `PublishFinal` before moving a verified temporary file into its reserved final path using a native no-replace primitive. It captures the generation, temporary path, final path, size, and SHA-256 so crash recovery can claim an already visible final artifact without re-executing the adapter or overwriting existing files.

### Task Version Fence

The monotonic identity tuple `(instance, generation, revision)` carried on public download task snapshots, stop receipts, and lifecycle events. `instance` distinguishes separate tasks that reuse an ID after removal, `generation` separates execution attempts (resume/retry) within one instance, and `revision` orders events within a generation so stale commands or late events cannot overwrite newer state.

### Lifecycle Operation Receipt and Event

The asynchronous stop contract for pause, cancel, and remove commands. The Wails RPC returns a typed `StopReceipt` immediately with an operation ID, effective stop reason, execution state, operation revision, and task version fence; the terminal outcome arrives via a revisioned `download:lifecycle` `StopEvent` carrying an authoritative public task snapshot.

### Legacy Download Task

A download task saved in the v1 `downloads.json` file by an older application version. Legacy tasks are not imported into `downloads.v2.json`, and `downloads.json` is left byte-for-byte untouched for rollback; when a non-empty v1 file is detected, the Downloads page shows a one-time `download.legacy_state_preserved` notice.

### Platform-Specific Download

A download whose correct behavior depends on rules from a source platform, such as authentication, resource selection, post-processing, or cleanup.

### Application Settings

User-configurable preferences and runtime options for the application. Application settings have one persisted source of truth and may also require runtime effects when changed.

### Settings Update

A requested change to one or more application settings. A settings update is validated against the complete candidate settings state before it is persisted or applied.

### Settings Effect

A runtime action caused by a settings update. Settings effects apply validated settings changes to running modules without exposing separate user-facing operations for each setting.

### Critical Settings Effect

A settings effect that must succeed for the settings update to be accepted and persisted. Critical effects protect runtime correctness, such as proxy reconfiguration, proxy port availability, download directory writability, or startup integration.

### Deferred Settings Effect

A settings effect whose change is persisted immediately but cannot be applied live without restarting a subsystem or the application. Deferred effects are surfaced through typed `restartRequirements` (for example `scope=proxy` when changing `proxyPort` or `proxyMode` while the proxy is running, or `scope=app` for `apiPort`).

### Best-Effort Settings Effect

A settings effect whose failure does not block persistence of an accepted settings update. Best-effort effects are diagnostic, presentational, or recoverable side effects such as publishing UI events or refreshing tray presentation, and their failures are surfaced via `warnings` and `settings:diagnostic`.

### Wails Binding Surface

The Go methods and DTOs exposed to the Vue frontend through pinned Wails v2.11.0 code generation (`frontend/wailsjs/`). It is an internal same-version application seam locked by explicit frontend normalizers (`stores/app.ts`, `stores/updater.ts`), `frontend/settings-bindings.denylist.txt`, and `frontend/src/settings-bindings.test.ts`.

### Feature Slice Migration

A migration that changes backend bindings, generated Wails bindings, frontend stores, and UI calls for one coherent feature area in the same pull request. Each feature slice must remain buildable and type-checkable after migration.

### Unified Link Hub

The default `Home.vue` entry point that auto-detects Bilibili, Douyin, Xiaohongshu, and WeChat Channels share links (`weixin.qq.com/sph/...` and `channels.weixin.qq.com/finder-preview/pages/sph?id=...`), share texts, and bare IDs and routes results to the matching workspace under `frontend/src/components/platform/`.

### On-Demand MITM

The Track 2 WeChat Channels capture architecture in which local CA certificate installation and MITM proxy startup are opt-in on the dedicated `WechatChannels.vue` page rather than prompted globally on first launch. It complements Track 1 zero-certificate share-link parsing, restricts MITM decryption to `MITMDomains()` (`channels.weixin.qq.com`, `res.wx.qq.com`, `res2.wx.qq.com`) using an ECDSA P-256 cached leaf signer, and supports configurable `ProxyMode`.

### ProxyMode

The OS proxy takeover mode (`global`, `pac`, or `manual`; default `global`) persisted in application settings and classified as `FieldEffectDynamic` (`internal/settings/field_effects.go`). `global` configures the OS HTTP/HTTPS system proxy while auto-chaining any pre-existing third-party proxy (such as Clash/Mihomo); `pac` configures the OS Auto-Proxy URL to `http://127.0.0.1:<port>/proxy.pac`, routing `MITMDomains()` through EasyDownload while chaining non-MITM external traffic to any active explicit or auto-chained upstream proxy (keeping loopback, `*.local`, and RFC1918/link-local addresses `DIRECT`); `manual` listens on `127.0.0.1:<port>` without modifying OS proxy settings.

### CertStatus

The cross-platform CA certificate health DTO (`installed`, `hasOrphan`, `trustDomain`, `certPath`) returned by `CertManager.CertStatus()` and exposed via `GetCertStatus()`. On macOS, `trustDomain` distinguishes `"user"` (`login.keychain-db`, the default), `"admin"` (`System.keychain` MDM fallback or legacy install), and `""`, while `hasOrphan` detects untrusted residual keychain entries so users can clean them up safely without invoking `remove-trusted-cert` inside `osascript`. On Windows, `trustDomain` distinguishes `"system"` (`LocalMachine`) and `"user"` (`CurrentUser`), and `hasOrphan` / `UninstallCert()` also match orphaned EasyDownload Root CA entries across both stores even if local `ca.crt` was deleted or regenerated.

### ProxyDiagnostics

The live per-session MITM proxy health snapshot (`running`, `proxyMode`, `proxyPort`, `effectiveUpstream`, `autoChainedUpstream`, `connectTotal`, `mitmDomainsSeen`, `tlsHandshakeErrors`, `htmlRewritten`, `jsInjected`, `pingsReceived`, `lastPingAt`, `liveSkippedCount`) returned by `ProxyServer.Diagnostics()` and exposed via `GetProxyDiagnostics()`. Upstream proxy URLs are redacted through `RedactProxyURL` before being exposed or logged; counters reset on every `ProxyServer.Start()` and drive live troubleshooting in `WechatChannels.vue`.

### proxy_restore.json

The durable, owner-only (`0600`) system-proxy backup record written to `{appDataDir}/proxy_restore.json` before EasyDownload mutates macOS (`networksetup`) or Windows (`HKCU` Internet Settings, including `AutoConfigURL`) proxy state. It strips self-referencing endpoints, preserves an existing valid backup while replacing corrupted records, enables non-clobbering `Disable()` (with `StopProxy` keeping the local listener alive if OS disable fails so traffic is not blackholed), and lets `RecoverStaleProxy()` restore pre-crash OS proxy state on startup.

### YuanbaoClient

The backend HTTP client (`internal/download/wechat/yuanbao.go`) implementing Track 1 zero-certificate WeChat Channels share-link parsing over a proxy-aware HTTP transport. It serves anonymous previews from `channels.weixin.qq.com` when logged out, and executes a serialized, 5-second rate-limited Step 1 against `yuanbao.tencent.com/api/weixin/get_parse_result` (sending `Cookie` plus `X-Id` / `T-Userid` from `hy_user`) followed by a strictly cookie- and user-header-stripped Step 2 against `channels.weixin.qq.com/finder-preview/api/feed/get_feed_info` when a personal Yuanbao cookie is stored. It parses Chinese formatted engagement counts (`*CountFmt`) and object-shaped `data.errMsg` payloads, and runs bounded concurrent `Range: bytes=0-0` probes when video sizes are omitted.

### YuanbaoQRLoginManager

The backend manager (`internal/download/wechat/yuanbao_cdp.go`, `yuanbao_cdp_unix.go`, `yuanbao_cdp_windows.go`) orchestrating optional in-app WeChat QR login for Tencent Yuanbao using a locally installed Chrome, Edge, Chromium, or Brave browser launched in headless CDP mode on `127.0.0.1` (`--use-mock-keychain`, `--password-store=basic`, `--no-proxy-server`, isolated temp profile). It uses CDP `Fetch.enable` to intercept native WeChat QR PNGs (`open.weixin.qq.com/connect/qrcode/*`) and real-time long-poll events (`long.open.weixin.qq.com` / `lp.open.weixin.qq.com`: `404` scanned, `405` syncing, `402`/`403` expired), captures `hy_user`/`hy_token`/`hy_source` via `Network.getAllCookies` / `Network.getCookies` into secure credential storage, terminates the full browser process tree (Unix process group `-pid` or Windows `HideWindow` + `taskkill /T /F`), removes the temporary profile, and sweeps stale `easydownload-yuanbao-cdp-*` profiles older than 30 minutes via `CleanupStaleCDPProfiles()`.

### WechatShareInfo

The Wails-friendly parsed representation (`internal/download/wechat/yuanbao.go`) returned by `ParseWechatShareLink()` for a WeChat Channels share link. It carries metadata (`shortId`, `exportId`, `title`, `author`, `authorAvatar`, `coverUrl`, `location`, numeric and formatted `*CountFmt` interaction counts, `mediaType`), login state (`requiresLogin`, `authExpired`), and downloadable unencrypted options (`videos`, `images`, optional `bgm`), and is stored in a bounded backend cache (32 entries, 15-minute TTL) so downloads resolve media URLs server-side.

### WechatShareDownloadRequest

The Wails RPC request DTO (`app_wechat_yuanbao.go`) accepted by `DownloadWechatShareMedia()` specifying `shortId`, `mediaKind` (`"video"`, `"images"`, or `"audio"`), optional `videoOptionId`, and optional 0-based `imageIndices`. The backend resolves concrete media URLs from its cached `WechatShareInfo`, validates them with `IsValidDirectMediaURL`, and enqueues a standard v2 `wechat` download task.

### Build-Time Version Source

The `internal/version` package populated via `-ldflags` during builds (`Version`, `Commit`, `BuildTime`, `UpdatePublicKey`). It is the sole runtime source for application version metadata and embedded update verification keys, avoiding drift from persisted `config.json` files.

### Signed Update Manifest and Install Mode

The release distribution contract (`latest.json` + Ed25519 `latest.json.sig` + `SHA256SUMS.txt`) generated by `cmd/update-tool` and consumed by `internal/updater/`. Depending on platform and write permissions, `InstallMode` selects `windows_nsis` (silent NSIS upgrade), `windows_portable` or `macos_bundle` (headless `--apply-update` atomic swap followed by fixed-scope `--cleanup-update`), or `manual` fallback when running from restricted or unverified environments.

### Detected Video

A media item discovered by a detection source before the user creates a download task. A detected video has a stable identity, mergeable descriptive fields, candidate media resources, and detection timestamps.

### Detection Store

An in-memory, bounded collection of detected videos for the current application session. The detection store deduplicates and merges detected videos, but it does not persist them across restarts.

### Detection Source

The origin that discovered a detected video, such as the WeChat proxy callback. Detection source is part of detected-video identity so different sources do not accidentally collide.

### Platform Content ID

A stable identifier assigned by a source platform to a media item. When available, it is preferred over page URLs or media URLs for detected-video identity.

### Current Session Candidate

A detected video that is available only in the current application session. It becomes durable only if the user creates a download task from it.
