# EasyDownload

[English](README_EN.md) | 简体中文

一款简洁易用的桌面视频下载器，支持微信视频号、B站、小红书、抖音等多平台内容下载。

## 功能特点

- **聚合链接下载（首页）**：单一入口自动识别 B站、抖音、小红书与**微信视频号分享链接（`weixin.qq.com/sph/...`）**、分享口令与裸 ID，自动切换对应平台专属解析视图
- **微信视频号双轨下载**：
  - **零证书分享链接模式（推荐）**：首页直接粘贴视频号分享短链即可匿名预览，绑定个人腾讯元宝账号（支持应用内 Chrome/Edge 实时扫码或粘贴 Cookie / Copy as cURL）后免装证书、免改代理直下无加密 H.264/H.265 视频（含体积探测）、图文轮播与 BGM
  - **按需 MITM 嗅探与离线解密**：独立「视频号」页面支持桌面边刷边下与多档原画规格展示；macOS 默认单次授权写入用户钥匙串（`login.keychain-db`）并支持跨平台孤儿证书检测/清理；支持**全局代理 / PAC 分流 / 仅监听**三种代理模式，自动级联 Clash/Mihomo 上游代理（含 PAC 共存）、具备 `proxy_restore.json` 崩溃恢复与停止代理防断网保护；内置三段式实时代理诊断条与**本地视频极速离线解密**工具
- **B站视频下载**：支持 BV/av 号、b23 短链、普通视频/活动页链接、番剧/影视（ep/ss/md）、合集/系列/播单、课堂课程与工坊订单下载，支持多画质与多选批量入队
- **抖音下载**：支持抖音视频下载、图集作品预览与局部下载（原依赖官方 `douyin-open-cli` 的评论区原图功能因上游暂移评论命令已临时隐藏，代码保留待观察）
- **小红书下载**：支持小红书视频和图片笔记下载
- **极简原生界面**：顶部居中分段导航、高对比深浅双主题与统一平台账号中心
- **可靠下载**：内置下载队列、断点续传、状态持久化和失败/取消分组
- **本地安全边界**：内部 API 和代理默认只监听 `127.0.0.1`，并对浏览器访问加 token 校验
- **原生安装包与自动更新**：提供 Windows NSIS 用户级安装程序（免 UAC）、macOS 拖拽式 DMG 及应用内自动更新（Ed25519 清单验签 + SHA-256 校验，受限环境自动降级为打开安装包）

## 预览截图

### 极简首页（深浅双主题）

| 深色主题 | 浅色主题 |
| :---: | :---: |
| ![深色主题主界面](assets/images/home-dark.png) | ![浅色主题主界面](assets/images/home-light.png) |

### 支持平台一览
![支持的解析平台](assets/images/supported-platforms.png)

### B站解析与下载
![B站解析工作区](assets/images/bilibili-parse.png)

### 抖音解析（评论区原图功能当前临时隐藏）
![抖音解析与评论区原图界面示意](assets/images/douyin-parse.png)

### 统一下载队列
![下载队列页面](assets/images/downloads.png)

### 微信视频号按需嗅探
![视频号按需嗅探引导](assets/images/wechat-channels.png)


## 技术栈

- **前端**: Vue 3 + TypeScript + Naive UI + Tailwind CSS
- **后端**: Go
- **桌面框架**: Wails v2

## 使用说明

### 聚合链接下载（B站 / 抖音 / 小红书 / 微信视频号分享链接）

应用启动后默认进入「链接下载」首页，无需手动切换平台：

1. 直接粘贴 B站、抖音、小红书或微信视频号的链接、分享口令或 ID（如 `BV...`、`b23.tv`、`v.douyin.com`、抖音作品 ID、`xhslink.com`、24 位小红书笔记 ID 或 `weixin.qq.com/sph/...` 视频号分享链接），输入框会实时识别平台
2. 按回车或点击「解析」即可加载对应平台专属工作区：
   - **微信视频号（零证书直下）**：支持 `weixin.qq.com/sph/...` 与 `channels.weixin.qq.com/finder-preview/pages/sph?id=...` 分享链接；未登录可先预览作者、封面与互动数据，在顶栏「平台账号」或结果卡片内绑定个人腾讯元宝账号（支持应用内调用本机 Chrome/Edge 扫码登录，或手动粘贴 Cookie / `Copy as cURL`）即可免装证书直接下载无加密 MP4（H.264/H.265）、图文轮播与 BGM
   - **B站**：支持普通视频/多P、番剧、合集/系列/播单、课堂与工坊订单（整单 ZIP 或单文件下载）；点击顶栏「平台账号」扫码解锁 1080P / 4K 画质
   - **抖音**：免登录直连解析视频与图集作品，支持视频清晰度选择、图集预览与局部下载
   - **小红书**：免登录直连解析视频笔记与高清图文集，支持单选图片或整篇打包 ZIP

