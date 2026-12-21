# Changelog

All notable changes to `EasyDownload` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [2.2.0] - 2026-12-21

### Added
- **微信视频号零证书分享链接直下（腾讯元宝双步免证书模式，默认推荐）**：
  - 首页聚合链接框（`Home.vue`、`platformDetector.ts`）自动识别 `weixin.qq.com/sph/...`、`channels.weixin.qq.com/finder-preview/pages/sph?id=...` 与中文分享文案，新增 `WechatResult.vue` 解析工作区（由 `WECHAT_YUANBAO_LINK_ENABLED` 开关控制）。
  - 支持未登录匿名公开预览（作者、封面、发布时间、地点及中文格式化互动计数 `*CountFmt` 解析），以及绑定个人腾讯元宝账号后的双步直链解析：Step 1 携带 `X-Id` / `T-Userid` 请求 `yuanbao.tencent.com/api/weixin/get_parse_result` 换取短期 `generalToken`/`exportId`（强制 5 秒串行防风控限速），Step 2 严格剥离 Cookie 与用户头请求 `channels.weixin.qq.com/finder-preview/api/feed/get_feed_info`，直下无加密 H.264/H.265 MP4（含并发有界 `Range: bytes=0-0` 体积探测）、单图/多图轮播（`.zip`）与 BGM 音频（`.m4a`）。
  - 新增应用内 Chrome / Edge / Chromium / Brave 无头 CDP 实时扫码登录（`YuanbaoLogin.vue`、`YuanbaoQRLoginManager`）：通过 `Fetch.enable` 直接拦截微信二维码 PNG 与 `long.open.weixin.qq.com` / `lp.open.weixin.qq.com` 长轮询状态码（`404` 已扫码、`405` 确认同步并加速至 `250ms` 轮询、`402`/`403` 过期取消），同时支持手动粘贴 Cookie 或 `Copy as cURL` 命令。
- **代理接管三模式与三段式实时健康诊断条**：
  - 设置页新增 `proxyMode` 配置项（`global` 全局代理 / `pac` 本地 PAC 分流 / `manual` 仅监听不改系统代理，纳入统一 Settings 事务并标记为 `FieldEffectDynamic`）。
  - 「视频号」页面新增三段式代理健康诊断条（**代理收到流量 → 页面注入成功 → 已捕获视频**，由 `GetProxyDiagnostics` 驱动），实时展示自动级联上游、TLS 握手异常与已跳过直播计数，并给出上下文排障提示。
- **本地视频极速离线解密工具**：
  - 「视频号」页工具栏新增「本地解密」（`SelectEncryptedVideoFile`、`DecryptWechatVideoFile`），支持选择本地加密视频与 `decodeKey` 离线解密输出不覆盖原文件的 `<原文件名>_decrypted.mp4`；先在内存中执行 `DecryptPrefix` 校验密钥与容器前缀再单遍流式写出，错误密钥毫秒级快速失败，避免对大文件产生无效磁盘拷贝。

### Fixed
- **根治 macOS CA 证书安装 `-60007` 错误与跨平台孤儿证书清理**：
  - `internal/proxy/cert_darwin.go` 改为默认在当前 GUI 会话直接调用 `/usr/bin/security add-trusted-cert -r trustRoot -k <login.keychain-db>` 写入用户信任域（单次 Touch ID / 密码授权，不再通过 `osascript` 调用信任设置 API），安装后签发 7 天临时叶子证书校验真实 SSL 信任链；企业 MDM 禁用用户级信任时自动降级为「提权写入 `System.keychain` → 非 root 设置信任」两步方案，第二步失败或取消时自动提权回滚删除防止产生孤儿证书。
  - 新增跨平台 `GetCertStatus()` / `CertStatus` 检测未信任孤儿证书与信任域（macOS `user`/`admin`、Windows `system`/`user`），完善 macOS 与 Windows `UninstallCert()` 以彻底清除历史或重新生成本地 `ca.crt` 后的残留 Root CA，并在设置页提供一键清理孤儿证书与打开证书目录入口。
- **防止 `StopProxy` 取消授权导致系统断网**：
  - 当关闭代理调用 `systemProxy.Disable()` 失败（如用户在 macOS 取消网络代理授权弹窗）时，保持本地代理继续监听并返回明确提示，避免系统代理仍指向已关闭端口造成全机断网。
