# 微信视频号检测与下载原理

本文档记录 EasyDownload 中微信视频号的**双轨架构（零证书分享链接模式 + 本地 MITM 嗅探模式）**，以及统一 v2 下载任务、解密、离线工具和最终发布的当前边界。

## 1. 双轨架构总览与微信 4.2 LiteApp 背景

微信视频号支持两条互补入口，最终汇入同一套 `internal/download/wechat` v2 下载执行管线（共享 `fetch.Fetcher` 与 `PublishFinal`）：

| 维度 | 轨道 1：零证书分享链接模式（推荐默认） | 轨道 2：本地 MITM 嗅探模式（按需高阶） |
| --- | --- | --- |
| **入口** | 首页聚合链接框（粘贴 `weixin.qq.com/sph/...` 等分享链接或分享文案） | 独立「视频号」页面（浏览微信桌面端视频号自动捕获） |
| **证书与代理** | **零 CA 证书、零系统代理** | 需安装本地 Root CA 并启用 `global` / `pac` / `manual` 代理 |
| **鉴权方式** | 匿名可预览元数据；完整直链需用户自备个人腾讯元宝账号（本机扫码或粘贴 Cookie/cURL） | 无需第三方账号（依赖微信 PC 客户端自身会话） |
| **媒体形态** | 未加密直链 H.264/H.265 MP4、图文轮播、BGM 音频 | 加密/未加密多档 `spec` 原画视频、图文轮播 |
| **核心适用场景** | 日常公开作品直下、避免证书/代理冲突、**应对微信 4.2 LiteApp 灰度** | 无分享链接的私密/好友视频、多档高码率原画 `spec`、桌面边刷边下 |

**微信 4.2 LiteApp 灰度背景**：微信桌面端 4.2.x（macOS / Windows）逐步灰度采用 LiteApp 渲染视频号，不再通过 `channels.weixin.qq.com/web/pages/feed` 加载传统 Web 页面，会导致基于 HTML/JS 改写的 MITM 注入失效。因此 EasyDownload 将零证书分享链接模式作为一等入口，在降低首次配置门槛的同时作为 4.2 LiteApp 灰度的核心容灾路径；MITM 模式保留用于需要多档原始 `spec` 或无法获取分享短链的场景。

---

## 2. 轨道 1：零证书分享链接模式（腾讯元宝两步 HTTP 流程）

核心实现位于 `internal/download/wechat/yuanbao.go`、`internal/download/wechat/yuanbao_cdp.go`（及平台子进程管理 `yuanbao_cdp_unix.go` / `yuanbao_cdp_windows.go`）与 `app_wechat_yuanbao.go`。

### 2.1 输入提取与识别

`ExtractWechatShareShortID` 支持以下输入形式并自动清理尾随中英文标点与粘连非 ASCII 文本：

- `https://weixin.qq.com/sph/<shortId>`
- `https://channels.weixin.qq.com/finder-preview/pages/sph?id=<shortId>`
- 包含上述任意 URL 的中文分享文案，以及省略协议头的裸域名路径

短 ID 必须符合 `^[A-Za-z0-9_-]{4,128}$`。首页统一解析框会将视频号分享链接直接路由至 `ParseWechatShareLink(rawInput)`。

### 2.2 匿名预览与两步 HTTP 协议

`YuanbaoClient.ParseShareLink` 使用共享的代理感知 HTTP 客户端（`fetch.NewProxyAwareHTTPClient`），根据本机是否已保存个人元宝凭据执行不同分支：

