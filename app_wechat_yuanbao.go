package main

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"EasyDownload/internal/download"
	"EasyDownload/internal/download/fetch"
	downloadtask "EasyDownload/internal/download/task"
	"EasyDownload/internal/download/wechat"
	"EasyDownload/internal/infra/credential"
	"EasyDownload/internal/infra/logger"
	"EasyDownload/internal/utils"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	maxWechatShareCacheEntries = 32
	wechatShareCacheTTL        = 15 * time.Minute
)

type cachedWechatShare struct {
	info     *wechat.WechatShareInfo
	cachedAt time.Time
}

// WechatShareDownloadRequest describes a user download request for a previously
// parsed WeChat Channels share link. URLs are resolved from backend cache.
type WechatShareDownloadRequest struct {
	ShortID       string `json:"shortId"`
	MediaKind     string `json:"mediaKind"`               // "video", "images", "audio"
	VideoOptionID string `json:"videoOptionId,omitempty"` // matches WechatShareVideoOption.ID
	ImageIndices  []int  `json:"imageIndices,omitempty"`  // 0-based indices; empty downloads all images
}

func (a *App) ensureYuanbaoClient() *wechat.YuanbaoClient {
	a.yuanbaoInitMu.Lock()
	defer a.yuanbaoInitMu.Unlock()
	if a.yuanbaoClient == nil {
		provider := func() (bool, string) {
			s := a.currentSettings()
			if s.UseUpstreamProxy && strings.TrimSpace(s.UpstreamProxy) != "" {
				return true, s.UpstreamProxy
			}
			if a.proxyServer != nil {
				if eff := strings.TrimSpace(a.proxyServer.EffectiveUpstreamProxy()); eff != "" {
					return true, eff
				}
			}
			return false, ""
		}
		a.yuanbaoClient = wechat.NewYuanbaoClient(fetch.NewProxyAwareHTTPClient(provider, 30*time.Second))
	}
	return a.yuanbaoClient
}

func (a *App) ensureYuanbaoQRManager() *wechat.YuanbaoQRLoginManager {
	a.yuanbaoInitMu.Lock()
	defer a.yuanbaoInitMu.Unlock()
	if a.yuanbaoQRManager == nil {
		a.yuanbaoQRManager = wechat.NewYuanbaoQRLoginManager()
	}
	return a.yuanbaoQRManager
}

// ==================== Tencent Yuanbao Account & Share-Link Methods ====================

// GetYuanbaoAccountStatus reports whether a personal Tencent Yuanbao cookie is
// stored and whether a local Chromium-based browser is available for QR login.
func (a *App) GetYuanbaoAccountStatus() wechat.YuanbaoAccountStatus {
	cookie, err := credential.GetYuanbaoCookie()
	hasCookie := err == nil && strings.TrimSpace(cookie) != ""
	chromePath, chromeAvailable := wechat.DiscoverChromiumBrowser()
	return wechat.YuanbaoAccountStatus{
		LoggedIn:        hasCookie,
		HasCookie:       hasCookie,
		ChromeAvailable: chromeAvailable,
		ChromePath:      chromePath,
		MaskedUserID:    wechat.MaskYuanbaoUserID(cookie),
	}
}

// SaveYuanbaoCookie validates, normalizes (extracting only hy_user/hy_token/hy_source),
// and securely stores a user-supplied Tencent Yuanbao Cookie or Copy-as-cURL command.
func (a *App) SaveYuanbaoCookie(rawInput string) error {
	return credential.StoreYuanbaoCookie(rawInput)
}

// LogoutYuanbao removes stored Tencent Yuanbao credentials and cancels any active QR session.
func (a *App) LogoutYuanbao() error {
	a.yuanbaoInitMu.Lock()
	qrMgr := a.yuanbaoQRManager
	a.yuanbaoInitMu.Unlock()
	if qrMgr != nil {
		qrMgr.Shutdown()
	}
	return credential.DeleteYuanbaoCookie()
}