### 视频号嗅探（按需启用 MITM 与离线解密）

> 公开视频号作品推荐直接在「首页」粘贴分享链接免证书下载（同时兼容微信 4.2 LiteApp 灰度）；若需抓取无分享链接视频、多档原始画质或桌面边刷边下，再按需启用本模式。

1. 点击顶部导航切换至「视频号」页面
2. 首次访问且未安装 CA 证书时，页面内会展示两步式引导：**安装 CA 根证书 → 启动本地代理**（macOS 默认单次 Touch ID / 密码写入当前用户钥匙串 `login.keychain-db`，并在设置页支持残留证书探测、一键清理与打开证书目录；Windows 支持管理员提权安装）
3. 在「设置 → 视频号代理与证书」可按网络环境选择代理接管模式：
   - **全局代理（`global`）**：自动探测并临时级联本机已运行的 Clash / Mihomo / Surge 等上游代理，无缝共存
   - **PAC 分流（`pac`）**：仅将视频号白名单域名交由本地代理处理，其余外网流量自动级联已有上游代理（如 Clash / Mihomo）或直连（本机回环与内网地址始终 `DIRECT`）
   - **仅监听（`manual`）**：只监听本地端口、不修改系统代理且零系统弹窗，适合在 Clash/Surge 中自定义规则分流
4. 代理开启后顶栏右侧显示运行状态胶囊，页面内实时展示三步诊断条（**代理收到流量 → 页面注入成功 → 已捕获视频**）及上下文排障提示；打开**微信 PC 端**浏览视频号即可自动捕获并解密下载，用完一键停止代理即可
5. 若手头已有加密视频文件与 `decodeKey`，可直接点击工具栏「本地解密」进行离线无损解密（先在内存校验密钥与容器前缀再单遍流式写出，错误密钥快速失败且不修改原文件）

> 代理和内部 API 默认只绑定本机回环地址。MITM 只作用于 `channels.weixin.qq.com`、`res.wx.qq.com`、`res2.wx.qq.com` 白名单域名，视频 CDN 和其他 HTTPS 流量默认原样透传；系统代理变更前会持久化 `proxy_restore.json`，异常退出重启后自动恢复网络；停止代理时若系统代理关闭失败（如取消 macOS 授权弹窗），会自动保持本地代理运行以防断网。

## 下载与安全说明

- 下载任务会进入统一队列；超过并发上限时保持等待，不会因为“并发已满”直接丢失。
- 新任务状态保存在本地数据目录的 `downloads.v2.json`，普通 URL、微信、B站、抖音和小红书任务都可凭持久化的 `PlatformData` 恢复；旧版 `downloads.json` 不自动导入且保持原样，任务页会显示一次保留/回滚提示。
- 个人腾讯元宝凭据仅提取最小字段（`hy_user` / `hy_token` / `hy_source`）并保存在系统凭据库（或加密降级文件），仅发往元宝解析接口，绝不发送给微信域名或媒体 CDN，也不回传前端。
- 图片代理会阻止 localhost、私网、link-local、metadata 等地址，避免被用于内网探测。
- 更多实现细节见 [微信视频号检测与下载原理](docs/wechat-channels-download-principle.md) 与 [安全边界与下载可靠性说明](docs/security-and-download-reliability.md)。

## 开发说明

### 环境要求

- Go 1.23+
- Node.js 20+
- Wails CLI v2.11.0

### 安装 Wails CLI

```bash
go install github.com/wailsapp/wails/v2/cmd/wails@v2.11.0
```

### 开发模式

```bash
wails dev
```

### 构建与安装包

```bash
wails build
```

