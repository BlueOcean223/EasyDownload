# 安全边界与下载可靠性说明

本文档记录 EasyDownload 当前内部 API、MITM 代理、设置事务、检测列表和 v2 下载引擎的安全/可靠性边界。涉及代理、设置、下载队列、断点续传或状态持久化时，应同步更新本文档。

## 1. 本地服务安全边界

### 1.1 Internal API

Internal API 仅监听本机回环地址：

```text
127.0.0.1:{apiPort}
```

浏览器可访问的内部路由默认需要启动时随机生成的 token：

- API 读写路由（`POST /api/detect`、`GET /api/videos`、`POST /api/clear`）严格要求 Header `X-EasyDownload-Token: <token>`，不接受 URL query token，防止凭据泄露到日志或历史记录；`/api/detect` 请求体同时受 `1 MiB` `MaxBytesReader` 上限约束。
- 媒体代理路由（`GET /api/proxy-image`、`GET /api/proxy-media`）支持 `X-EasyDownload-Token` 或用于 `<img>` / `<video>` 元素的 `?token=<token>`。

`/api/health` 仅用于健康检查，不需要 token。

CORS 不使用 `*`，只允许桌面前端、本地开发地址和已知注入来源。未带合法 token 的跨站请求即使能到达本机端口，也不能读写内部数据。`Start()` 在返回前同步完成本地回环端口监听并设置 `ReadHeaderTimeout` / `IdleTimeout`。

### 1.2 图片/媒体代理

`/api/proxy-image` 用于前端封面和图片预览。为避免 SSRF 和主动内容 XSS，它会：

- 只允许 `http` / `https`
- 请求前解析目标主机 IP
- 阻止 localhost、回环地址、私网地址、link-local、multicast、unspecified、CGNAT 等地址
- 自定义 Dial 时再次校验解析结果，避免 DNS 变更绕过
- 限制图片最大 20MiB，并随请求上下文取消及时中止上游拉取
- 仅放行安全位图 MIME 白名单（`jpeg`/`png`/`webp`/`gif`/`avif`/`bmp`/`ico`/`apng`/`heic`/`heif`/`tiff`），显式拒绝 `image/svg+xml` 与非图片类型；响应附带 `X-Content-Type-Options: nosniff` 与 `Content-Security-Policy: default-src 'none'; sandbox`
- 限制重定向次数，并对重定向目标重复校验

`/api/proxy-media` 仅允许已知抖音/字节系媒体域名，复用同一 SSRF 防护 `safeDialContext` 并在每次重定向跳转时重新校验目标域名（最多 5 跳），限制响应 `Content-Type` 为安全音视频/流媒体类型并附带 `X-Content-Type-Options: nosniff`，支持转发 `Range` 请求供预览播放使用。

### 1.3 本地进程与操作系统交互安全

- Windows 桌面通知（`internal/tray/notification_windows.go`）通过环境变量向静态 PowerShell 脚本传参并以 XML `CreateTextNode` 写入标题与内容，杜绝标题/文件名导致的 PowerShell 命令注入。
- 本地文件/目录打开（`internal/utils/open_windows.go`、`open_other.go`）先校验目标存在且类型匹配（目录/普通文件）；Windows 直接调用 `shell32.dll` `ShellExecuteW` 替代 `cmd /c start`，Unix/macOS 启动后异步回收子进程。
- `douyin-open-cli` 参数传递校验禁止 `-` 前缀和控制字符，且对非幂等的 `auth login --begin` / `auth logout` 禁用自动重试。

## 2. MITM 代理、CA 证书与系统代理边界

### 2.1 MITM 域名白名单与内容安全

代理仅监听本机回环地址：

```text
127.0.0.1:{proxyPort}
```

CONNECT 处理采用严格白名单：只有 `MITMDomains()` 中的页面/脚本域名会被 MITM 解密，用于微信视频号脚本注入和页面检测。其他 HTTPS 域名默认 `OkConnect` 原样隧道透传。

当前 MITM 白名单：

- `channels.weixin.qq.com`
- `res.wx.qq.com`
- `res2.wx.qq.com`

（历史域名 `wxapp.tc.qq.com` 已移除；视频 CDN 域名 `finder.video.qq.com`、`findermp.video.qq.com`、`szextshort.weixin.qq.com`、`mpvideo.qpic.cn` 与其他 HTTPS 流量均不做 MITM，以避免影响播放性能和扩大隐私边界。）