- **macOS 自然滚动捕获、多档 `spec[]` 保留与媒体形态识别修复**：
  - 修复注入脚本 `02_pending_and_gating.js` 的滚动方向假设，改为方向无关的播放确认机制并将待展示队列窗口放宽至 60 秒，解决 macOS 自然滚动及向上回翻视频漏捕获的问题。
  - 修复视频号 MITM 多档清晰度 `spec[]` 被后续 DOM 标题刷新覆盖的问题（`05_ui_and_video.js` 保留更丰富 `spec[]` 并触发改进重载，`handler.go` `hasServerImprovement` 评估有效规格与元数据评分，`parser.go` 按 `LevelOrder` / 有效码率 / 分辨率 / 体积排序择优），并在检测列表展示清晰度、编码、码率与文件大小标签。
  - 严格区分 `mediaType == 9`（或含 `liveInfo`）直播流与 `mediaType == 2` 图文轮播，防止直播被误判为图集；JS 响应改写显式跳过 `wasm_video_decode` 解码器脚本。
  - 修复未加密视频号直链（无 `decodeKey` 且无 `fileFormat`）被误剥离 `X-snsvideoflag` 参数的问题，并兼容 `finder-preview` 响应中 `data.errMsg` 为 JSON 对象（`{type, title, content}`）时的错误提取。

### Changed
- **ECDSA P-256 缓存叶子签发器与模块化嵌入式注入脚本**：
  - 新增 `internal/proxy/cert_signer.go`，复用单份 ECDSA P-256 叶子私钥配合线程安全有界 LRU/TTL 缓存（64 主机 / 24h TTL），显著降低 MITM 握手延迟并强制 TLS 1.2+ 与 `http/1.1` ALPN；精简 MITM 白名单（移除冗余 `wxapp.tc.qq.com`）并剥离 `CSP` 及 `<script integrity>` SRI 属性。
  - 将内联注入脚本拆分为 `internal/proxy/scripts/01_bootstrap.js` ~ `05_ui_and_video.js` 五个 `//go:embed` 模块；诊断 trace 严格受 `window.__easydownload_debug__` 门控，非 debug 模式下零 trace 请求洪峰。
- **Clash / Mihomo 上游代理自动链式继承与 PAC 共存**：
  - `StartProxy` 启动前通过 `DetectPreExistingProxy` 自动探测已运行的 Clash / Mihomo / Surge 系统代理并临时级联为 `autoUpstreamProxy`（显式 `upstreamProxy` 优先，停止时自动清空）；`pac` 模式生成的 `/proxy.pac` 自动将非白名单外部流量级联至有效上游代理，同时保持回环、`*.local` 与 RFC1918 私网 `DIRECT`。
  - 通过共享 `fetch.NewProxyAwareTransport` / `fetch.NewProxyAwareHTTPClient` 为下载队列、微信探测、元宝解析与自动更新提供统一动态代理感知传输层。
- **大视频 `moov` 感知流式解密与解析缓存 TTL**：
  - `internal/download/wechat/decryptor.go` 新增 `validateMoovBox`（含跨候选 `encLen` 边界的 `trak` 子 box 校验），防止真实加密前缀大于 `128 KiB` 时仅因 `ftyp` + `moov` 头合法而被误判通过。
  - 后端 `WechatShareInfo` 缓存增加 15 分钟 TTL 与 32 条容量淘汰；通过 `NormalizeSingleLineTitle` 清洗 HTML 标签、实体与多行控制符并规范日志转义。

