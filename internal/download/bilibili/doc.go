// Package bilibili provides video downloading functionality for Bilibili.
//
// This package implements the Bilibili video parser and downloader, which supports:
//   - Expanding b23.tv short links (including inside share text) and parsing BV/AV (case-insensitive), festival (?bvid=), ?p=N page hints, PGC/bangumi (ep/ss/md), space collections/series/medialists (including m.bilibili.com/space normalization), Cheese/PUGV courses (ep/ss/paid), and Gongfang orders
//   - Fetching video metadata including multi-part (分P) information, view.redirect_url bangumi redirection, bangumi episode lists, multi-BV playlists, cheese course sections/episodes, and gongfang order file manifests
//   - QR code login authentication for accessing higher quality streams
//   - Lazy ephemeral buvid3/buvid4 retrieval (/x/frontend/finger/spi) with single-retry recovery on HTTP 412 / business -412 / -352
//   - Selecting DASH video streams by codec priority and bandwidth, with Dolby/FLAC audio fallback
//   - Prioritizing Bilibili CDN mirrors (upos- > bilivideo/acgvideo > standard > mcdn/szbdyd/non-standard port) with validator-aware resume
//   - Downloading DASH format videos with separate video/audio streams (ordinary, bangumi, playlist, and cheese)
//   - Downloading Gongfang digital assets via fresh signed URLs (single-file or ZIP archive without requiring FFmpeg)
//   - Resumable sequential and 4 MiB multipart chunked downloads across refreshed signed playurl links with progress tracking
//   - Context-aware FFmpeg integration (-map 0:v:0 -map 1:a:0 -c copy and +faststart for .mp4) for merging video and audio streams
//
// Bilibili API Overview:
// The downloader interacts with several Bilibili APIs:
//   - Video info API: /x/web-interface/view - fetches video metadata
//   - Play URL API: /x/player/playurl - fetches stream URLs with quality options
//   - Bangumi season API: /pgc/view/web/season - fetches PGC season/episode metadata
//   - Bangumi play URL API: /pgc/player/web/playurl - fetches PGC DASH streams
//   - Collection / Series / MediaList APIs: /x/polymer/web-space/seasons_archives_list, /x/series/series, /x/series/archives, /x/v2/medialist/resource/list
//   - Cheese (PUGV) APIs: /pugv/view/web/season, /pugv/view/web/season/v2, /pugv/pay/web/my/paid, /pugv/player/web/playurl
//   - Gongfang APIs: mall.bilibili.com/mall-c/order/detail, /mall-c/ship/orderdetails/query, /mall-c/ship/orderdetails/querydownloadurl
//   - QR Login API: /x/passport-login/web/qrcode/* - handles QR code authentication
//   - User info API: /x/web-interface/nav - fetches logged-in user information
//
// Stream selection and download behavior:
// For each available quality, the downloader selects one DASH video stream using codec
// priority (AV1 > HEVC > H.264) and then bandwidth as a tie-breaker. It selects the
// highest-bandwidth DASH audio stream and records byte-equivalent backup CDN URLs.
// Fetch may try those mirrors while preserving one resource identity. Content length
// probing also tries backup URLs so size and progress reporting remain accurate.
// Task data persists stable BV/CID metadata and the requested quality, but RunTask
// resolves fresh playurl URLs for every execution, including ordinary tasks whose
// legacy part index is -1.
// FFmpeg merge and part/playurl resolution use the task context, so pause/cancel
// can interrupt both API and external-process work. Media CDN requests intentionally
// omit SESSDATA; the cookie is restricted to injected API/auth HTTPDoer requests.
// The default API request timeout is 30 seconds. Playurl HTTP/business failures
// are mapped to stable auth_required, risk_control, or resource_expired errors.
// The adapter rejects an unknown PlatformDataVersion before decoding TaskData.
// RunTask publishes verified temporary output only through manager-owned PublishFinal.
//
// Authentication:
// Unauthenticated ordinary video playurl requests append try_look=1 so 1080P
// streams can be fetched when available; authenticated requests omit try_look.
// Higher quality streams (1080P+, 1080P60, 4K, etc.) require user authentication
// via SESSDATA cookie. QR login stores SESSDATA internally but omits it from the
// public status DTO.
//
// See docs/bilibili-link-download-principle.md for the full parsing and download flow.
package bilibili