// StartYuanbaoQRLogin launches a temporary local Chrome/Edge CDP session to display
// the Tencent Yuanbao WeChat login QR code inside EasyDownload.
func (a *App) StartYuanbaoQRLogin() (wechat.YuanbaoQRSession, error) {
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return a.ensureYuanbaoQRManager().Start(ctx)
}

// PollYuanbaoQRLogin polls the current state of an active Yuanbao CDP QR login session.
func (a *App) PollYuanbaoQRLogin(sessionID string) wechat.YuanbaoQRSession {
	a.yuanbaoInitMu.Lock()
	qrMgr := a.yuanbaoQRManager
	a.yuanbaoInitMu.Unlock()
	if qrMgr == nil {
		return wechat.YuanbaoQRSession{
			SessionID: sessionID,
			Status:    "expired",
			Stage:     "expired",
			Message:   "登录会话已失效，请重新获取二维码",
		}
	}
	return qrMgr.Poll(sessionID)
}

// CancelYuanbaoQRLogin cancels an active Yuanbao CDP QR login session and cleans up its browser.
func (a *App) CancelYuanbaoQRLogin(sessionID string) {
	a.yuanbaoInitMu.Lock()
	qrMgr := a.yuanbaoQRManager
	a.yuanbaoInitMu.Unlock()
	if qrMgr != nil {
		qrMgr.Cancel(sessionID)
	}
}

// ParseWechatShareLink parses a WeChat Channels share URL or share text via the
// zero-certificate Tencent Yuanbao two-step HTTP flow (or anonymous preview when logged out).
func (a *App) ParseWechatShareLink(rawInput string) (*wechat.WechatShareInfo, error) {
	cookieHeader, err := credential.GetYuanbaoCookie()
	if err != nil {
		logger.Warn("Failed to read stored Yuanbao cookie; falling back to anonymous preview: %v", err)
		cookieHeader = ""
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	info, err := a.ensureYuanbaoClient().ParseShareLink(ctx, rawInput, cookieHeader)
	if err != nil {
		return nil, err
	}
	if info != nil && info.ShortID != "" {
		a.cacheWechatShareInfo(info)
	}
	return info, nil
}

func cloneWechatShareInfo(info *wechat.WechatShareInfo) *wechat.WechatShareInfo {
	if info == nil {
		return nil
	}
	cloned := *info
	if len(info.Videos) > 0 {
		cloned.Videos = append([]wechat.WechatShareVideoOption(nil), info.Videos...)
	}
	if len(info.Images) > 0 {
		cloned.Images = append([]wechat.WechatShareImage(nil), info.Images...)
	}
	if info.BGM != nil {
		bgmCopy := *info.BGM
		cloned.BGM = &bgmCopy
	}
	return &cloned
}

func (a *App) cacheWechatShareInfo(info *wechat.WechatShareInfo) {
	if info == nil || info.ShortID == "" {
		return
	}
	now := time.Now()
	a.wechatShareCacheMu.Lock()
	defer a.wechatShareCacheMu.Unlock()
	if a.wechatShareCache == nil {
		a.wechatShareCache = make(map[string]cachedWechatShare)
	}
	// Prune expired entries first.
	for k, entry := range a.wechatShareCache {
		if now.Sub(entry.cachedAt) > wechatShareCacheTTL {
			delete(a.wechatShareCache, k)
		}
	}
	// Evict oldest entry when cache reaches capacity.
	if _, exists := a.wechatShareCache[info.ShortID]; !exists && len(a.wechatShareCache) >= maxWechatShareCacheEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, entry := range a.wechatShareCache {
			if oldestKey == "" || entry.cachedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = entry.cachedAt
			}
		}
		if oldestKey != "" {
			delete(a.wechatShareCache, oldestKey)
		}
	}
	a.wechatShareCache[info.ShortID] = cachedWechatShare{
		info:     cloneWechatShareInfo(info),
		cachedAt: now,
	}
}