### Security
- **`proxy_restore.json` 崩溃恢复与损坏兜底**：修改系统代理前以 `0600` 原子写入 `{appDataDir}/proxy_restore.json`（剥离自身端点并保护既有有效备份）；正常停止时比对第三方代理接管避免误覆盖，异常崩溃重启后由 `RecoverStaleProxy` 自动恢复网络（遇到损坏备份自动清理并回退残留端点检测）。
- **代理凭据脱敏与防自循环**：新增 `RedactProxyURL` 对日志与 `ProxyDiagnostics` 中的上游代理 URL 密码字段全面脱敏（兼容无协议头及畸形输入）；上游代理与共享 `fetch` 传输层强制旁路回环与内网地址并阻断本机监听端口自循环。
- **元宝凭据隔离与临时 CDP 浏览器进程树清理**：
  - `credential.ParseYuanbaoCookieInput` 仅提取最小字段（`hy_user`/`hy_token`/`hy_source`）存入系统安全凭据库，绝不回传前端或写入日志；凭据与 `X-Id`/`T-Userid` 仅发往 `yuanbao.tencent.com`，绝不泄漏给微信域名或媒体 CDN；直链下载前预检 `Content-Type` 并校验 MP4 魔数，防止过期直链将 HTML/JSON 错误页保存为视频。
  - CDP 无头浏览器仅绑定 `127.0.0.1` 随机端口并启用 `--use-mock-keychain`、`--password-store=basic`、`--no-proxy-server` 与 `--disable-extensions`；Unix 通过进程组（`Setpgid` + `SIGTERM`/`SIGKILL` `-pid`）、Windows 通过 `HideWindow` + `taskkill /T /F` 彻底回收浏览器进程树，并在应用启动与会话启动前自动清理超过 30 分钟的过期临时配置目录（`CleanupStaleCDPProfiles`）。

## [2.1.0] - 2026-12-09

### Added
- **Windows / macOS 原生安装包与双端发布产物**：
  - **Windows NSIS 用户级安装程序**（`EasyDownload-windows-amd64-setup.exe`）：默认安装至 `%LOCALAPPDATA%\Programs\EasyDownload`（免 UAC 提权），支持中英双语界面、WebView2 运行时检测、覆盖安装前自动等待旧进程退出、保留用户配置/证书/下载目录的干净卸载以及应用内静默更新（`/S /RELAUNCH /D=...`）；同时继续提供便携版 `EasyDownload-windows-amd64.zip`。
  - **macOS 拖拽式 DMG 安装镜像**（`EasyDownload-macos-universal.dmg`）：新增 `scripts/build-macos-dmg.sh` 自动化打包脚本，内置 `Applications` 快捷链接与卷图标并经 `hdiutil verify` 校验；同时保留 `EasyDownload-macos-universal.zip` 供应用内自动更新与直下使用。
- **完整应用内自动更新（Ed25519 签名 + SHA-256 完整性校验）**：
  - 新增纯 Go 签名工具 `cmd/update-tool` 与自动更新引擎 `internal/updater`，GitHub Actions 发布流水线自动生成并签发 `latest.json`、`latest.json.sig` 与 `SHA256SUMS.txt`，并将派生 Ed25519 公钥注入正式版二进制。
  - 客户端默认通过 GitHub Release 静态下载路径检查更新（规避未鉴权 API 限流），自动复用应用 `upstreamProxy`（HTTP/HTTPS/SOCKS5/SOCKS5h）与系统代理；严格校验 HTTPS + 官方 GitHub 域名白名单、Ed25519 签名与双阶段 SHA-256，并在受限运行环境（macOS 只读镜像 / App Translocation / 无写权限目录 / 开发构建）自动降级为打开已校验安装包或跳转发布页。
  - 支持 Windows NSIS 静默升级重启、Windows 便携版与 macOS `.app` 同卷原子替换（含失败回滚与自动清理）；重启更新前自动检查运行中下载任务并经 `RequestQuit()` 完整还原系统代理与持久化队列状态。
  - 新增前端更新状态管理（`stores/updater.ts`）、更新详情弹窗（`UpdateModal.vue`，含更新日志、实时下载进度、取消下载、忽略此版本）、顶栏低干扰更新胶囊及设置页「日志与关于」手动检查与启动自动检查开关（统一接入 Settings 事务）。

### Changed
- **单一构建期版本源**（`internal/version`）：通过 `-ldflags` 在构建期统一注入版本、提交哈希、构建时间与更新验签公钥，修复 `GetAppInfo()` 读取历史 `config.json` 导致升级后版本号不刷新的问题；兼容旧配置文件并默认开启 `autoCheckUpdate`。

## [2.0.1] - 2026-12-05