1. **匿名公开预览（未登录）**
   - `POST https://channels.weixin.qq.com/finder-preview/api/feed/get_feed_info`
   - Body：`{"baseReq": {"generalToken": ""}, "shortUri": "<shortId>"}`
   - 经由无 `Jar` 的 `cookieFreeClient()` 发送并显式删除 `Cookie` 请求头（`req.Header.Del("Cookie")`）
   - 返回作者昵称/头像、标题文案（经 `NormalizeSingleLineTitle` 去除 HTML 标签与换行）、封面、地理位置（`jumpInfo`）、发布时间与点赞/评论/收藏/转发计数；当接口仅返回中文格式化计数字符串（`likeCountFmt` / `commentCountFmt` / `favCountFmt` / `forwardCountFmt`）时，自动经 `parseChineseCountFmt`（支持 `亿`/`万`/`w`/`千`/`k`/`+`）同步解析数值并保留 `*CountFmt` 原文；当不包含直接媒体地址时标记 `requiresLogin: true`，引导用户登录后解锁下载。
2. **Step 1：通过个人元宝换取临时解析凭证（严格串行限速）**
   - `POST https://yuanbao.tencent.com/api/weixin/get_parse_result`
   - Headers：`Origin: https://yuanbao.tencent.com`、`Referer: https://yuanbao.tencent.com/`、`x-source: web`、`X-Requested-With: XMLHttpRequest`、`Cookie: hy_user=...; hy_token=...; hy_source=...`，并在提取到 `hy_user` 时附带 `X-Id: <hy_user>` 与 `T-Userid: <hy_user>`。
   - Body：`{"type": "video_channel_url", "url": "https://weixin.qq.com/sph/<shortId>", "scene": 1}`
   - 从 `data.playable_url` 的查询参数（`token`/`generalToken` 与 `eid`/`exportId`）以及响应体兜底字段（`general_token`/`generalToken`/`token`、`wx_export_id`/`export_id`/`exportId`）提取短期 `generalToken` 与 `exportId`，同时收集 Step 1 返回的作者/头像/封面/文案作为 Step 2 缺省元数据兜底。
   - **鉴权失效处理**：HTTP `401`/`403` 或业务码 `20000` / `401` / `1001` / `20036` 统一映射为 `ErrYuanbaoAuthExpired`（`wechat.yuanbao_auth_expired`）；此时自动降级拉取匿名预览并返回 `requiresLogin: true, authExpired: true`（若匿名预览亦失败则返回包装后的 `ErrYuanbaoAuthExpired`）。
3. **Step 2：剥离凭据获取无加密媒体详情与体积探测**
   - `POST https://channels.weixin.qq.com/finder-preview/api/feed/get_feed_info?_rid=<randomHex>&_pageUrl=https%3A%2F%2Fchannels.weixin.qq.com%2Ffinder-preview%2Fpages%2Ffeed`
   - Headers：`Origin: https://channels.weixin.qq.com`、`Referer: <校验为 channels.weixin.qq.com 的 playable_url 或 finder-preview/pages/feed>`，通过 `cookieFreeClient()` 发送并强制删除 `Cookie`、`X-Id`、`T-Userid`，确保元宝凭据与用户头绝不外泄至微信域名。
   - Body：`{"baseReq": {"generalToken": "<token>"}, "exportId": "<exportId>"}`
   - 响应解析（`parseFinderPreviewResponse`）通过 `parseFinderDataErrMsg` 同时兼容字符串和 JSON 对象（`{type, title, content, msg, message}`）形式的 `data.errMsg`，以便已删除/私密内容返回可读原因；解析得到 `WechatShareInfo`，包含未加密 MP4 选项（`h264` / `h265` / `default`，对应 `WechatShareVideoOption`）、图文轮播（`WechatShareImage`）及可选背景音乐（`WechatShareBGM`）。
   - **有界文件体积探测（`probeMissingVideoSizes`）**：若 `h264`/`h265` 选项未携带 `sizeBytes`，使用有界超时（`2.5s`）并行发起无 Cookie 的 `GET` + `Range: bytes=0-0` 请求（最多读取 `1024` 字节，拒绝 HTML/JSON/播放列表 `Content-Type`），从 `Content-Range`（或 `200 OK` `Content-Length`）回填准确体积。

### 2.3 个人账号策略（BYO Account）、登录方式与防风控限速