func (a *App) getCachedWechatShareInfo(shortID string) (*wechat.WechatShareInfo, bool) {
	key := strings.TrimSpace(shortID)
	if key == "" {
		return nil, false
	}
	a.wechatShareCacheMu.Lock()
	defer a.wechatShareCacheMu.Unlock()
	if a.wechatShareCache == nil {
		return nil, false
	}
	entry, ok := a.wechatShareCache[key]
	if !ok || entry.info == nil {
		return nil, false
	}
	if time.Since(entry.cachedAt) > wechatShareCacheTTL {
		delete(a.wechatShareCache, key)
		return nil, false
	}
	return cloneWechatShareInfo(entry.info), true
}

// DownloadWechatShareMedia creates and starts a download task for a previously
// parsed WeChat Channels share link (video, images/carousel, or BGM).
func (a *App) DownloadWechatShareMedia(req WechatShareDownloadRequest) (downloader.PublicDownloadTask, error) {
	info, ok := a.getCachedWechatShareInfo(req.ShortID)
	if !ok || info == nil {
		return downloader.PublicDownloadTask{}, fmt.Errorf("视频号解析结果已过期，请重新解析链接后再下载")
	}

	title := strings.TrimSpace(info.Title)
	if title == "" {
		title = "微信视频号_" + info.ShortID
	}
	headers := map[string]string{
		"Referer": "https://channels.weixin.qq.com/",
	}

	kind := strings.ToLower(strings.TrimSpace(req.MediaKind))
	if kind == "" {
		if len(info.Videos) > 0 {
			kind = "video"
		} else if len(info.Images) > 0 {
			kind = "images"
		} else if info.BGM != nil && strings.TrimSpace(info.BGM.URL) != "" {
			kind = "audio"
		}
	}

	var (
		platformData []byte
		ext          string
		taskTitle    = title
		err          error
	)

	switch kind {
	case "video":
		if len(info.Videos) == 0 {
			return downloader.PublicDownloadTask{}, fmt.Errorf("未找到可下载的视频流，请确认已登录腾讯元宝并重新解析")
		}
		selected := info.Videos[0]
		if targetID := strings.TrimSpace(req.VideoOptionID); targetID != "" {
			for _, opt := range info.Videos {
				if opt.ID == targetID {
					selected = opt
					break
				}
			}
		}
		ext = ".mp4"
		platformData, err = wechat.MarshalMediaPlatformData(wechat.PlatformData{
			URL:              selected.URL,
			Headers:          headers,
			MediaKind:        wechat.MediaKindVideo,
			ValidateMP4Magic: true,
		})
	case "images", "image":
		if len(info.Images) == 0 {
			return downloader.PublicDownloadTask{}, fmt.Errorf("该动态不包含可下载的图片")
		}
		urls := selectShareImageURLs(info.Images, req.ImageIndices)
		if len(urls) == 0 {
			return downloader.PublicDownloadTask{}, fmt.Errorf("请至少选择一张图片")
		}
		if len(urls) == 1 {
			ext = imageExtFromURL(urls[0])
			platformData, err = wechat.MarshalMediaPlatformData(wechat.PlatformData{
				URL:       urls[0],
				Headers:   headers,
				MediaKind: wechat.MediaKindImage,
			})
		} else {
			ext = ".zip"
			platformData, err = wechat.MarshalMediaPlatformData(wechat.PlatformData{
				Headers:   headers,
				MediaKind: wechat.MediaKindImages,
				ImageURLs: urls,
			})
		}
	case "audio", "bgm":
		if info.BGM == nil || strings.TrimSpace(info.BGM.URL) == "" {
			return downloader.PublicDownloadTask{}, fmt.Errorf("该动态没有可下载的背景音乐")
		}
		ext = ".m4a"
		if bgmTitle := strings.TrimSpace(info.BGM.Title); bgmTitle != "" {
			taskTitle = title + " - " + bgmTitle
		} else {
			taskTitle = title + " (BGM)"
		}
		platformData, err = wechat.MarshalMediaPlatformData(wechat.PlatformData{
			URL:       info.BGM.URL,
			Headers:   headers,
			MediaKind: wechat.MediaKindAudio,
		})
	default:
		return downloader.PublicDownloadTask{}, fmt.Errorf("不支持的媒体类型: %s", kind)
	}

	if err != nil {
		return downloader.PublicDownloadTask{}, fmt.Errorf("创建微信视频号下载任务失败: %w", err)
	}

	task, err := a.createAndStartDownload(downloader.TaskCreationInput{
		ID:                  fmt.Sprintf("wechat_share_%d", time.Now().UnixNano()),
		PlatformID:          downloadtask.PlatformWeChat,
		Title:               taskTitle,
		Cover:               info.CoverURL,
		DisplaySource:       "wechat",
		SuggestedFilename:   taskTitle,
		SuggestedExtension:  ext,
		PlatformDataVersion: 1,
		PlatformData:        platformData,
	})
	if err != nil {
		return downloader.PublicDownloadTask{}, err
	}
	return a.downloadManager.PublicTaskSnapshot(task), nil
}