关键安全边界：

- 代理实例使用独立的 `okConnect` / `mitmConnect`，不修改 `goproxy` 包级全局状态；所有域名匹配正则均严格锚定主机边界。
- 虚拟端点 `/res-downloader/wechat` 仅在 HTTPS `channels.weixin.qq.com` 主机上生效，常量时间校验每会话随机注入的 `X-EasyDownload-WeChat-Token` 反 CSRF 令牌并限制请求体大小为 `4 MiB`；注入脚本的诊断 trace 严格受 `window.__easydownload_debug__`（与 `proxyDebug` 联动）门控，非调试态零 trace 上报。
- HTML 改写仅作用于白名单页面，剥离 `Alt-Svc`、`Content-Security-Policy` / `Content-Security-Policy-Report-Only` 响应头及 `<script integrity=...>` SRI 属性，下发 `Cache-Control: no-store`；标签查找使用纯 ASCII 大小写折叠避免多字节 Unicode 切片越界；JS 响应改写显式跳过 `wasm_video_decode` 解码器脚本；HTML/JS 响应检查与解压均受 `32 MiB` 上限保护，超限或不支持编码直接完整透传原始流。
- 本地代理通过 `NonproxyHandler` 在 `http://127.0.0.1:{proxyPort}/proxy.pac` 提供无缓存 PAC 脚本：将 `MITMDomains()` 路由至 `PROXY 127.0.0.1:{proxyPort}`；当存在有效上游代理（显式 `upstreamProxy` 或自动级联 `autoUpstreamProxy`，且非自循环）时，保持短主机名、`localhost`、`*.localhost`、`*.local`、回环、RFC1918 私网与链路本地/ULA 地址 `DIRECT`，并将其余外部流量级联至 `<PROXY|SOCKS5> <upstream>; DIRECT`（无上游时其余主机返回 `DIRECT`）。
- 上游代理链同时支持 MITM HTTP 请求与透传 HTTPS `CONNECT` 隧道（HTTP/HTTPS `CONNECT` 与 SOCKS5/SOCKS5h）。`shouldBypassUpstreamHost` 对 `localhost`、`*.localhost`、`*.local`、回环、RFC1918 私网、链路本地及未指定 IP 强制直连；`isSelfProxyTarget` 与设置校验双重阻止指向本机 `proxyPort` 的自循环代理配置；所有日志与 `ProxyDiagnostics` 输出的代理 URL 均经 `RedactProxyURL` 脱敏内嵌密码（兼容无协议头与畸形 URL）。

### 2.2 Root CA 与 ECDSA 叶子证书 TLS 卫生

- **Root CA（`internal/proxy/cert.go`）**：2048 位 RSA 私钥、128 位随机序列号、`NotBefore: now - 24h`（防止时钟偏移）、10 年有效期、`BasicConstraintsValid: true`、`IsCA: true`、`MaxPathLenZero: true`、简洁无空项 Subject（`O=EasyDownload, CN=EasyDownload Root CA`），不在 Root CA 上附加 `ExtKeyUsage`。证书目录权限固定 `0700`，私钥先以 `0600` 原子写入后再发布 `ca.crt`。
- **ECDSA P-256 缓存叶子签发器（`internal/proxy/cert_signer.go`）**：为代理会话生成单份可复用 ECDSA P-256 叶子私钥，配合线程安全有界 LRU/TTL 缓存（上限 64 主机、TTL 24 小时），避免每次握手重复执行 RSA-2048 密钥生成。叶子证书固定 `NotBefore: now - 24h`、`NotAfter: now + 180d`、128 位随机序列号、`O=EasyDownload Local Proxy`、`IsCA: false`、`KeyUsageDigitalSignature`、`ExtKeyUsageServerAuth`、DNS/IP SAN 与 CA `AuthorityKeyId`。客户端与上游 TLS 均强制 `MinVersion: tls.VersionTLS12`，客户端 ALPN 固定 `["http/1.1"]` 以防止在非 H2 的 `goproxy` 路径上协商 HTTP/2。

### 2.3 macOS CA 证书信任域、MDM 回退与残留清理

在现代 macOS 上，经由 `osascript ... with administrator privileges`（`authtrampoline`）以 root 身份执行 `security add-trusted-cert -d` 或 `remove-trusted-cert -d` 会运行在无 UI 会话中，触发 `authd` 拒绝 `com.apple.trust-settings.admin` 并返回 `-60007`（`interaction not allowed`），导致证书残留在 `System.keychain` 且未被信任。

