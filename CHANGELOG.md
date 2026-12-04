# Changelog

All notable changes to `EasyDownload` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- **抖音账号扫码授权与评论区无水印原图下载（复用官方 `douyin-open-cli`）**：
  - 新增 `internal/infra/douyincli` 外部 CLI 管理层，支持自动发现本机 `douyin-open-cli`、设置页/弹窗一键调用官方安装脚本安装，以及复用 `douyin-open-cli` 认证体系完成抖音扫码登录、个人资料展示与退出登录（凭据由官方 CLI 托管在系统安全存储中）。
  - 新增抖音评论区与楼中楼无水印原图扫描器（`internal/download/douyin/comments.go`）：支持「智能楼中楼 / 仅一级评论 / 全量楼中楼」三种模式、「仅看作者」筛选、5 并发楼中楼扫描、实时进度推送（`douyin:comments:progress`）、随时取消与后端会话缓存；严格提取 `origin_url` 无水印原图并排除 `sticker` 表情包。
  - 扩展抖音任务适配器与下载器支持评论区原图打包 ZIP，走统一 `Fetcher` 多 CDN URL 回退与断点恢复，打包前默认按文件内容 SHA-256 自动去重，最终通过 `PublishFinal` 原子发布。
  - 新增抖音扫码登录弹窗（`DouyinLogin.vue`），在抖音页面提供账号状态入口、「扫评论区图」面板（缩略图网格预览、原图大图预览、全量/部分选择下载）及设置页 `douyin-open-cli` 状态与一键安装入口。
  - 重新生成 Wails v2.11.0 前端绑定并同步更新平台文档、README 与前后端测试。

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

[Unreleased]: https://github.com/BlueOcean223/EasyDownload/compare/v1.1.0...HEAD
[1.1.0]: https://github.com/BlueOcean223/EasyDownload/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/BlueOcean223/EasyDownload/releases/tag/v1.0.0