- **严格自备个人账号**：不内置开发者共享 Cookie，也不接入第三方公共中转 Worker；所有请求由本机直连官方域名。
- **方式 A：应用内 Chrome/Edge CDP 实时扫码登录（`YuanbaoQRLoginManager`）**：
  - 通过 `DiscoverChromiumBrowser()` 探测本机已安装的 Chrome / Edge / Chromium / Brave（支持 `CHROME_BIN` 环境变量）。
  - 启动 `--headless=new` 独立无头实例，调试端口仅监听 `127.0.0.1:<ephemeralPort>`，使用独立临时配置目录 `easydownload-yuanbao-cdp-*`，并附加 `--disable-extensions`、`--use-mock-keychain`、`--password-store=basic`（防止 macOS 钥匙串/系统密码库弹窗）与 `--no-proxy-server`（避免受本机代理/MITM 干扰）。
  - **CDP `Fetch.enable` 实时拦截（`handleFetchRequestPaused`）**：在 `Response` 阶段拦截 `*open.weixin.qq.com/connect/qrcode/*` 直接提取原始高清二维码 PNG（经 `isBlankOrSolidPNG` 过滤纯白/空白帧，并从 `*open.weixin.qq.com/connect/qrconnect*` 提取备用二维码路径），同时拦截 `*long.open.weixin.qq.com/connect/l/qrconnect*` 与 `*lp.open.weixin.qq.com/connect/l/qrconnect*` 实时解析 `wx_errcode`：
    - `404`：立即切换至 `status="scanned"` / `stage="scanned"`（已扫码，待手机确认）
    - `405`：立即切换至 `status="scanned"` / `stage="syncing"`（手机已确认）并将 Cookie 轮询由 `1.2s` 加速至 `250ms`
    - `402` / `403`：立即切换至 `status="expired"` / `stage="expired"`（二维码过期或已取消）
    - 拦截回调在 `defer` 中始终调用 `Fetch.continueResponse` / `Fetch.continueRequest` 防止阻塞浏览器；若 `Fetch.enable` 不可用则自动降级为 `Runtime.evaluate`（含自动勾选协议框与登录按钮节流点击）+ `Page.captureScreenshot`（带空白帧检测）。
  - 通过 `Network.getAllCookies` / `Network.getCookies`（会话 TTL `3 分钟`，过滤已过期 Cookie 且优先 `yuanbao` 域名）提取 `hy_user` / `hy_token` / `hy_source` 存入安全凭据库，并向前端 `YuanbaoQRSession` 暴露细粒度 `stage`（`launching` / `loading_page` / `fetching_qr` / `ready` / `scanned` / `syncing` / `confirmed` / `expired` / `error`）。
  - **进程树彻底回收与过期目录清理**：`lifecycleMu` 串行化 `Start`/`Cancel`/`Shutdown`；`terminate()` 按无死锁顺序执行「取消 context → 关闭 CDP WebSocket → 先终止浏览器进程树 → 等待会话协程退出 → 删除临时配置目录（含 Windows 句柄释放重试）」。Unix（`yuanbao_cdp_unix.go`）使用 `Setpgid: true` 并向 `-pid` 整个进程组发送 `SIGTERM`（800ms 后升级 `SIGKILL`）；Windows（`yuanbao_cdp_windows.go`）使用 `HideWindow: true` 与隐藏窗口 `taskkill /PID <pid> /T /F` 彻底清理子进程。应用启动与每次 `Start()` 前还会调用 `CleanupStaleCDPProfiles()` 清理超过 `30 分钟` 的残留 `easydownload-yuanbao-cdp-*` 目录。
- **方式 B：手动粘贴 Cookie / Copy as cURL**：
  - `credential.ParseYuanbaoCookieInput` 支持原始 Cookie 串、`Cookie:` 请求头或多行 HTTP 头，以及 macOS bash / PowerShell / Windows cmd 格式的 `Copy as cURL`（`-H`/`--header`/`-b`/`--cookie`）。
  - 仅保留 `hy_user`、`hy_token` 与可选 `hy_source`（默认 `web`），丢弃其他无关浏览器 Cookie 并校验非法字符。