`internal/proxy/cert_darwin.go` 通过 Apple 规范路径彻底规避 `-60007`：

- **默认用户信任域（`login.keychain-db`）**：安装前先探测 `security user-trust-settings-enable`；未禁用时直接从 GUI 会话调用 `/usr/bin/security add-trusted-cert -r trustRoot -k <login.keychain-db> <ca.crt>`（不使用 `-d`，不经 `osascript`），由系统弹出单次原生 Touch ID / 密码框写入用户信任域。安装后签发 7 天临时 ECDSA P-256 叶子证书执行 `security verify-cert -p ssl -n channels.weixin.qq.com -L -q` 严格校验真实 SSL 信任链（仅当生成或写入临时叶子文件本身意外失败时才回退 basic 策略校验，显式 SSL 信任失败一律报错）。
- **MDM 禁用用户信任时的两步管理员回退与回滚**：若企业 MDM 显式禁用了用户级信任设置，则自动拆分为两步：Step 1 仅提权写入证书对象（`security add-certificates -k /Library/Keychains/System.keychain <ca.crt>`，不调用信任设置 API）；Step 2 直接在 GUI 会话调用非 root 的 `security add-trusted-cert -d -r trustRoot <ca.crt>`。若 Step 2 被取消或失败，立即尝试提权回滚删除（`delete-certificate -Z <sha1>`），避免留下未信任孤儿证书。
- **跨平台孤儿探测与双域清理（`CertStatus` / `UninstallCert`）**：
  - macOS：`CertStatus()` 同时检查信任校验结果、`login.keychain-db` 与 `/Library/Keychains/System.keychain`，返回 `installed`、`hasOrphan`、`trustDomain`（`user`/`admin`/`""`）与 `certPath`。`UninstallCert()` 先直接清理用户域信任与证书，再对历史/残留系统域按安全顺序清理：先在 GUI 会话直接执行 `security remove-trusted-cert -d`（`removeDarwinTrustCerts` 始终从钥匙串导出全部匹配 CN 证书再逐一移除信任，确保与本地 `ca.crt` SHA-1 不同的历史孤儿根证书也被彻底清除，绝不放进 `osascript`），最后仅提权执行 `security delete-certificate -Z <sha1>`。
  - Windows：`CertStatus()` 与 `UninstallCert()` 同时检查 `LocalMachine` 与 `CurrentUser` 的 `ROOT` 存储（`trustDomain` 区分 `system` / `user`），同时匹配本地 `ca.crt` 精确 DER 与 `isEasyDownloadRootCA`（`CN="EasyDownload Root CA"`、`O=["EasyDownload"]`）孤儿证书，即使本地 `ca.crt` 已删除或重新生成也可干净清理。代理运行期间仍禁止卸载 CA 证书。

### 2.4 系统代理共存、`StopProxy` 防断网与 `proxy_restore.json` 崩溃恢复

- **持久恢复备份（`internal/proxy/sysproxy_restore.go`）**：在 `global` 或 `pac` 模式修改系统代理前，先将原系统代理快照原子写入 `{appDataDir}/proxy_restore.json`（权限 `0600`，含 schema 版本、平台标识、`selfProxy`/`selfPac` 及原状态）。写入前会剔除任何指向 EasyDownload 自身监听端口或 `/proxy.pac` 的记录；若磁盘已存在有效备份则保留其原始基线，若检测到损坏、版本不兼容或跨平台异常的备份文件则记告警并以当前净快照覆盖（或于崩溃恢复阶段删除并回退至残留端点直检）。
- **平台精准接管与共存**：
  - macOS（`sysproxy_darwin.go`）通过 `scutil --nwi` 与 `networksetup -listnetworkserviceorder` 定位活跃网络服务（探测失败时回退全部服务），合并保留原有绕过域并补齐 `localhost`、`127.0.0.1`、`::1`、`*.local` 与 RFC1918 / 链路本地网段。
  - Windows（`sysproxy_windows.go`）完整快照并还原 `HKCU\...\Internet Settings` 下的 `ProxyEnable`、`ProxyServer`、`ProxyOverride` 与 `AutoConfigURL`，修改后即时通知 WinINet 与 WinHTTP。
  - `StartProxy` 启动前调用 `DetectPreExistingProxy` 自动探测已存在的 Clash / Mihomo / Surge 系统代理并作为临时 `autoUpstreamProxy` 自动级联（用户显式 `upstreamProxy` 优先，`Stop()` 自动清空），在 `global` 与 `pac` 模式下均可无缝共存；`manual` 模式完全不修改操作系统代理设置。
