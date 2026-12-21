// 临时短路开关（有待观察）：
// 抖音官方 douyin-open-cli 在 v1.0.12 版本中移除了 comment list、comment reply-list、
// video get、user profile 等核心命令，并将默认授权范围由 23 项大幅收紧至 3 项，
// 导致依赖官方 CLI 的「抖音 CLI 授权」与「评论区无水印原图」功能当前不可用。
// 相关前后端实现与 Wails 绑定暂予保留，先在前端界面隐藏所有入口，待官方后续恢复后再决定是否重新开启。
export const DOUYIN_CLI_COMMENTS_ENABLED = false

// 微信视频号分享链接免证书直下（通过个人腾讯元宝会话解析明文 MP4 / 图集 / BGM）
export const WECHAT_YUANBAO_LINK_ENABLED = true