- **内置串行限速**：`YuanbaoClient` 使用单槽信号量 `parseSem` 与 `defaultYuanbaoParseDelay = 5s`（支持 context 取消），强制 Step 1 请求串行且间隔不少于 5 秒，降低个人账号触发风控的概率。

### 2.4 后端缓存与直接媒体校验

- `App.ParseWechatShareLink` 将解析结果 `WechatShareInfo` 深拷贝缓存在后端有界映射表（最多 32 条、TTL `15 分钟`，按 `shortId` 索引并按最旧时间淘汰）；前端下单仅提交 `WechatShareDownloadRequest`（`shortId`、`mediaKind`、`videoOptionId`、`imageIndices`），由 `DownloadWechatShareMedia` 在后端解析具体媒体 URL 并创建标准 v2 `wechat` 下载任务。
- 未加密直链走 `IsValidDirectMediaURL`（`internal/download/wechat/url.go`）：放行不含 MITM 专属 `stodownload`/`encfilekey` 的预览直链，同时拒绝直播清单（`.m3u8`/`.flv`/`.mpd`）、分片参数（`startIdx`/`size`）、含 `userinfo` 及本地/私网/CGNAT 地址。
- 下载阶段，当任务同时不含 `DecodeKey` 与 `FileFormat`（即未加密元宝直链）时，`wechat.Adapter` 原样保留原始直链（不经 `prepareDownloadURL` 改写，也不剥离 `X-snsvideoflag` 查询参数），先经 `rejectInvalidMediaContentType` 预检响应 `Content-Type`，再走共享 `Fetcher` 下载。
- 下载完成后对未加密 MP4 执行容器魔数校验（`IsValidMP4OrVideoFile` 校验 `ftyp`/`moov`/`mdat`/`wide`/`free` 或 WebM/AVI/FLV），避免过期直链返回 HTTP 200 HTML/JSON 被误存为视频（失败返回 `wechat.invalid_video_format`）；单图、多图轮播（`.zip`）与 BGM 音频（`.m4a`）跳过视频校验并过滤 HTML/JSON 错误体，按真实文件头写入准确 MIME 类型。

### 2.5 轨道 1 局限性

- 仅适用于具备公开分享短链（`weixin.qq.com/sph/...`）的作品；私密/仅好友可见作品、无法生成分享链接的页面视频以及直播流不支持通过轨道 1 下载，应改用轨道 2（MITM 嗅探模式）。
- `finder-preview` 返回的直链具备时效性，下载过期时需重新解析刷新直链。

---

## 3. 轨道 2：本地 MITM 嗅探模式

核心实现位于 `internal/proxy/`（`server.go`、`cert_signer.go`、`injector.go`、`internal/proxy/scripts/*.js`、`sysproxy_restore.go`、`sysproxy_darwin.go`、`sysproxy_windows.go`）与 `internal/detection/wechatadapter/`。

### 3.1 严格域名白名单与 ECDSA P-256 叶子证书签发器

- **更新后的 MITM 白名单（`MITMDomains()`）**：
  - `channels.weixin.qq.com`（视频号页面与虚拟上报主机）
  - `res.wx.qq.com`（微信静态 JS 资源）
  - `res2.wx.qq.com`（微信静态 JS 备用 CDN）
  - （已移除历史冗余域名 `wxapp.tc.qq.com`）