- **无破坏停止、防断网保护与启动自愈**：`Disable()` 先检查当前 OS 代理是否仍指向 EasyDownload；若用户或第三方代理工具已接管，则直接清理本地状态与备份文件，零授权弹窗且绝不覆盖第三方代理。当 `StopProxy()` 调用 `systemProxy.Disable()` 失败（例如用户取消 macOS 网络代理授权弹窗）时，刻意保持本地代理继续监听并返回错误，避免系统代理仍指向已关闭端口造成全机断网。应用正常退出时先执行 `Disable()` 再停止本地代理监听；若发生崩溃或强杀，下次启动时 `RecoverStaleProxy()` 自动读取 `proxy_restore.json`（或清理残留的本机 `127.0.0.1:{proxyPort}` / `/proxy.pac` 指向）恢复网络。

## 3. 下载队列与状态持久化

`DownloadManager` 只负责平台无关的调度、生命周期和持久化。`maxConcurrent` 控制并发数，超额任务保持 `pending`；同一任务任意时刻最多有一个 active generation。平台适配器从深复制快照读取 `PlatformData`，只能通过绑定 generation 的 execution context 汇报 progress、checkpoint、artifact、error 和最终发布。

### 3.1 v1 / v2 文件和恢复边界

新任务状态写入：

```text
{appDataDir}/downloads.v2.json
{appDataDir}/downloads.v2.json.lkg
```

旧版 `{appDataDir}/downloads.json` 是 v1 回滚资产：新版本不读取、不导入、不移动也不覆盖它。检测到非空 v1 文件时，下载页显示一次 `download.legacy_state_preserved` 提示，明确给出 v1/v2 路径和可回滚状态。回退旧版本仍可读取未修改的 v1；重新升级后继续读取此前的 v2。

v2 使用带 `schemaVersion` 和单调 `revision` 的完整任务快照：

- manager 在同一锁域捕获某个 revision 的不可变快照；删除任务也产生更高 revision 的“不含该任务”快照。
- `TaskStore` 串行提交，只接受更高 revision，迟到写不能让旧状态或已删除任务复活。
- 写入采用同目录临时文件、flush/sync、平台安全的原子 replace；replace 后的目录 sync 失败作为已提交诊断处理，避免磁盘与内存分叉。
- 主文件缺失或损坏时可读取完整 LKG；未知 v2 schema 直接 fail-closed，不拿旧 schema 猜测恢复。
- 原本 `running` 且没有已发布主产物的任务恢复为 `paused`；若主最终产物已经原子发布，恢复阶段认领产物并标记 `completed`，不会再次执行 adapter。
- `PlatformData` 保存创建时执行输入，`PlatformCheckpoint` 单独保存运行时恢复点；所有 adapter 在解码私有数据前都要求当前 `PlatformDataVersion`，未知版本 fail-closed，不能用 v1 结构猜测执行。持久化字段为 `progress` 和 `lastError`，公共 Wails DTO 对应 `progressSummary` 和 `lastErrorDetail`。

### 3.2 输出路径和最终发布

`OutputPathAllocator` 在任务创建时为所有活跃任务预留最终路径，默认冲突策略为 `auto_rename`。任务专属临时路径不得共用；外部文件或另一个任务占用同名路径时重新分配，不能覆盖。

适配器只能下载或生成临时文件。`PublishFinal` 先持久化包含 generation、临时路径、最终路径、size 和 SHA-256 的 publish intent，再用 no-replace 方式发布，最后在同一个更高 revision 中原子记录主 final artifact 与 `completed`。如果进程在 move 后、完成快照前崩溃，恢复逻辑校验 size/SHA 后认领既有最终文件；无法证明身份时 fail-closed。

### 3.3 异步停止与清理

Wails 的 pause/cancel/remove 请求立即返回 typed accepted receipt，包含 operation ID、effective reason、execution state、operation revision 和 task instance/generation/revision；终态通过 `download:lifecycle` 事件到达。Pause/Resume/Cancel/Retry/Remove 命令带调用方观察到的 instance/generation，后端在同一锁域 compare-and-act，旧卡命令不能操作 remove 后复用同 ID 的新任务。排队时即预留 execution generation，自动 dispatch 复用该 generation，因此排队卡片在首个进度事件前仍可可靠取消。重复停止请求复用同一 operation，pause/cancel 可升级为 remove。