构建产物位于 `build/bin/` 目录：

- **Windows NSIS 安装包**：运行 `wails build -platform windows/amd64 -nsis`（默认用户级安装，免 UAC 且支持应用内静默更新）
- **macOS DMG 安装包**：先执行 `wails build -platform darwin/universal`，再运行：

```bash
bash scripts/build-macos-dmg.sh build/bin/EasyDownload.app EasyDownload-macos-universal.dmg
```

### 配置自动更新 Ed25519 签名密钥（维护者）

发布流水线通过 `cmd/update-tool` 生成并签名 `latest.json` / `latest.json.sig`，并在构建正式二进制时自动派生并嵌入对应公钥：

```bash
go run ./cmd/update-tool keygen
```

将生成的 `UPDATE_SIGNING_KEY` 填入 GitHub 仓库的 **Settings → Secrets and variables → Actions → New repository secret** 即可启用完整的应用内自动更新验签。

### Settings / Wails 绑定约定

用户设置只通过 `GetSettings` / `UpdateSettings` 读写；`GetAppInfo` 仅返回运行时元数据。修改后端绑定后运行：

```bash
go run github.com/wailsapp/wails/v2/cmd/wails@v2.11.0 generate module -nocolour
git diff --exit-code -- frontend/wailsjs
```

生成的 `frontend/wailsjs/` 不得手工编辑。旧字段级设置绑定由 `frontend/settings-bindings.denylist.txt` 和前端测试阻止重新引入。

`UpdateSettings` 是事务接口：critical 运行态副作用在提交失败时回滚；运行中的代理端口（`proxyPort`）或代理模式（`proxyMode`）变更通过 `restartRequirements(scope=proxy)` 明确提示停止并重启代理；best-effort 同步失败不会推翻已落盘设置，而是通过 `warnings` 返回。前端调用者必须展示并处理 `warnings` 与 `restartRequirements`。

## 项目结构

```text
EasyDownload/
├── main.go                     # 程序入口与自动更新辅助命令行分发
├── app.go                      # Wails 应用主入口与服务装配
├── app_wechat_yuanbao.go       # 微信视频号零证书元宝解析、扫码登录与离线解密 RPC
├── cmd/
│   └── update-tool/            # Ed25519 密钥、更新清单与签名工具
├── internal/
│   ├── api/                    # 内部回环 API 与图片/媒体安全代理
│   ├── config/                 # 原子配置持久化
│   ├── detection/              # 有界递增版本检测存储与平台适配
│   ├── download/               # v2 下载管理器、共享 Fetch 与各平台适配器
│   ├── infra/                  # 日志、FFmpeg、系统凭据与 douyin-open-cli 管理
│   ├── platformfix/            # 平台特定兼容修复
│   ├── proxy/                  # MITM 代理、CA 证书与系统代理管理
│   ├── settings/               # 事务型设置校验与副作用协调
│   ├── tray/                   # 系统托盘与桌面通知
│   ├── updater/                # 签名验签自动更新引擎与原子替换助手
│   ├── utils/                  # 通用工具（原子写、ZIP 打包、安全打开等）
│   └── version/                # 构建期单一版本与验签公钥源
├── frontend/
│   ├── src/
│   │   ├── views/              # 顶层页面（Home / WechatChannels / Downloads / Settings）
│   │   ├── components/         # 通用组件与 platform/ 各平台解析工作区
│   │   ├── stores/             # Pinia 状态管理与 Wails DTO 归一化边界
│   │   ├── router/             # Vue Router 路由配置
│   │   ├── theme/              # Naive UI 深浅双主题覆写
│   │   ├── utils/              # 平台识别、功能开关与错误处理
│   │   ├── composables/        # 组合式函数
│   │   └── types/              # TypeScript 领域类型
│   └── wailsjs/                # Wails 生成的绑定（禁止手工编辑）
├── scripts/                    # macOS DMG 打包等构建脚本
├── docs/                       # 平台原理与安全可靠性设计文档
└── build/                      # 安装包模板（含 Windows NSIS）与构建产物
```

## 免责声明

本项目仅供学习和技术研究使用。请遵守相关法律法规，尊重内容创作者的权益。下载的内容仅供个人学习使用，请勿用于商业目的或非法传播。

## License

[MIT](LICENSE)