- **视频 CDN 与其他域名零解密透传**：`PassThroughDomains()`（`finder.video.qq.com`、`findermp.video.qq.com`、`szextshort.weixin.qq.com`、`mpvideo.qpic.cn`）以及所有不在 `MITMDomains()` 中的 HTTPS 域名全部走 `OkConnect` 原样 TCP 隧道透传，不影响播放速度且收窄隐私边界。
- **缓存式 ECDSA P-256 叶子证书签发器（`internal/proxy/cert_signer.go`）**：
  - 启动时生成单份可复用的 ECDSA P-256 叶子私钥，配合线程安全有界 LRU/TTL 缓存（容量 64 主机、TTL 24 小时），避免每次 `CONNECT` 重复生成 RSA-2048 密钥。
  - 签发的叶子证书满足 Apple/现代浏览器 TLS 规范：`NotBefore: now - 24h`、`NotAfter: now + 180d`、128 位随机序列号、`Organization: ["EasyDownload Local Proxy"]`、DNS/IP SAN、`KeyUsageDigitalSignature`、`ExtKeyUsageServerAuth` 与 CA `AuthorityKeyId`。
  - 对客户端 TLS 配置强制 `MinVersion: tls.VersionTLS12` 与 ALPN `NextProtos: ["http/1.1"]`（避免嵌入式 Chromium/XWeb 在非 H2 的 `goproxy` 路径上协商 `h2` 失败）；上游 MITM `http.Transport` 同样要求 `TLS 1.2+` 并禁用 HTTP/2。

### 3.2 请求/响应改写、CSP/SRI 剥离与模块化 `//go:embed` 运行时脚本

1. **请求头归一化（`prepareWeChatAssetRequest`）**：对白名单主机上的 `GET`/`HEAD` 剥离 `If-None-Match` / `If-Modified-Since` 避免 `304` 缓存短路，并将 `Accept-Encoding` 过滤为 `gzip, br`（防止微信 4.x 内核请求 `zstd` 导致无法解压注入）。
2. **HTML 改写（`handleWeChatHTMLResponse`）**：
   - 剥离 `Alt-Svc` 防止升级 HTTP/3 (QUIC) 绕过本地 TCP 代理。
   - 剥离 `Content-Security-Policy` 与 `Content-Security-Policy-Report-Only` 响应头，并移除 `<script ... integrity="...">` SRI 校验属性，确保注入脚本与改写后的静态资源不被拦截。
   - 下发 `Cache-Control: no-store, no-cache, must-revalidate`、`Pragma: no-cache`，为所有 `.js` 链接追加会话版本号 `?v=<timestamp>`，并使用纯 ASCII 大小写折叠在 `<head>` 内注入运行时脚本。
   - HTML/JS 检查与解压受 `32 MiB` 上限保护，超限或不支持编码直接透传原始流。
3. **模块化嵌入式运行时脚本（`internal/proxy/scripts/`，`//go:embed`）**：
   - `01_bootstrap.js`：单次注入防重、向 `/res-downloader/wechat?type=ping` 发送心跳确认脚本存活、初始化页面状态 store，以及受 `window.__easydownload_debug__` 严格门控的 `__easydownload_trace__` / `__easydownload_trace_gate__`（非调试模式下零 trace POST 开销）。
   - `02_pending_and_gating.js`：播放窗口与切屏防预加载门控、待展示队列（放宽至 `60s` 窗口并支持暂停/缓冲态 `readyState >= 2` 展示），以及**滚动方向无关的播放确认机制**（修复 macOS 自然滚动与向上回翻被误抑制的问题）。
   - `03_dom_meta.js`：解析 `.slides-scroll` 位移索引并从当前可见卡片提取标题、作者、头像、封面及视频宽高/时长，过滤播放器弹窗/按钮噪声文本。
   - `04_network_hooks.js`：Hook `window.fetch`、`XMLHttpRequest` 与 `Worker` 消息（关联 `seed` 与 `stodownload`/`encfilekey` URL，并做有界深层 `objectDesc` 扫描）。
   - `05_ui_and_video.js`：元数据去重与择优合并（更新同一视频时通过 `__ed_countValidSpecs` 保留已有更丰富的 `spec[]` 数组并通过 `forceRepublish` 重新投递改进后的元数据，防止 DOM 标题刷新覆盖清晰度规格）、跳过直播流并上报 `type=live_skipped`、轮询切屏与路由变更、在首页/详情页操作栏注入「下载」按钮（点击触发 `type=download`）。