`download:start/progress/complete/error` 的公共任务快照携带 manager-wide task instance、execution generation 和 task-event revision；membership capture、payload copy 和 revision 分配在相应锁域内线性化。lifecycle receipt/event 也携带 task version fence；terminal event 额外携带同版本完整公开任务快照，确保 publish-vs-stop 竞态仍把最终 artifact、重分配路径、100% progress 和已清理错误送到 UI。前端分别按 lifecycle revision 收敛 operation、按 `(instance, generation, revision)` 收敛 task payload：匹配的旧 payload 不能阻止 operation 结束；retry/resume 只能由更高 generation 打开终态；remove tombstone 只能由同 ID 的更高 instance 穿过；旧对象迟到的 start、receipt 或 removal 都不能复活、停止或删除新对象。

停止 coordinator 先取消并等待真实 worker 退出，再用独立 bounded context 执行 cleanup：

- pause 和 shutdown 保留可恢复 partial/sidecar，不做破坏性 cleanup。
- cancel 和 task removal 在 join 后恰好 cleanup 一次；remove 只有在“不含该任务”的快照持久化成功后才发布 removed 终态。
- worker 或 cleanup 超时不会假装完成，任务保持 `stopping` 并发出结构化诊断，后台 coordinator 继续收口。
- stop 开始后，旧 generation 的迟到 progress/artifact/checkpoint/complete 全部被拒绝。
- 前端对 completed/failed/removed 保留带 task version 的终态 marker；completed/failed 只能由同 instance 的更高 generation 清除，removed tombstone 只能由更高 task instance 清除。

## 4. Fetch 文件传输边界

平台文件字节传输统一走 composition root 注入的同一个 `internal/download/fetch.Fetcher`。Fetch 不承载平台 JSON/API 语义，也不直接发布最终文件；成功结果始终是经过 size/SHA 校验的临时文件，随后由 adapter 调用 manager 的 `PublishFinal`。

### 4.1 共享代理感知传输层（`fetch.NewProxyAwareTransport`）

composition root 通过 `fetch.NewWithProxyProvider` / `fetch.NewProxyAwareHTTPClient`（`internal/download/fetch/fetch.go`）为 `DownloadManager`、微信探测客户端（`wechat.Handler`）、`YuanbaoClient` 与自动更新器提供统一的动态代理感知传输层：

- **动态按请求解析代理**：每次出站请求实时读取 `ProxyConfigProvider`，优先使用用户显式启用的 `upstreamProxy`，其次复用运行中代理自动级联的 `EffectiveUpstreamProxy()`（如 Clash/Mihomo），未设置时回退 `http.ProxyFromEnvironment`，支持 `http`、`https`、`socks5`、`socks5h` 协议且运行期切换无需重建 `fetch.Client`。
- **回环与内网强制旁路**：`shouldBypassProxyHost` 对 `localhost`、`*.localhost`、`*.local` 以及回环、RFC1918 私网、链路本地与未指定 IP 字面量始终返回直连（`DIRECT`），避免本机/局域网请求误入上游代理。
- **自循环防护**：与设置校验（拒绝 `upstreamProxy` 指向本机 `proxyPort`）及 `ProxyServer` 运行期 `isSelfProxyTarget` 检查配合，避免 EasyDownload 代理开启期间产生回环死循环。

### 4.2 断点续传、镜像与可恢复分片

断点续传身份由 `ResourceIdentity`、ETag/Last-Modified validator 和原子 sidecar 共同约束。当平台明确提供稳定的逻辑资源键 `ResourceIdentity.Key`（例如短期签名 CDN 链接在暂停恢复后刷新）时，sidecar 按 `ResourceKey` 匹配逻辑实体并优先尝试与上次 `SelectedURL` 同源/同路径的镜像，但仍严格要求 `If-Range`、强 ETag/Last-Modified validator、总长和 `Content-Range` 一致；未提供 `ResourceIdentity.Key` 时维持精确 `SelectedURL` 匹配。sidecar 缺失、损坏、身份变化或 validator 不可信时安全清空 partial（含 `.multipart` 分片目录）并发出显式 progress reset，绝不拼接无法证明属于同一资源的字节。`416` 只有在本地长度与可信远端总长及 validator 完全一致时才成功；当 CDN 在 `416` 响应中省略 validator 或 `Content-Range` 且本地长度已等于记录总长时，会额外发起 1 字节尾部 `GET Range`（带 `If-Range`）探测并校验响应 validator、总长及磁盘尾字节一致后才确认完成。