### Changed
- **暂时停用抖音 `douyin-open-cli` 授权与评论区无水印原图入口（代码保留待观察）**：
  - 由于抖音官方 `douyin-open-cli` 在 `v1.0.12` 版本中移除了 `comment list`、`comment reply-list`、`video get`、`user profile` 等核心命令并将默认授权范围大幅收紧，桌面端现通过前端总开关（`DOUYIN_CLI_COMMENTS_ENABLED = false`）暂时隐藏首页「扫评论图」、抖音解析页评论图面板、顶栏抖音状态点、平台账号中心抖音 CLI 卡片、支持平台弹窗入口及设置页「抖音 Open CLI」配置项。
  - Go 后端（`app.go`）通过 `douyinCLIFeatureEnabled = false` 短路启动期外部 CLI 探测及对应 Wails RPC 调用，完整保留底层实现、Wails 导出绑定与注释说明，待后续观察官方是否恢复相关能力。
  - 抖音无水印视频与图集作品解析下载保持免登录直连正常使用；同步更新中英文 README、抖音原理文档及前后端回归测试。
- **发布工作流优化**：GitHub Release 自动提取对应版本的 `CHANGELOG.md` 更新说明作为发布正文。

## [2.0.0] - 2026-12-04

### Added
- **抖音账号扫码授权与评论区无水印原图下载（复用官方 `douyin-open-cli`）**：
  - 新增 `internal/infra/douyincli` 外部 CLI 管理层，支持自动发现本机 `douyin-open-cli`、设置页/弹窗一键调用官方安装脚本安装，以及复用 `douyin-open-cli` 认证体系完成抖音扫码登录、个人资料展示与退出登录（凭据由官方 CLI 托管在系统安全存储中）。
  - 新增抖音评论区与楼中楼无水印原图扫描器（`internal/download/douyin/comments.go`）：支持「智能楼中楼 / 仅一级评论 / 全量楼中楼」三种模式、「仅看作者」筛选、5 并发楼中楼扫描、实时进度推送（`douyin:comments:progress`）、随时取消与后端会话缓存；严格提取 `origin_url` 无水印原图并排除 `sticker` 表情包。
  - 扩展抖音任务适配器与下载器支持评论区原图打包 ZIP，走统一 `Fetcher` 多 CDN URL 回退与断点恢复，打包前默认按文件内容 SHA-256 自动去重，最终通过 `PublishFinal` 原子发布。
  - 新增抖音扫码登录弹窗（`DouyinLogin.vue`），在抖音页面提供账号状态入口、「扫评论区图」面板（缩略图网格预览、原图大图预览、全量/部分选择下载）及设置页 `douyin-open-cli` 状态与一键安装入口。
  - 重新生成 Wails v2.11.0 前端绑定并同步更新平台文档、README 与前后端测试。

### Changed
- **桌面端 UI 全面重设计（极简原生工具台 · 顶部居中分段导航）**：
  - 全新设计系统与 Naive UI 深度主题覆写（`frontend/src/style.css`、`frontend/src/theme/naive.ts`），移除外部字体依赖，改用系统原生字体栈与等宽数字排版，提供深炭黑 / 瓷白高对比双主题。
  - 顶部居中 4 项分段导航（**链接下载 / 视频号 / 下载队列 / 设置**），支持 `⌘/Ctrl + 1~4` 快捷键；移除旧版常驻侧边栏与启动强制证书弹窗，macOS 采用 `mac.TitleBarHiddenInset()` 将红黄绿交通灯融入单层 `52px` 一体化顶栏，Windows 启用无边框自定义窗口控制按钮，并同步原生窗口底色与 360ms 纯 GPU 交叉淡入主题切换动效；仅在视频号代理开启时在顶栏显示脉冲运行状态胶囊，新增统一「平台账号中心」胶囊（`AccountHubModal.vue`、`stores/accounts.ts`）。
  - **聚合链接下载首页**（`Home.vue`、`platformDetector.ts`）：将 B 站、抖音（含评论区无水印原图）与小红书合并为极简单一默认首页入口，支持 Wails 原生剪贴板一键粘贴、实时自动识别链接/分享口令/裸 ID、按平台渲染专属结果工作区与切页 `keep-alive` 保态，并提供「支持的平台」快捷查看弹窗。
  - **视频号按需 MITM 引导**（`WechatChannels.vue`）：将视频号移出首页，仅在首次访问视频号且未安装 CA 证书时页内展示两步式证书安装与代理启动引导，并支持一键跳过或不再提示。
  - 重构下载队列（顶部胶囊筛选 + 平台色标进度卡片）、设置页（左侧 4 分组导航布局）及全部弹窗/网格组件，并同步更新前端单元测试、中英文 README 与全新原生桌面端截图。