4. **JS Bundle 注入（`internal/proxy/injector.go`）**：
   - 显式跳过微信 WASM 视频解码器加载脚本（路径包含 `wasm_video_decode`），避免干扰播放器解码器初始化。
   - 针对 `res.wx.qq.com` / `res2.wx.qq.com` 的目标文件 `virtual_svg-icons-register*.js` 以及含候选标记的 `/finder/`、`/web-finder/` `.js` bundle（每会话非目标 bundle 上限 8 个独立路径）。
   - `InjectMediaCapture` 仅向包含视频号字段特征（如 `objectDesc`、`decodeKey`、`urlToken` 等）的 `get media()` getter 注入捕获逻辑，避免误伤无关 DOM/CSS getter。
   - `InjectCommentCapture` 同时匹配 `async finderGetCommentDetail(...)` 与非 `async` 形式，借助支持单/双引号字符串、模板字符串（含嵌套 `${...}`）、单/多行注释及正则字面量（`/.../` 含字符类 `[...]`）的 `findMatchingBrace` 定位方法体结尾。
   - 重写 JS 内 `import` / `from` / 动态 `import()` 的 `.js` 路径以携带会话版本号。
5. **虚拟上报端点 `/res-downloader/wechat`**：
   - 仅在严格锚定的 HTTPS `channels.weixin.qq.com` 主机上生效；常量时间校验每会话随机注入的 `X-EasyDownload-WeChat-Token` 反 CSRF 令牌，限制请求体最大 `4 MiB`。
   - 支持 `type=1/2`（视频/图文检测）、`type=download`（页内一键下载）、`type=ping`（脚本执行心跳）、`type=live_skipped`（跳过直播流计数）与 `type=trace`（仅调试模式落日志）。

### 3.3 代理接管模式、上游自动链式共存与崩溃恢复

- **三种代理模式（`proxyMode`）**：
  - `global`（默认）：接管系统全局 HTTP/HTTPS 代理；启动前通过 `DetectPreExistingProxy` 自动探测已存在的第三方代理（如 Clash / Mihomo / Surge）并设为临时 `autoUpstreamProxy` 自动级联（用户显式配置的 `upstreamProxy` 优先级更高，`Stop()` 时自动清空临时上游）。
  - `pac`：将系统自动代理 URL（macOS `autoproxyurl` / Windows `AutoConfigURL`）设为本地代理提供的 `http://127.0.0.1:<port>/proxy.pac`。PAC 脚本将 `MITMDomains()` 导向 `PROXY 127.0.0.1:<port>`；当存在有效上游代理（用户显式配置或启动时自动探测的 Clash/Mihomo，且排除自循环）时，自动保持短主机名、`localhost`、`*.local`、回环、RFC1918 私网与链路本地/ULA 地址 `DIRECT`，并将其余外部流量级联至 `<PROXY|SOCKS5> <upstream>; DIRECT`；无上游代理时其余流量全部 `DIRECT`。
  - `manual`（仅监听）：仅监听 `127.0.0.1:<port>`，不修改操作系统代理设置、不触发 macOS 授权弹窗，适合在 Clash / Surge 中按规则分流。
- **上游旁路、凭据脱敏与自循环防护**：MITM HTTP 传输与透传 `CONNECT` 拨号器（支持 HTTP/HTTPS `CONNECT` 与 SOCKS5/SOCKS5h）均自动旁路回环、`*.local`、RFC1918 私网与链路本地地址，并在运行期拒绝指向自身监听端口的自循环代理；所有日志与 `ProxyDiagnostics` 展示的上游代理地址均经 `RedactProxyURL` 脱敏（隐藏内嵌密码，兼容无协议头及畸形输入）。
- **崩溃恢复与防断网停止（`proxy_restore.json` / `StopProxy`）**：修改系统代理前先将原配置原子写入 `{appDataDir}/proxy_restore.json`（`0600`，自动剥离自身端点，保护既有有效备份并在发现损坏文件时安全重建）；正常停止时先比对当前系统代理是否仍指向 EasyDownload（避免覆盖已切换的第三方代理）；若 `StopProxy()` 调用 `systemProxy.Disable()` 失败（例如用户取消 macOS 授权弹窗），则故意保持本地代理继续监听并返回错误，防止系统代理指向死端口导致全机断网；若进程异常退出，下次启动时由 `RecoverStaleProxy` 自动还原。

