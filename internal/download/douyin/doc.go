// Package douyin provides video and album downloading functionality for Douyin (抖音).
//
// This package implements the Douyin content parser and downloader, which supports:
//   - Parsing Douyin share URLs/share text, short links, and bare numeric aweme_id values (10-30 digits)
//   - Fetching metadata via share-page SSR first (using a string-aware brace-balanced window._ROUTER_DATA scanner and automatic anonymous ttwid registration retry), then www.douyin.com aweme/detail and slidesinfo fallbacks
//   - Probing ratio-based video streams (capped at source resolution) when bit_rate data is unavailable
//   - Downloading videos with quality selection (720p, 1080p, etc.) and 4 MiB / 8 MiB-threshold resumable multipart transfer
//   - Downloading image albums with concurrent image fetching
//   - Validator/sidecar-gated resume (with logical ResourceIdentity.Key) and no-progress timeout through shared Fetch
//   - Cancelable zip.Store packaging (WriteZipAtomicContext) for album downloads
//   - Platform adapter integration with structured HTTP error classification (douyin.resource_expired, douyin.risk_control)
//
// Supported Content Types:
//   - Single videos: downloaded as .mp4 files with selected quality
//   - Image albums (图集): downloaded as .zip archives containing all images
//   - Mixed albums: supports albums with both images and embedded videos
//   - Comment images (评论区无水印原图, temporarily short-circuited in UI/App): scanned via official douyin-open-cli (top-level + reply threads, stickers excluded), downloaded via shared Fetch with optional SHA-256 content deduplication into a .zip archive; currently paused because upstream douyin-open-cli v1.0.12 removed comment/video-get/user-profile commands (code retained pending observation)
//
// Album Download Features:
//   - Concurrent image downloads (configurable concurrency)
//   - Partial download support (select specific images by index)
//   - Fetch-owned short retry with exponential backoff; HTTP 429 is opt-in
//   - Atomic state persistence via temp directory with corruption self-healing for resume support
//   - Temporary ZIP creation followed by manager-owned PublishFinal and best-effort post-publish temp cleanup
//
// TaskData persists the parsed item, quality, and selected album indices in the
// v2 snapshot. RunTask selects semantic media candidates, uses only the injected
// Fetcher for bytes, and publishes through the reserved no-replace output path.
// The adapter rejects an unknown PlatformDataVersion before decoding TaskData.
// Pause/shutdown preserve resumable state and .multipart chunks; cancel/removal
// clean task temporaries, sidecars, .assemble.tmp, .multipart, and album temp
// directories after worker join.
//
// Usage with DownloadManager:
//
//	parser := douyin.NewParser()
//	awemeID, err := parser.Parse(shareText)
//	if err != nil {
//	    return err
//	}
//
//	client := douyin.NewClient()
//	item, err := client.GetItemInfo(awemeID)
//	if err != nil {
//	    return err
//	}
//
//	platformDownloader := douyin.NewDownloader()
//	adapter := douyin.NewAdapter(platformDownloader)
//	manager.RegisterPlatformAdapter(adapter)
//	data, err := douyin.MarshalTaskData(item, "1080p", nil, false)
//	manager.CreateTask(downloader.TaskCreationInput{
//	    ID: id, PlatformID: adapter.ID(), Title: item.Title, Cover: item.Cover,
//	    DisplaySource: "douyin", SuggestedFilename: item.Title,
//	    SuggestedExtension: ".mp4", PlatformDataVersion: 1, PlatformData: data,
//	})
package douyin