`EquivalentMirrorURLs` 只接受平台明确声明为同一字节实体的 CDN 镜像，并继续执行同一身份校验。清晰度、媒体候选、API 路径、登录态等语义 fallback 留在平台 adapter。Fetch 仅对单资源的网络中断、短读和明确允许的状态码做短重试；`429` 默认不重试，只有 adapter 在 `RetryableStatusCodes` 显式允许时才重试。

每次 HTTP attempt 都有 no-progress watchdog，默认两分钟；等待响应头或响应体长期没有新字节会返回结构化 timeout。安全重试前会重建或校验 Range 和 sidecar，并在需要完整重下时发 reset；持续收到字节会刷新 watchdog。

- multipart 必须显式启用，且满足：

  - Range 支持以 `GET Range` 探测结果为准，不能只信 `HEAD Accept-Ranges: bytes`；已知总长低于阈值或单片大小、或磁盘已存在匹配的顺序续传文件时直接走顺序下载避免多余探测；当探测收到 `200 OK` 时直接消费当前响应避免重复请求。
  - 每个 chunk 必须返回 `206`，并校验 `Content-Range` 起止范围和总大小。
  - chunk 短读返回 `io.ErrUnexpectedEOF`。
  - 所有 part 必须共享同一 validator 和总大小，单个 part 先写入 `.partial` 并在完整校验后原子替换落盘，全部通过后经原子临时文件组装为最终临时产物；分片数计算具备溢出与上限（10000）保护。
  - 开启 `ResumePolicy.Enabled` 时，暂停/网络中断/超时保留 `.multipart` 目录中的已完成分片与已刷盘 `.partial` 分片；恢复时校验 sidecar 身份、`ETag`/`Last-Modified`、总长与 `MultipartPartSize` 全部一致后跳过已完成分片并对 `.partial` 分片按字节偏移继续请求（若已组装临时文件存在且校验一致则直接复用）；发生身份或完整性错误时立即清空分片并安全重下。
- 当前 B 站（DASH 与工坊大文件）、抖音（视频）、小红书（视频与 LivePhoto）、微信视频号（大视频）与通用下载适配器均对大文件启用 4 MiB 分片 / 8 MiB 阈值 / 4 并发的可恢复分片传输，并在取消/删除时完整清理 `.tmp`、`.resume.json`、`.assemble.tmp` 与 `.multipart` 残留；图集打包统一使用支持取消与 `zip.Store` 零重压缩的 `WriteZipAtomicContext`，仅在 `PublishFinal` 成功后记录式清理临时目录。

## 5. 平台凭据隔离、Context 与临时浏览器边界

### 5.1 Bilibili context、凭据和 FFmpeg

Bilibili 的分 P/playurl API 解析和 FFmpeg 合并都传播任务 context，pause/cancel 可以中止正在等待的 API 或外部进程；默认 API client 的请求上限为 30 秒。playurl 的 HTTP/B站业务码会稳定分类为 `bilibili.auth_required`、`bilibili.risk_control` 或 `bilibili.resource_expired`。pause 保留临时 `.m4s` 与 sidecar；cancel/remove 在 worker 退出后按最终输出路径派生的任务专属路径清理。

SESSDATA 只用于 Bilibili API/auth 请求和权限判断，不发送给媒体 CDN Fetch 请求；二维码轮询成功时把 SESSDATA 存入后端凭据状态，但公开的 QR status DTO 不返回该 Cookie。completion 必须由 `PublishFinal` 的原子 artifact/completed 快照产生，adapter 返回成功但没有主 final artifact 不会被 manager 误判完成。

下载完成通知受 `showNotification` 设置控制。

### 5.2 腾讯元宝凭据隔离与临时 CDP 浏览器安全边界

视频号零证书分享链接模式采用严格自备个人账号（BYO Account）与最小权限隔离（`internal/infra/credential/credential.go`、`internal/download/wechat/yuanbao.go`、`yuanbao_cdp.go`）：