### 3.4 实时代理诊断条、规格排序与私有检测边界

- **实时诊断（`ProxyDiagnostics` / `GetProxyDiagnostics`）**：代理会话实时统计 `connectTotal`、`mitmDomainsSeen`、`tlsHandshakeErrors`、`htmlRewritten`、`jsInjected`、`pingsReceived`、`lastPingAt`、`liveSkippedCount` 及经 `RedactProxyURL` 脱敏后的有效/自动级联上游信息，并在每次 `Start()` 重置，支撑「视频号」页三步诊断条（**代理收到流量 → 页面注入成功 → 已捕获视频**）与上下文排障提示。
- **媒体形态识别与多档 `spec[]` 择优**：
  - `parser.go`（`resolveMediaTypeAndImages`）严格区分直播流与图文轮播：`objectDesc.mediaType == 9`、`media[0].mediaType == 9` 或含非空 `liveInfo` 统一识别为直播（`mediaType = 9`，不收集图片）；仅 `mediaType == 2` 收集轮播图片集。同时支持 `flowCardDesc.description` / `finderNewlifeDesc.richTextTitle` 标题兜底与 `followPostInfo.musicInfo` BGM URL 提取。
  - `handler.go` 的 `hasServerImprovement` 在 12 秒去重窗口内额外比较有效规格数（`countValidWechatSpecs`）、格式数（`countValidWechatFormats`）与规格元数据完整度评分（`wechatSpecsMetadataScore`），确保更完整的 `spec[]` 回调能够覆盖早期精简上报。
  - `NormalizeWechatSpecs` / `PickBestWechatSpec` 按 `FileFormat` 去重合并并择优排序：正数 `LevelOrder` 升序 → 有效码率（`EffectiveSpecBitrateMbps`）降序 → 分辨率像素面积降序 → 文件体积降序。
- **私有检测模型与画质标签**：`wechatadapter.FromVideoInfo` 使用稳定 ID / `pageKey` 或规范化稳定 URL 参数生成 source-scoped identity，按 `NormalizeWechatSpecs` 生成清晰度候选并格式化易读 `Label`（如 `1080P · H.265 · 4.2 Mbps · 42.3 MB`，并由 `DetectionStore` 在合并时保留 `Resource.Label`），同时仅对 `mediaType == 2` 生成图文轮播候选并支持共享代理感知 HTTP 客户端的异步 Range 文件大小探测。
- 媒体 URL、headers、`decodeKey` 与原始 platform content ID 仅保存在后端领域模型；前端点击下载仅调用 `StartDetectedDownload(detectionID, candidateID)`，由后端解析私有候选并写入微信 `PlatformData`。

---

## 4. 统一 Fetch、解密、离线工具与 PublishFinal

### 4.1 共享 Fetcher 与多介质执行

`wechat.Adapter`（`internal/download/wechat/adapter.go`）统一承接轨道 1 与轨道 2 的下载任务，按 `PlatformData.MediaKind` 分发：

