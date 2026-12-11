# EasyDownload

[English](README_EN.md) | 简体中文

一款简洁易用的桌面视频下载器，支持微信视频号、B站、小红书、抖音等多平台内容下载。

## 功能特点

- **聚合链接下载（首页）**：单一入口自动识别 B站、抖音、小红书链接、分享口令与裸 ID，自动切换对应平台专属解析视图
- **B站视频下载**：支持 BV/av 号、b23 短链、普通视频/活动页链接、番剧/影视（ep/ss/md）、合集/系列/播单、课堂课程与工坊订单下载，支持多画质与多选批量入队
- **抖音下载**：支持抖音视频下载、图集作品预览与局部下载（原依赖官方 `douyin-open-cli` 的评论区原图功能因上游暂移评论命令已临时隐藏，代码保留待观察）
- **小红书下载**：支持小红书视频和图片笔记下载
- **按需视频号嗅探**：视频号移出首页，仅在首次访问「视频号」页面时引导配置本地 CA 证书与代理；代理开启后顶栏展示运行状态胶囊防忘关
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

### 聚合链接下载（B站 / 抖音 / 小红书）

应用启动后默认进入「链接下载」首页，无需手动切换平台：

1. 直接粘贴 B站、抖音或小红书的链接、分享口令或 ID（如 `BV...`、`b23.tv`、`v.douyin.com`、抖音作品 ID、`xhslink.com` 或 24 位小红书笔记 ID），输入框会实时识别平台
2. 按回车或点击「解析」即可加载对应平台专属工作区：
   - **B站**：支持普通视频/多P、番剧、合集/系列/播单、课堂与工坊订单（整单 ZIP 或单文件下载）；点击顶栏「平台账号」扫码解锁 1080P / 4K 画质
   - **抖音**：免登录直连解析视频与图集作品，支持视频清晰度选择、图集预览与局部下载
   - **小红书**：免登录直连解析视频笔记与高清图文集，支持单选图片或整篇打包 ZIP

### 视频号嗅探（按需启用 MITM）

> 若仅使用 B站、抖音、小红书链接下载，无需安装任何证书或开启代理。

1. 点击顶部导航切换至「视频号」页面
2. 首次访问且未安装 CA 证书时，页面内会展示两步式引导：**安装 CA 根证书 → 启动本地代理**（Windows 如需提权支持一键以管理员重启；macOS 会弹出系统授权提示）
3. 代理开启后顶栏右侧会显示绿色「代理运行中」胶囊提示；打开**微信 PC 端**浏览视频号即可自动捕获并解密下载，用完在视频号页一键停止代理即可

> 代理和内部 API 默认只绑定本机回环地址。MITM 只作用于视频号页面/脚本白名单域名，视频 CDN 和其他 HTTPS 流量默认直连。

## 下载与安全说明

- 下载任务会进入统一队列；超过并发上限时保持等待，不会因为“并发已满”直接丢失。
- 新任务状态保存在本地数据目录的 `downloads.v2.json`，普通 URL、微信、B站、抖音和小红书任务都可凭持久化的 `PlatformData` 恢复；旧版 `downloads.json` 不自动导入且保持原样，任务页会显示一次保留/回滚提示。
- 图片代理会阻止 localhost、私网、link-local、metadata 等地址，避免被用于内网探测。
- 更多实现细节见 [安全边界与下载可靠性说明](docs/security-and-download-reliability.md)。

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

`UpdateSettings` 是事务接口：critical 运行态副作用在提交失败时回滚；运行中的代理端口变更通过 `restartRequirements(scope=proxy)` 明确提示停止并重启代理；best-effort 同步失败不会推翻已落盘设置，而是通过 `warnings` 返回。前端调用者必须展示并处理 `warnings` 与 `restartRequirements`。

## 项目结构

```text
EasyDownload/
├── main.go                     # 程序入口与自动更新辅助命令行分发
├── app.go                      # Wails 应用主入口与服务装配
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