- **凭据最小化提取与安全存储**：`ParseYuanbaoCookieInput` 仅从原始 Cookie、HTTP 请求头或 `Copy as cURL` 命令中提取并校验 `hy_user`、`hy_token` 与可选 `hy_source`（默认 `web`），剔除一切无关浏览器 Cookie 并拒绝控制字符/非法字符。归一化结果存入系统钥匙串（键 `yuanbao_cookie`；钥匙串不可用时降级至 `~/.easydownload/.credentials.enc`，目录 `0700`、文件 `0600`、AES-256-GCM 加密）。原始 Cookie 绝不写入日志，也不通过 `GetYuanbaoAccountStatus` 等 Wails DTO 回传前端（仅返回脱敏后的 `maskedUserId`）。
- **严格域隔离**：元宝凭据及由 `hy_user` 派生的 `X-Id` / `T-Userid` 请求头仅附加在 Step 1 请求 `POST https://yuanbao.tencent.com/api/weixin/get_parse_result` 上；匿名预览、Step 2 请求 `channels.weixin.qq.com/finder-preview/api/feed/get_feed_info`、有界 `Range: bytes=0-0` 体积探测以及后续媒体 CDN 下载均使用无 `Jar` 的 `cookieFreeClient()` 并显式删除 `Cookie`、`X-Id`、`T-Userid` 请求头，绝不向微信域名或第三方 CDN 泄漏元宝凭据。
- **仅限回环的临时 Chrome/Edge CDP 扫码会话**：`YuanbaoQRLoginManager` 启动本地无头浏览器时强制绑定 `--remote-debugging-address=127.0.0.1` 与系统分配的随机回环端口，使用独立临时目录（`os.MkdirTemp("", "easydownload-yuanbao-cdp-*")`），并启用 `--disable-extensions`、`--use-mock-keychain`、`--password-store=basic` 与 `--no-proxy-server`；CDP HTTP 与 WebSocket 客户端显式设置 `Proxy: nil` 仅直连本机回环。`Fetch.enable` 响应拦截仅限定微信开放平台扫码与长轮询 URL，且在 `defer` 中始终放行响应防止浏览器卡死。`lifecycleMu` 串行化启动/取消/退出：确认登录、超时（3 分钟 TTL）、用户取消（`CancelYuanbaoQRLogin`）或应用退出（`App.shutdown`）时确定性执行进程树终止（Unix 通过 `Setpgid: true` 向 `-pid` 发送 `SIGTERM`/`SIGKILL`，Windows 使用 `HideWindow: true` + `taskkill /PID <pid> /T /F`）并删除临时配置目录（含 Windows 文件句柄释放重试）；应用启动与会话启动前调用 `CleanupStaleCDPProfiles()` 清理超过 30 分钟的残留临时目录。
- **防风控限速、缓存边界与直接媒体安全校验**：Step 1 通过单槽信号量强制串行与 `5s` 最小间隔；`DownloadWechatShareMedia` 仅从后端有界缓存（最多 32 条、15 分钟 TTL、读写深拷贝）解析媒体 URL，由 `IsValidDirectMediaURL` 拦截 `localhost`、`*.local`、回环、私网、链路本地、多播、未指定与 CGNAT（`100.64.0.0/10`）主机、含 `userinfo` URL 及直播流清单，并在下载前预检 `Content-Type` 拒绝错误页；同时通过 `NormalizeSingleLineTitle` 与日志 `%q` 转义防止抓取的外部多行标题注入伪造日志行。

## 6. 检测列表边界

检测候选由后端 `DetectionStore` 维护。领域 ID 使用 `source + platform + stable platform/page identity`，只有缺少稳定身份时才保守使用规范化 URL/hash；微信 adapter 单独处理 signed URL 的已知稳定参数。candidate 以 opaque ID 合并 URL/format/quality，Store 负责字段补全、默认候选、当前项、排序和最多 100 项的容量淘汰。

每次 upsert、remove 或 clear 都递增 revision 并发布 `inserted/updated/removed/cleared` change，change 内携带完整权威快照。前端先订阅事件再请求初始数据，只接受更高 revision 并整体替换列表，不复制平台合并规则。

媒体 URL、请求 headers、decode key 和原始 platform content ID 只存在于后端。HTTP/Wails DTO 只暴露渲染信息、加密提示和 opaque candidate ID；`StartDetectedDownload(detectionID, candidateID)` 在后端解析私有候选并创建 v2 task。

完整微信检测、encrypted temporary、derived decrypt temporary 和发布流程见 [微信视频号检测与下载原理](wechat-channels-download-principle.md)。

## 7. Settings 事务边界

