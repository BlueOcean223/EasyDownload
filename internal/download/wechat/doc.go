// Package wechat provides video, image, carousel, and BGM downloading plus
// share-link parsing for WeChat Channels (视频号).
//
// Two ingress routes share the same execution pipeline:
//   - MITM detection keeps signed media URLs, headers, decode keys, and platform
//     content identifiers private on the backend. Wails receives only an opaque
//     candidate ID; adapter-owned PlatformData contains the complete restartable
//     execution input.
//   - Tencent Yuanbao share-link parsing (YuanbaoClient) resolves weixin.qq.com/sph/
//     and channels.weixin.qq.com/finder-preview/pages/sph?id= links without CA
//     certificates or system proxy setup: anonymous preview fetches public metadata
//     from channels.weixin.qq.com; authenticated parsing executes a serialized,
//     rate-limited Step 1 against yuanbao.tencent.com/api/weixin/get_parse_result
//     and a cookie-stripped Step 2 against finder-preview/api/feed/get_feed_info
//     to yield unencrypted H.264/H.265 MP4, image carousel, and BGM direct URLs.
//     YuanbaoQRLoginManager provides optional in-app QR login via a temporary local
//     Chrome/Edge CDP session on 127.0.0.1 and guarantees process/profile cleanup.
//
// RunTask uses the TaskExecutionContext Fetcher for all media transfers:
//   - Video tasks support resumable sequential and 4 MiB / 8 MiB-threshold
//     multipart downloads. Encrypted streams use DecryptPrefix with moov-aware MP4
//     box validation across the decrypted prefix boundary (preventing false
//     positives when encLen exceeds 128 KiB) before streaming decryption in
//     constant memory; unencrypted direct video downloads validate MP4/video magic
//     bytes so expired links returning HTML/JSON fail with wechat.invalid_video_format.
//   - Single image, multi-image carousel (resumable zip album), and BGM audio
//     tasks skip video-only validation and publish with accurate MIME types.
//   - HTTP 401/403/404/410 failures map to wechat.resource_expired and HTTP 429
//     maps to wechat.risk_control.
//
// Only PublishFinal may expose the verified result at the manager-reserved final
// path. Pause and shutdown preserve partials, sidecars, .multipart, and album
// temp directories; cancel and removal clean all task-owned temporaries after the
// worker has exited. The adapter rejects unknown PlatformDataVersion values.
//
// See docs/wechat-channels-download-principle.md for the complete flow.
package wechat