### Fixed
- **B 站暂停/恢复断点续传与分片下载修复**：
  - 修复 B 站任务暂停后继续下载总是从头开始的问题（`internal/download/fetch/`、`internal/download/bilibili/`）：原实现中 B 站每次恢复会重新请求 `playurl` 刷新短期签名 CDN URL，导致 `fetch` 校验精确 `SelectedURL` 字符串失配并清空已下载临时文件。现为 `fetch.ResourceIdentity` 新增稳定逻辑资源键（`Key`）与同源镜像优先排序，在保留强 `ETag`/`Last-Modified`、`If-Range`、`Content-Range` 与总长严格校验的前提下支持跨刷新签名链接无损续传。
  - 修复 B 站 `upos-*` CDN 对已下完文件返回无 validator 的 `416` 导致整段视频被清空重下的问题：新增 `416` 1 字节尾部 Range 探测与磁盘尾字节比对。
  - 将 `fetch/multipart.go` 升级为可恢复分片下载（单分片 `.partial` 刷盘续传、完成后原子落盘、暂停/网络抖动保留 `.multipart` 目录、已组装文件单探测复用），并为 B 站 DASH 与工坊大文件（≥ 8 MiB，4 MiB 分片，4 并发）启用分片断点续传；同时修复恢复时 `onSizeKnown` 导致的进度瞬时归零与取消任务时的 `.multipart` 目录清理。