设置只通过 `GetSettings` / `UpdateSettings` 读写。`settings.Module` 串行执行 patch、normalize、纯内存 validate、effect plan 和原子配置提交；配置先落盘成功再替换内存，commit 前取消会逆序 rollback，commit 后取消返回成功 warning。下载目录的创建与可写性探测不属于纯校验，只在 `downloadDir` 实际变化时由 critical reversible effect 的 preflight 执行；主题、语言、并发数等无关更新不会访问当前下载目录。

副作用分为：

- critical reversible：必须成功，配置提交失败时用独立 bounded context 回滚。
- deferred：设置已提交，但通过带 scope/fields 的 `restartRequirements` 提示 app 或 proxy 重启。
- best-effort：失败不推翻已提交设置，通过 `warnings` 和 `settings:diagnostic` 暴露。

运行中的 `proxyPort` 与 `proxyMode` 变更返回 `scope=proxy`，代理停止态下均可直接 live apply（声明为 `FieldEffectDynamic`）；`apiPort` 使用 `scope=app`；`upstreamProxy`、`useUpstreamProxy` 与 `proxyDebug` 属于 `FieldEffectCritical` 立即生效并支持回滚。`app.go` 不保存用户设置镜像，Settings 模块不依赖 Wails。

## 8. 安装器与自动更新安全边界

EasyDownload 通过 GitHub Releases 发布 Windows 用户级 NSIS 安装程序（`EasyDownload-windows-amd64-setup.exe`）、Windows 便携压缩包（`EasyDownload-windows-amd64.zip`）、macOS 拖拽式 DMG（`EasyDownload-macos-universal.dmg`）与 macOS 更新压缩包（`EasyDownload-macos-universal.zip`），同时附带 `latest.json`、`latest.json.sig` 与 `SHA256SUMS.txt`。

- **单一版本源**：运行时版本统一由 `internal/version.Version`（CI 通过 `-ldflags` 注入）提供，`GetAppInfo().Version` 不再受历史 `config.json` 滞后版本影响。
- **Ed25519 签名与 fail-closed 校验**：
  - 发布流水线通过 `cmd/update-tool` 生成 `latest.json` 并用仓库 Secret `UPDATE_SIGNING_KEY` 签发 `latest.json.sig`，同时将派生公钥注入正式发布二进制。
  - 客户端默认请求 `https://github.com/BlueOcean223/EasyDownload/releases/latest/download/latest.json`（避开未鉴权 `api.github.com` 限流），复用应用配置的 `upstreamProxy`（HTTP/HTTPS/SOCKS5/SOCKS5h）或系统环境代理。
  - 所有清单与更新包 URL（含重定向每一跳）均强制 HTTPS 且限定官方 GitHub 域名白名单（`github.com`、`api.github.com`、`objects.githubusercontent.com`、`objects-origin.githubusercontent.com`、`release-assets.githubusercontent.com`、`github-releases.githubusercontent.com`）。
  - 启用内置公钥的发布版本采用严格 fail-closed：缺少或未通过 Ed25519 验签时直接中止；未配置公钥的开发构建仅允许展示版本提示并引导至发布页，拒绝自动下载/执行。
  - 下载过程单遍计算 SHA-256 并限制最大体积，应用更新前再次校验磁盘文件大小与 SHA-256；便携 ZIP 解包拒绝 Zip Slip 路径穿越与符号链接。
- **平台原子替换与受限降级**：
  - Windows NSIS 用户级安装默认落盘 `%LOCALAPPDATA%\Programs\EasyDownload`，静默升级传参 `/S /RELAUNCH /D=<installDir>`（`/D=` 置于末尾且不加引号）并在覆盖前等待旧进程释放句柄；卸载保留用户配置、证书和下载目录。
  - Windows 便携版与 macOS `.app` 由已校验的新版二进制以无界面 `--apply-update` 模式等待旧 PID 退出后执行同卷备份 + 原子切换 + 失败回滚，随后拉起新版本并执行固定路径范围的 `--cleanup-update` 清理（不接受任意外部删除路径）。
  - macOS 从只读 DMG、`/AppTranslocation/` 隔离目录或不可写路径运行，以及开发构建环境，自动降级为打开已校验 DMG/安装程序或跳转发布页；重启更新始终经由 `RequestQuit()` 完整还原系统代理与落盘下载状态。

## 9. 验收命令

```bash
go test ./...
go vet ./...
go test -race ./internal/download/...
cd frontend && npm run test
cd frontend && npm run typecheck
cd frontend && npm run build
```