func selectShareImageURLs(images []wechat.WechatShareImage, indices []int) []string {
	if len(indices) == 0 {
		out := make([]string, 0, len(images))
		for _, img := range images {
			if u := strings.TrimSpace(img.URL); u != "" {
				out = append(out, u)
			}
		}
		return out
	}
	seen := make(map[int]struct{}, len(indices))
	sorted := make([]int, 0, len(indices))
	for _, idx := range indices {
		if idx < 0 || idx >= len(images) {
			continue
		}
		if _, dup := seen[idx]; dup {
			continue
		}
		seen[idx] = struct{}{}
		sorted = append(sorted, idx)
	}
	sort.Ints(sorted)
	out := make([]string, 0, len(sorted))
	for _, idx := range sorted {
		if u := strings.TrimSpace(images[idx].URL); u != "" {
			out = append(out, u)
		}
	}
	return out
}

// ==================== Offline WeChat Video Decryption Utility ====================

// SelectEncryptedVideoFile opens a file chooser for the offline WeChat video decryptor.
func (a *App) SelectEncryptedVideoFile() (string, error) {
	if a.ctx == nil {
		return "", fmt.Errorf("application context is not initialized")
	}
	return runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            "选择加密的微信视频号文件",
		DefaultDirectory: a.currentDownloadDir(),
		Filters: []runtime.FileFilter{
			{DisplayName: "视频文件 (*.mp4, *.m4v, *.mov, *.bin)", Pattern: "*.mp4;*.m4v;*.mov;*.bin"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*"},
		},
	})
}