- **全平台适配器下载可靠性与断点续传统一升级**：
  - **核心下载引擎与 Windows 原子替换**（`internal/download/`）：修复关闭期间排队任务被新调度（`shuttingDown` 栅栏）、`handleError` 与停止命令竞态、`finalizeStop` 释放路径预留的 TOCTOU、非主产物恢复误释放路径预留、以及 `PublishFinal` 预提交失败残留 `PublishIntent`；补齐实时平滑下载速率计算（`task.Speed`）与终态/重置清零；Windows 原子替换与无覆盖发布增加 `\\?\` 长路径支持与瞬时文件锁指数退避重试。
  - **通用 / 微信 / 抖音 / 小红书适配器全面加固**：
    - 修复通用适配器（`generic_adapter.go`）在暂停时误删临时续传文件与强绑过期 `ExpectedSize` 的问题，统一为通用、微信、抖音、小红书大文件启用可恢复分片下载（4 MiB 分片 / 8 MiB 阈值 / 4 并发）与完整取消清理（含 `.multipart`/`.assemble.tmp`）。
    - 微信适配器（`internal/download/wechat/`）：新增 `DecryptPrefix` 在内存中先校验解密前缀，单遍流式写出解密临时文件并边写边算 SHA-256（避免无效密钥反复复制大文件），补全 HTTP 401/403/404/410（`wechat.resource_expired`）与 429（`wechat.risk_control`）结构化分类并收紧 VOD URL 参数判定。
    - 抖音与小红书适配器（`internal/download/douyin/`、`internal/download/xiaohongshu/`、`internal/utils/`）：图集状态文件（`album_state.go`）改为原子写入，图集 ZIP 打包升级为支持随时取消与 `zip.Store` 零重压缩的 `WriteZipAtomicContext` 且延后至 `PublishFinal` 之后清理临时目录；修复并发写 `state.json` 竞态、损坏 `state.json` 无法自愈、暂停时丢失已完成项与 LivePhoto 中间文件、小红书 `%v` 吞掉 `*fetch.Error` 导致超时不可重试、以及抖音并发评论扫描 `defer` 误清活跃 cancel 句柄等问题。
- **安全边界、代理引擎、托盘与应用生命周期加固**：
  - 修复 Windows 桌面通知 PowerShell 命令注入（改用环境变量 + XML `CreateTextNode`）及 `OpenFile` 使用 `cmd /c start` 的 Shell 注入风险（改用 `ShellExecuteW` 并校验路径存在性与类型）。
  - 代理与内部 API 安全加固（`internal/proxy/`、`internal/api/`、`internal/settings/`）：消除 HTML 注入遇到多字节 Unicode（如 `İ`）时的切片 panic；为 `/res-downloader/wechat` 强制加入每会话随机 `X-EasyDownload-WeChat-Token` 反 CSRF 校验与严格锚定 HTTPS 域名匹配；为透传 HTTPS `CONNECT` 补齐 HTTP/HTTPS 与 SOCKS5/SOCKS5h 上游代理链并禁止本地端口自循环；`/api/proxy-image` 禁止 `image/svg+xml` 并下发 `nosniff` + 沙箱 CSP，`/api/proxy-media` 接入 SSRF 防护与重定向校验，非媒体路由禁止 query token 鉴权。
  - 修复 Windows CA 证书卸载死循环/句柄泄漏、macOS 卸载残留 System.keychain 条目、Windows/macOS 系统代理重复启用覆盖用户原配置、托盘 OS 线程锁定与菜单协程退出、应用关闭顺序（先还原系统代理再停监听）以及 `ffmpeg`/`douyincli` 并发与参数安全隐患。
- **前端状态围栏、弹窗生命周期与交互体验修复**：
  - 修复 `stores/app.ts` 拒绝迟到事件时提前污染版本围栏的 bug 及终态 `progress` 未打终态标记问题；为 `stores/accounts.ts` 增加并发刷新序号防旧响应覆盖。
  - 修复 B 站多 P 首次展开 `PartSelector` 立即自关闭、视频号引导完成第一步安装证书后第二步被立刻卸载、登录弹窗关闭后轮询泄漏与错误态塌陷、`ProxiedImage` 竞态 401 永久缓存、`<keep-alive>` 切页后图片网格清零与预览锁滚动、顶栏右侧拖动死区以及 `bg-canvas/80`/`bg-chrome/60` 透明度 token 失效等问题。
- **微信视频号 4.x 代理兼容性、注入稳定性与大视频解密修复**：
  - 代理请求与响应硬化（`internal/proxy/server.go`）：对视频号白名单域名剥离 `If-None-Match`/`If-Modified-Since` 并将 `Accept-Encoding` 归一化为 `gzip, br`（修复微信 4.x 内核下发 `zstd` 或命中 `304` 缓存跳过注入的问题）；响应侧剥离 `Alt-Svc` 防止升级 HTTP/3 (QUIC) 绕过本地代理，对改写响应下发 `no-store` 防缓存，并接入 `AddVersionToJSImports` 为动态导入脚本附加版本参数；修复非目标 JS 注入计数永不重置与重复请求耗尽预算的问题，同时保护不支持压缩编码的 JS 响应不被误改写。
  - JS 注入器加固（`internal/proxy/injector.go`）：将 `finderGetCommentDetail` 匹配从依赖紧邻 `async` 的脆弱正则升级为字符串/模板字面量/注释感知的花括号配对扫描器，适配微信 4.1+/4.2 打包方法重排，并将 `AddVersionToJSImports` 正则提升为包级预编译变量。
  - Windows 系统代理立即刷新（`internal/proxy/sysproxy_windows.go`）：写入注册表后主动调用 `wininet.dll` `InternetSetOptionW`（`SETTINGS_CHANGED` + `REFRESH`）广播刷新，确保内嵌 WebView 立即感知代理切换。
  - 视频号大文件解密常量内存重构（`internal/download/wechat/decryptor.go`）：移除整文件 `os.ReadFile` 与全量拷贝（大视频原需 2 倍文件内存），改为仅读取/原地覆写加密头部前缀并按文件总大小校验 32/64 位 MP4 box，将峰值内存降至常量级且解密失败不污染磁盘文件；同时消除 ISAAC64 异或循环内的堆分配。

## [1.1.0] - 2026-12-03

### Added
- **B 站扩展内容形态（前后端完整支持）**：
  - 支持空间**合集（Collection）**、**系列（Series）**、**播单（MediaList）**解析与多 BV/多 P 展开，支持移动端 `m.bilibili.com/space/...` 归一化与列表懒加载多选下载。
  - 支持**课堂（Cheese / PUGV）** `ep` / `ss` 链接及 `/cheese` 已购课程列表解析与 `pugv/player/web/playurl` 播放流下载。
  - 支持**工坊订单（Gongfang）** `gf.bilibili.com/order/hyg-download/{id}` 解析，提供整单打包 ZIP 与单文件按真实扩展名直下（不依赖 FFmpeg）。
  - 支持 `b23.tv` 分享短链（含分享文本与多跳校验）、活动页 `/festival/?bvid=...`、`?p=N` 指定分 P、大小写 `AV` 号与 `view.redirect_url` 自动跳转番剧。
- **B 站清晰度与风控增强**：
  - 未登录请求 `x/player/playurl` 时条件附带 `try_look=1` 以获取 1080P 试看流（登录后自动省略）。
  - 新增 HTTP 412 与业务风控码 `-412` / `-352` 自动懒获取 `x/frontend/finger/spi` 匿名 `buvid3`/`buvid4`（并发单飞共享）并重试一次；扫码登录顺带缓存 `buvid3`/`buvid4`。
  - 新增 B 站媒体 CDN 分级排序（`upos- > bilivideo/acgvideo > 标准节点 > mcdn/szbdyd/非标准端口`）与 `dash.dolby.audio` / `dash.flac.audio` 音轨回退。
- **小红书无水印与解析增强**：
  - 支持 `xhslink.cn` 短链与 `rednote.com` 域名。
  - 优先使用 `video.consumer.originVideoKey` 无水印视频流；图集并发 `HEAD` 探测升级无水印原图并保留原 CDN 备用地址。
  - 新增图片 `!` CDN 指令解析与下载后魔数嗅探（PNG/JPEG/WebP/GIF/BMP/HEIC/HEIF/AVIF），准确生成 ZIP 内文件后缀。
- **抖音解析增强**：
  - 支持直接输入 10–30 位裸数字 `aweme_id`。
  - 分享页 SSR 缺失 `window._ROUTER_DATA` 时自动向 `ttwid.bytedance.com` 注册匿名 `ttwid` 并重试。

### Changed
- **小红书状态解析**：以字符串感知词法扫描器替换正则版 `jsToJSON`，安全处理 `undefined`、`void 0`、尾随逗号、`new Set`/`new Map` 与控制字符；增加 `noteId`/`id` 兜底匹配，并将 `LivePhotoURL` 提取严格限定为 `livePhoto == true`。
- **抖音解析与接口回退**：以字符串感知括号配对扫描器替换 `window._ROUTER_DATA` 正则；ratio 清晰度探测按源视频分辨率上限过滤；详情接口回退升级至 `www.douyin.com/aweme/v1/web/aweme/detail/` 并补全 `channel=channel_pc_web` 与桌面浏览器请求头。
- **FFmpeg 混流优化**：显式指定 `-map 0:v:0 -map 1:a:0 -c copy`，对 `.mp4` 输出附带 `-movflags +faststart` 优化起播体验。
- 重新生成 Wails v2.11.0 绑定（`frontend/wailsjs/go/models.ts`），同步更新 B 站页面与选集弹窗交互及平台原理文档。

## [1.0.0] - 2026-07-30

### Added
- 首个正式桌面版发布（Wails v2 + Go + Vue 3），支持微信视频号代理嗅探、B 站（普通视频与番剧/影视）、小红书（视频/图文/Live Photo）与抖音（视频/图集）下载。
- 统一可靠下载架构：持久化 v2 任务队列、共享 Fetch 断点续传与镜像回退、原子无覆盖最终发布、事务型设置补丁与本地回环安全边界。
- 自动化 GitHub Actions 构建与发布工作流（macOS Universal 与 Windows x64）。

[Unreleased]: https://github.com/BlueOcean223/EasyDownload/compare/v2.2.0...HEAD
[2.2.0]: https://github.com/BlueOcean223/EasyDownload/compare/v2.1.0...v2.2.0
[2.1.0]: https://github.com/BlueOcean223/EasyDownload/compare/v2.0.1...v2.1.0
[2.0.1]: https://github.com/BlueOcean223/EasyDownload/compare/v2.0.0...v2.0.1
[2.0.0]: https://github.com/BlueOcean223/EasyDownload/compare/v1.1.0...v2.0.0
[1.1.0]: https://github.com/BlueOcean223/EasyDownload/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/BlueOcean223/EasyDownload/releases/tag/v1.0.0