- **`video`（默认）**：基于稳定 URL 参数与 `fileFormat` 生成逻辑资源键 `ResourceIdentity.Key`，通过 `TaskExecutionContext.Fetcher()`（共享代理感知 `fetch.Client`）默认启用 `4 MiB` 分片 / `8 MiB` 阈值可恢复分片传输与原子 resume sidecar；HTTP `401/403/404/410` 映射为 `wechat.resource_expired`，`429` 映射为 `wechat.risk_control`。
- **`image` / `audio`**：单文件可恢复传输，过滤 HTML/JSON 错误页并根据文件头魔数写入准确 MIME 类型（`image/jpeg`/`png`/`webp`/`gif`/`avif` 或 `audio/mp4`/`mpeg`/`ogg`）。
- **`images`（图集轮播）**：使用独立可恢复图集临时目录逐张拉取并记录进度，完成后经 `WriteZipAtomicContext`（`zip.Store` 零重压缩、支持取消）原子打包为 `.zip`。

### 4.2 `moov` 感知的 ISAAC64 前缀流式解密

对带有 `DecodeKey` 且原始临时文件尚未通过视频魔数校验的加密流（`internal/download/wechat/decryptor.go`）：

1. 先调用 `DecryptPrefix` 在内存中依次尝试候选加密前缀长度（`128 KiB`、`512 KiB`、`2 MiB`、`8 MiB`），按文件总大小执行 32/64 位 MP4 box 校验。
2. **`moov` 感知校验（`validateMoovBox`）**：解析 `moov` 及其子 box（含跨越候选 `encLen` 边界的 `trak` 子 box），防止当真实 `encLen` 大于 `128 KiB`（如 `512 KiB`）时仅因 `ftyp` + `moov` 头合法而被误判通过、导致剩余 `moov` 仍处加密态。
3. 校验失败立即返回 `wechat.decrypt_failed`，不触碰原密文且不产生大文件全量拷贝；校验通过后以单遍常量内存流式拷贝（`writeDecryptedTemporaryWithContext`）生成独立 `.decrypt` 临时文件并边写边算 SHA-256。
4. 通过格式、大小和 SHA-256 校验后调用 `PublishFinal`，先持久化 publish intent，再无覆盖发布到 `OutputPathAllocator` 预留路径并原子提交 `completed`。

### 4.3 本地离线解密工具

`app_wechat_yuanbao.go` 暴露 `SelectEncryptedVideoFile()` 与 `DecryptWechatVideoFile(inputPath, decodeKey)`，供「视频号」页面离线解密已有加密视频文件：

- 先调用 `VideoDecryptor.DecryptPrefix(inputPath, decodeKey)` 在内存中完成密钥解析、前缀解密与 `moov` 感知 MP4 容器校验：若密钥错误或文件无效，毫秒级快速失败，不产生 GB 级无效磁盘拷贝，也不触碰原文件。
- 校验通过后在源文件同目录（若只读则回退至用户下载目录）创建隐藏临时文件 `.easydownload-decrypt-*.mp4`，单遍写出已解密前缀并 `Seek` 流式拷贝剩余密文尾部（`io.Copy` + `Sync`），绝不原地修改用户原文件。
- 最后通过 `publishNonClobberingDecryptedFile`（优先 `os.Link` + 删除临时文件，不支持硬链的文件系统回退检查不存在后 `os.Rename`）无覆盖发布为 `<原文件名>_decrypted.mp4`（重名自动递增编号）。

---

## 5. 停止、清理与恢复

- pause / cancel / remove 立即返回带任务版本围栏 `(instance, generation, revision)` 的 accepted receipt，终态通过 `download:lifecycle` 发布。
- Coordinator 必须等待 Fetch / 解密 / 图集打包 worker 退出：pause 与 shutdown 保留加密/未加密 partial、`.resume.json`、`.multipart` 与图集临时目录；cancel 与 remove 恰好清理一次所有任务专属临时产物（含 `.decrypt` 与 `.assemble.tmp`）。
- 任务状态持久化在 `downloads.v2.json`（旧 `downloads.json` 不导入且保持原样）。重启后凭 `PlatformData` 恢复，未知 `PlatformDataVersion` 严格 fail-closed；若最终产物已原子发布但完成快照尚未提交，启动恢复时按 publish intent 的 size/SHA 认领。