// DecryptWechatVideoFile decrypts a local encrypted WeChat Channels video file
// using decodeKey, validating the key against the encrypted prefix in RAM first
// before streaming the decrypted prefix + tail to a non-clobbering sibling file.
func (a *App) DecryptWechatVideoFile(inputPath string, decodeKey string) (string, error) {
	cleanInput := filepath.Clean(strings.TrimSpace(inputPath))
	trimmedKey := strings.TrimSpace(decodeKey)
	if cleanInput == "" || cleanInput == "." {
		return "", fmt.Errorf("请选择需要解密的视频文件")
	}
	if trimmedKey == "" {
		return "", fmt.Errorf("请输入有效的解密密钥 (decodeKey)")
	}
	info, err := os.Stat(cleanInput)
	if err != nil {
		return "", fmt.Errorf("无法读取输入文件: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("输入路径是目录，请选择视频文件")
	}
	if info.Size() == 0 {
		return "", fmt.Errorf("输入文件为空")
	}

	// Validate decodeKey and decrypt prefix in memory first so invalid keys fail
	// in milliseconds without copying gigabytes to disk.
	decryptor := wechat.NewVideoDecryptor()
	decryptedPrefix, totalSize, err := decryptor.DecryptPrefix(cleanInput, trimmedKey)
	if err != nil {
		return "", fmt.Errorf("视频解密失败: %w", err)
	}

	outDir := filepath.Dir(cleanInput)
	base := strings.TrimSuffix(filepath.Base(cleanInput), filepath.Ext(cleanInput))
	if base == "" {
		base = "wechat_video"
	}

	tmpFile, err := os.CreateTemp(outDir, ".easydownload-decrypt-*.mp4")
	if err != nil {
		// Fall back to configured download dir if source directory is read-only.
		outDir = a.currentDownloadDir()
		if mkErr := utils.EnsureDir(outDir); mkErr != nil {
			return "", fmt.Errorf("无法创建临时解密文件: %w", err)
		}
		tmpFile, err = os.CreateTemp(outDir, ".easydownload-decrypt-*.mp4")
		if err != nil {
			return "", fmt.Errorf("无法创建临时解密文件: %w", err)
		}
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	srcFile, err := os.Open(cleanInput)
	if err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("无法打开输入文件: %w", err)
	}
	defer srcFile.Close()

	if _, err := tmpFile.Write(decryptedPrefix); err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("写入解密头部失败: %w", err)
	}
	if int64(len(decryptedPrefix)) < totalSize {
		if _, err := srcFile.Seek(int64(len(decryptedPrefix)), io.SeekStart); err != nil {
			_ = tmpFile.Close()
			return "", fmt.Errorf("定位源文件偏移失败: %w", err)
		}
		if _, err := io.Copy(tmpFile, srcFile); err != nil {
			_ = tmpFile.Close()
			return "", fmt.Errorf("写入视频正文失败: %w", err)
		}
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("落盘临时文件失败: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("关闭临时文件失败: %w", err)
	}

	finalPath, err := publishNonClobberingDecryptedFile(tmpPath, outDir, base+"_decrypted", ".mp4")
	if err != nil {
		return "", fmt.Errorf("保存解密文件失败: %w", err)
	}
	cleanupTmp = false
	return finalPath, nil
}

func publishNonClobberingDecryptedFile(tmpPath, dir, baseName, ext string) (string, error) {
	for i := 0; i < 1000; i++ {
		name := baseName + ext
		if i > 0 {
			name = fmt.Sprintf("%s (%d)%s", baseName, i, ext)
		}
		candidate := filepath.Join(dir, name)
		err := os.Link(tmpPath, candidate)
		if err == nil {
			_ = os.Remove(tmpPath)
			return candidate, nil
		}
		if os.IsExist(err) {
			continue
		}
		// Fallback when hard links are unsupported on the target filesystem:
		// verify destination doesn't exist, then rename and surface real errors.
		if _, statErr := os.Stat(candidate); statErr == nil {
			continue
		} else if !os.IsNotExist(statErr) {
			return "", statErr
		}
		if renameErr := os.Rename(tmpPath, candidate); renameErr != nil {
			return "", renameErr
		}
		return candidate, nil
	}
	return "", fmt.Errorf("目标目录已存在过多同名解密文件")
}

// ==================== WeChat Media Helpers ====================

func selectBestWechatFileFormat(specs []wechat.VideoSpec) string {
	best := wechat.PickBestWechatSpec(specs)
	if best == nil {
		return ""
	}
	return strings.TrimSpace(best.FileFormat)
}

func imageExtFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err == nil {
		switch strings.ToLower(path.Ext(u.Path)) {
		case ".png":
			return ".png"
		case ".webp":
			return ".webp"
		case ".gif":
			return ".gif"
		case ".jpeg", ".jpg":
			return ".jpg"
		}
	}
	return ".jpg"
}

func imageExtFromMimeOrURL(mimeType, rawURL string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	default:
		return imageExtFromURL(rawURL)
	}
}
