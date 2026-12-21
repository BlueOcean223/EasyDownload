package wechat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"EasyDownload/internal/download/fetch"
	downloadtask "EasyDownload/internal/download/task"
	"EasyDownload/internal/infra/logger"
	"EasyDownload/internal/utils"
)

const (
	MediaKindVideo  = "video"
	MediaKindImage  = "image"
	MediaKindImages = "images"
	MediaKindAudio  = "audio"
)

// PlatformData is the complete persisted execution contract for a WeChat
// download. Runtime execution never reads legacy top-level DecodeKey/Quality.
type PlatformData struct {
	URL              string            `json:"url,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	DecodeKey        string            `json:"decodeKey,omitempty"`
	FileFormat       string            `json:"fileFormat,omitempty"`
	MediaKind        string            `json:"mediaKind,omitempty"`        // "video" (default), "image", "images", "audio"
	ImageURLs        []string          `json:"imageUrls,omitempty"`        // multi-image carousel URLs
	ValidateMP4Magic bool              `json:"validateMp4Magic,omitempty"` // explicit MP4 magic validation hint
}

func MarshalPlatformData(rawURL string, headers map[string]string, decodeKey, fileFormat string) (json.RawMessage, error) {
	return MarshalMediaPlatformData(PlatformData{
		URL:        rawURL,
		Headers:    headers,
		DecodeKey:  decodeKey,
		FileFormat: fileFormat,
	})
}

// MarshalMediaPlatformData validates and marshals a complete WeChat PlatformData
// payload supporting video (encrypted MITM or unencrypted Yuanbao direct MP4),
// single image, multi-image carousel zip, and audio (BGM) downloads.
func MarshalMediaPlatformData(data PlatformData) (json.RawMessage, error) {
	data.normalize()
	if err := data.Validate(); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("marshal wechat platform data: %w", err)
	}
	return encoded, nil
}

func (data *PlatformData) normalize() {
	data.URL = strings.TrimSpace(data.URL)
	data.DecodeKey = strings.TrimSpace(data.DecodeKey)
	data.FileFormat = strings.TrimSpace(data.FileFormat)
	data.MediaKind = strings.ToLower(strings.TrimSpace(data.MediaKind))
	data.Headers = cleanHeaders(data.Headers)
	if len(data.ImageURLs) > 0 {
		cleaned := make([]string, 0, len(data.ImageURLs))
		for _, u := range data.ImageURLs {
			if trimmed := strings.TrimSpace(u); trimmed != "" {
				cleaned = append(cleaned, trimmed)
			}
		}
		data.ImageURLs = cleaned
	}
}

func (data PlatformData) effectiveMediaKind() string {
	kind := strings.ToLower(strings.TrimSpace(data.MediaKind))
	if kind != "" {
		return kind
	}
	if len(data.ImageURLs) > 1 {
		return MediaKindImages
	}
	if len(data.ImageURLs) == 1 && strings.TrimSpace(data.URL) == "" {
		return MediaKindImage
	}
	return MediaKindVideo
}

func (data PlatformData) Validate() error {
	kind := data.effectiveMediaKind()
	switch kind {
	case MediaKindVideo:
		if strings.TrimSpace(data.URL) == "" {
			return errors.New("wechat task url is required")
		}
		if data.DecodeKey != "" {
			if ok, reason := IsValidVODURL(data.URL); !ok {
				return fmt.Errorf("invalid wechat video url (%s)", reason)
			}
			if _, err := ParseDecodeKey(data.DecodeKey); err != nil {
				return fmt.Errorf("invalid wechat decode key: %w", err)
			}
		} else {
			if ok, reason := IsValidDirectMediaURL(data.URL); !ok {
				return fmt.Errorf("invalid wechat video url (%s)", reason)
			}
		}
		return nil
	case MediaKindImage, MediaKindAudio:
		mediaURL := strings.TrimSpace(data.URL)
		if mediaURL == "" && kind == MediaKindImage && len(data.ImageURLs) > 0 {
			mediaURL = strings.TrimSpace(data.ImageURLs[0])
		}
		if mediaURL == "" {
			return fmt.Errorf("wechat %s task url is required", kind)
		}
		if ok, reason := IsValidDirectMediaURL(mediaURL); !ok {
			return fmt.Errorf("invalid wechat %s url (%s)", kind, reason)
		}
		return nil
	case MediaKindImages:
		urls := data.resolvedImageURLs()
		if len(urls) == 0 {
			return errors.New("wechat image album requires at least one image url")
		}
		for i, u := range urls {
			if ok, reason := IsValidDirectMediaURL(u); !ok {
				return fmt.Errorf("invalid wechat image[%d] url (%s)", i, reason)
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported wechat mediaKind %q", kind)
	}
}

func (data PlatformData) resolvedImageURLs() []string {
	if len(data.ImageURLs) > 0 {
		out := make([]string, 0, len(data.ImageURLs))
		for _, u := range data.ImageURLs {
			if trimmed := strings.TrimSpace(u); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	}
	if u := strings.TrimSpace(data.URL); u != "" {
		return []string{u}
	}
	return nil
}

const (
	wechatMultipartPartSize  = 4 * 1024 * 1024
	wechatMultipartThreshold = 8 * 1024 * 1024
)

func wechatResourceKey(rawURL, fileFormat string) string {
	stable := strings.TrimSpace(ExtractStableURLParams(rawURL))
	if stable == "" {
		return ""
	}
	if fileFormat = strings.TrimSpace(fileFormat); fileFormat != "" {
		return "wechat:" + stable + ":fmt:" + fileFormat
	}
	return "wechat:" + stable
}

type Adapter struct{}

func NewAdapter() Adapter { return Adapter{} }

func (Adapter) ID() downloadtask.PlatformID { return downloadtask.PlatformWeChat }

func (Adapter) ValidateTask(task downloadtask.TaskSnapshot) error {
	data, err := taskPlatformData(task)
	if err != nil {
		return wechatPlatformError("wechat.invalid_task_data", "微信任务数据无效", false, "refresh_source", err)
	}
	if err := data.Validate(); err != nil {
		return wechatPlatformError("wechat.invalid_resource", "微信视频资源无效或已过期", false, "refresh_source", err)
	}
	if strings.TrimSpace(task.OutputPolicy.PlannedFinalPath) == "" {
		return errors.New("wechat task output path is required")
	}
	return nil
}

func (a Adapter) RunTask(ctx context.Context, task downloadtask.TaskSnapshot, execution downloadtask.TaskExecutionContext) error {
	data, err := taskPlatformData(task)
	if err != nil {
		return wechatPlatformError("wechat.invalid_task_data", "微信任务数据无效", false, "refresh_source", err)
	}
	if err := data.Validate(); err != nil {
		return wechatPlatformError("wechat.invalid_resource", "微信视频资源无效或已过期", false, "refresh_source", err)
	}
	targetPath := plannedPath(task)
	temporaryPath := wechatTemporaryPath(task.ID, targetPath)
	switch data.effectiveMediaKind() {
	case MediaKindImages:
		return a.runImageAlbumTask(ctx, task, data, execution, temporaryPath)
	case MediaKindImage:
		return a.runSingleAssetTask(ctx, data, execution, temporaryPath, MediaKindImage, "下载微信图片")
	case MediaKindAudio:
		return a.runSingleAssetTask(ctx, data, execution, temporaryPath, MediaKindAudio, "下载微信音频")
	default:
		return a.runVideoTask(ctx, data, execution, temporaryPath)
	}
}

func (a Adapter) runVideoTask(ctx context.Context, data PlatformData, execution downloadtask.TaskExecutionContext, temporaryPath string) error {
	fetchContext, cancelFetch := context.WithCancel(ctx)
	defer cancelFetch()
	var progressMu sync.Mutex
	var progressErr error
	reportProgress := func(progress fetch.Progress) {
		progressMu.Lock()
		defer progressMu.Unlock()
		if progressErr != nil {
			return
		}
		var stagePercent *float64
		if progress.Kind == fetch.ProgressReset {
			zero := 0.0
			stagePercent = &zero
		} else if progress.Total > 0 {
			percent := float64(progress.Downloaded) * 100 / float64(progress.Total)
			stagePercent = &percent
		}
		progressErr = execution.UpdateTaskProgress(downloadtask.TaskProgressUpdate{
			StageID:      "download",
			StageLabel:   "下载微信视频",
			StagePercent: stagePercent,
			BytesLoaded:  progress.Downloaded,
			BytesTotal:   progress.Total,
		})
		if progressErr != nil {
			cancelFetch()
		}
	}
	downloadURL := data.URL
	if data.FileFormat != "" || data.DecodeKey != "" {
		downloadURL = prepareDownloadURL(data.URL, data.FileFormat)
	}
	headers := wechatDownloadHeaders(data.Headers)
	if err := rejectInvalidMediaContentType(fetchContext, execution.Fetcher(), downloadURL, headers, true); err != nil {
		return err
	}
	result, err := execution.Fetcher().Download(fetchContext, fetch.FetchRequest{
		URL:     downloadURL,
		Headers: headers,
		Identity: fetch.ResourceIdentity{
			Key: wechatResourceKey(data.URL, data.FileFormat),
		},
		ResumePolicy: fetch.ResumePolicy{
			Enabled:                 true,
			RestartWhenRangeIgnored: true,
		},
		MultipartPolicy: fetch.MultipartPolicy{
			Enabled:   true,
			PartSize:  wechatMultipartPartSize,
			Threshold: wechatMultipartThreshold,
		},
		RetryPolicy: fetch.RetryPolicy{
			MaxAttempts:    3,
			InitialBackoff: 200 * time.Millisecond,
			MaxBackoff:     2 * time.Second,
		},
	}, fetch.Destination{
		TemporaryPath:   temporaryPath,
		ResumeStatePath: temporaryPath + ".resume.json",
	}, reportProgress)
	progressMu.Lock()
	reportErr := progressErr
	progressMu.Unlock()
	if reportErr != nil {
		return reportErr
	}
	if err != nil {
		return wechatExecutionError(err)
	}

	publishPath := result.TemporaryPath
	publishHash := result.SHA256
	publishSize := result.Downloaded
	if data.DecodeKey != "" && !ValidateVideoFormat(result.TemporaryPath) {
		// Validate & decrypt the leading prefix in memory before touching disk so
		// an invalid DecodeKey fails in milliseconds instead of copying gigabytes.
		decryptedPrefix, fileSize, decryptErr := NewVideoDecryptor().DecryptPrefix(result.TemporaryPath, data.DecodeKey)
		if decryptErr != nil {
			return wechatPlatformError("wechat.decrypt_failed", "微信视频解密失败", false, "refresh_decode_key", decryptErr)
		}
		if err := execution.UpdateTaskProgress(downloadtask.TaskProgressUpdate{
			StageID:      "decrypt",
			StageLabel:   "解密微信视频",
			StagePercent: downloadtask.ProgressPercent(98),
			BytesLoaded:  fileSize,
			BytesTotal:   fileSize,
		}); err != nil {
			return err
		}
		decryptPath := wechatDecryptTemporaryPath(result.TemporaryPath)
		hashHex, writeErr := writeDecryptedTemporaryWithContext(ctx, result.TemporaryPath, decryptPath, decryptedPrefix)
		if writeErr != nil {
			_ = os.Remove(decryptPath)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("prepare wechat decrypt temporary: %w", writeErr)
		}
		if !ValidateVideoFormat(decryptPath) {
			_ = os.Remove(decryptPath)
			return wechatPlatformError("wechat.invalid_resource", "微信视频解密后格式无效", false, "refresh_source", errors.New("decrypted file is not a valid video format"))
		}
		publishPath = decryptPath
		publishHash = hashHex
		publishSize = fileSize
	} else if !IsValidMP4OrVideoFile(publishPath) {
		// Unencrypted direct video URLs (such as short-lived Yuanbao / finder-preview
		// links) may return an HTML/JSON error page with HTTP 200 upon expiry.
		_ = os.Remove(result.TemporaryPath)
		_ = os.Remove(result.ResumeStatePath)
		return wechatPlatformError(
			"wechat.invalid_video_format",
			"下载到的文件不是有效的视频格式，链接可能已过期，请重新解析后再试",
			false,
			"refresh_source",
			errors.New("downloaded video lacks valid MP4/video container magic bytes"),
		)
	}
	if publishSize <= 0 {
		info, err := os.Stat(publishPath)
		if err != nil {
			if publishPath != result.TemporaryPath {
				_ = os.Remove(publishPath)
			}
			return err
		}
		publishSize = info.Size()
	}
	if _, err := execution.PublishFinal(ctx, publishPath, downloadtask.TaskArtifactDraft{
		MediaType: "video/mp4",
		Size:      publishSize,
		SHA256:    publishHash,
		Primary:   true,
	}); err != nil {
		if publishPath != result.TemporaryPath {
			_ = os.Remove(publishPath)
		}
		return err
	}
	if publishPath != result.TemporaryPath {
		bestEffortRemoveWeChatTemporary(execution, result.TemporaryPath, "encrypted-fetch")
	}
	bestEffortRemoveWeChatTemporary(execution, result.ResumeStatePath, "resume-sidecar")
	return nil
}

func (a Adapter) runSingleAssetTask(ctx context.Context, data PlatformData, execution downloadtask.TaskExecutionContext, temporaryPath, kind, stageLabel string) error {
	assetURL := strings.TrimSpace(data.URL)
	if assetURL == "" && kind == MediaKindImage && len(data.ImageURLs) > 0 {
		assetURL = strings.TrimSpace(data.ImageURLs[0])
	}
	fetchContext, cancelFetch := context.WithCancel(ctx)
	defer cancelFetch()
	var progressMu sync.Mutex
	var progressErr error
	reportProgress := func(progress fetch.Progress) {
		progressMu.Lock()
		defer progressMu.Unlock()
		if progressErr != nil {
			return
		}
		var stagePercent *float64
		if progress.Kind == fetch.ProgressReset {
			zero := 0.0
			stagePercent = &zero
		} else if progress.Total > 0 {
			percent := float64(progress.Downloaded) * 100 / float64(progress.Total)
			stagePercent = &percent
		}
		progressErr = execution.UpdateTaskProgress(downloadtask.TaskProgressUpdate{
			StageID:      "download",
			StageLabel:   stageLabel,
			StagePercent: stagePercent,
			BytesLoaded:  progress.Downloaded,
			BytesTotal:   progress.Total,
		})
		if progressErr != nil {
			cancelFetch()
		}
	}

	headers := wechatDownloadHeaders(data.Headers)
	if err := rejectInvalidMediaContentType(fetchContext, execution.Fetcher(), assetURL, headers, false); err != nil {
		return err
	}
	result, err := execution.Fetcher().Download(fetchContext, fetch.FetchRequest{
		URL:     assetURL,
		Headers: headers,
		ResumePolicy: fetch.ResumePolicy{
			Enabled:                 true,
			RestartWhenRangeIgnored: true,
		},
		RetryPolicy: fetch.RetryPolicy{
			MaxAttempts:    3,
			InitialBackoff: 200 * time.Millisecond,
			MaxBackoff:     2 * time.Second,
		},
	}, fetch.Destination{
		TemporaryPath:   temporaryPath,
		ResumeStatePath: temporaryPath + ".resume.json",
	}, reportProgress)
	progressMu.Lock()
	reportErr := progressErr
	progressMu.Unlock()
	if reportErr != nil {
		return reportErr
	}
	if err != nil {
		return wechatExecutionError(err)
	}

	if looksLikeHTMLOrJSONErrorFile(result.TemporaryPath) {
		_ = os.Remove(result.TemporaryPath)
		_ = os.Remove(result.ResumeStatePath)
		return wechatPlatformError(
			"wechat.invalid_resource",
			"下载到的媒体文件无效，链接可能已过期，请重新解析",
			false,
			"refresh_source",
			errors.New("downloaded asset looks like HTML/JSON error payload"),
		)
	}

	mediaType := detectWeChatAssetMediaType(result.TemporaryPath, assetURL, kind)
	publishSize := result.Downloaded
	if publishSize <= 0 {
		info, statErr := os.Stat(result.TemporaryPath)
		if statErr != nil {
			return statErr
		}
		publishSize = info.Size()
	}

	if _, err := execution.PublishFinal(ctx, result.TemporaryPath, downloadtask.TaskArtifactDraft{
		MediaType: mediaType,
		Size:      publishSize,
		SHA256:    result.SHA256,
		Primary:   true,
	}); err != nil {
		return err
	}
	bestEffortRemoveWeChatTemporary(execution, result.ResumeStatePath, "resume-sidecar")
	return nil
}

func (a Adapter) runImageAlbumTask(ctx context.Context, _ downloadtask.TaskSnapshot, data PlatformData, execution downloadtask.TaskExecutionContext, temporaryPath string) error {
	urls := data.resolvedImageURLs()
	total := len(urls)
	if total == 0 {
		return wechatPlatformError("wechat.invalid_resource", "微信图集缺少图片地址", false, "refresh_source", errors.New("empty image urls"))
	}

	tempDir := utils.AlbumTempDir(temporaryPath)
	state, err := utils.LoadAlbumState(tempDir)
	if err != nil || state == nil || state.Total != total || state.DestPath != temporaryPath {
		_ = os.RemoveAll(tempDir)
		state = &utils.AlbumState{
			Total:    total,
			DestPath: temporaryPath,
			TempDir:  tempDir,
		}
		if err := utils.SaveAlbumState(state); err != nil {
			return err
		}
	}

	completed := make(map[int]struct{}, len(state.Completed))
	var downloadedBytes int64
	for _, idx := range state.Completed {
		if idx < 0 || idx >= total {
			continue
		}
		imgPath := utils.AlbumImageTempPath(tempDir, idx)
		if fi, statErr := os.Stat(imgPath); statErr == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
			completed[idx] = struct{}{}
			downloadedBytes += fi.Size()
		}
	}

	reportAlbumProgress := func(done int, bytesLoaded int64) error {
		percent := 0.0
		if total > 0 {
			percent = float64(done) * 100 / float64(total)
		}
		return execution.UpdateTaskProgress(downloadtask.TaskProgressUpdate{
			StageID:      "album_download",
			StageLabel:   "下载微信图集",
			StagePercent: downloadtask.ProgressPercent(percent),
			BytesLoaded:  bytesLoaded,
			ItemsDone:    done,
			ItemsTotal:   total,
		})
	}
	if err := reportAlbumProgress(len(completed), downloadedBytes); err != nil {
		return err
	}

	headers := wechatDownloadHeaders(data.Headers)
	for i, imgURL := range urls {
		if _, ok := completed[i]; ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			_ = saveSortedAlbumState(state, completed)
			return err
		}
		imgTempPath := utils.AlbumImageTempPath(tempDir, i)
		if err := rejectInvalidMediaContentType(ctx, execution.Fetcher(), imgURL, headers, false); err != nil {
			_ = saveSortedAlbumState(state, completed)
			return err
		}
		res, dlErr := execution.Fetcher().Download(ctx, fetch.FetchRequest{
			URL:     imgURL,
			Headers: headers,
			ResumePolicy: fetch.ResumePolicy{
				Enabled:                 true,
				RestartWhenRangeIgnored: true,
			},
			RetryPolicy: fetch.RetryPolicy{
				MaxAttempts:    3,
				InitialBackoff: 200 * time.Millisecond,
				MaxBackoff:     2 * time.Second,
			},
		}, fetch.Destination{
			TemporaryPath:   imgTempPath,
			ResumeStatePath: imgTempPath + ".resume.json",
		}, nil)
		if dlErr != nil {
			_ = saveSortedAlbumState(state, completed)
			return wechatExecutionError(dlErr)
		}
		_ = os.Remove(res.ResumeStatePath)
		if looksLikeHTMLOrJSONErrorFile(res.TemporaryPath) {
			_ = os.Remove(res.TemporaryPath)
			_ = saveSortedAlbumState(state, completed)
			return wechatPlatformError("wechat.invalid_resource", "下载到的图集图片无效，链接可能已过期", false, "refresh_source", errors.New("album image payload looks like HTML/JSON"))
		}
		downloadedBytes += res.Downloaded
		completed[i] = struct{}{}
		if err := saveSortedAlbumState(state, completed); err != nil {
			return err
		}
		if err := reportAlbumProgress(len(completed), downloadedBytes); err != nil {
			return err
		}
	}

	zipFiles := make([]utils.ZipFile, 0, total)
	for i, imgURL := range urls {
		imgPath := utils.AlbumImageTempPath(tempDir, i)
		ext := detectImageExtension(imgPath, imgURL)
		zipFiles = append(zipFiles, utils.ZipFile{
			Path: imgPath,
			Name: fmt.Sprintf("%02d%s", i+1, ext),
		})
	}
	if err := utils.WriteZipAtomicContext(ctx, temporaryPath, zipFiles, utils.WriteZipOptions{
		BufferSize: 256 * 1024,
		Overwrite:  true,
		Store:      true,
	}); err != nil {
		return err
	}

	size, digest, err := inspectWeChatTempFile(temporaryPath)
	if err != nil {
		return err
	}
	if _, err := execution.PublishFinal(ctx, temporaryPath, downloadtask.TaskArtifactDraft{
		MediaType: "application/zip",
		Size:      size,
		SHA256:    digest,
		Primary:   true,
	}); err != nil {
		return err
	}
	bestEffortRemoveWeChatTempDir(execution, tempDir, "album-temp")
	return nil
}

func saveSortedAlbumState(state *utils.AlbumState, completed map[int]struct{}) error {
	state.Completed = state.Completed[:0]
	for idx := range completed {
		state.Completed = append(state.Completed, idx)
	}
	sort.Ints(state.Completed)
	return utils.SaveAlbumState(state)
}

func inspectWeChatTempFile(filePath string) (int64, string, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return 0, "", err
	}
	f, err := os.Open(filePath)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return 0, "", err
	}
	return info.Size(), hex.EncodeToString(h.Sum(nil)), nil
}

func looksLikeHTMLOrJSONErrorFile(filePath string) bool {
	f, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 64)
	n, err := f.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	sample := strings.ToLower(strings.TrimSpace(string(buf[:n])))
	if sample == "" {
		return true
	}
	return strings.HasPrefix(sample, "<!doctype html") ||
		strings.HasPrefix(sample, "<html") ||
		strings.HasPrefix(sample, "<?xml") ||
		strings.HasPrefix(sample, "#extm3u") ||
		strings.HasPrefix(sample, "{\"err") ||
		strings.HasPrefix(sample, "{\"code") ||
		strings.HasPrefix(sample, "{\"ret")
}

func isRejectedMediaContentType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if ct == "" {
		return false
	}
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	if strings.HasPrefix(ct, "text/") {
		return true
	}
	if ct == "application/json" || ct == "application/xml" || ct == "application/xhtml+xml" {
		return true
	}
	return strings.Contains(ct, "mpegurl")
}

func rejectInvalidMediaContentType(ctx context.Context, fetcher fetch.Fetcher, rawURL string, headers map[string]string, isVideo bool) error {
	if fetcher == nil {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	probe, err := fetcher.Probe(probeCtx, fetch.ProbeRequest{
		URL:               rawURL,
		Headers:           headers,
		NoProgressTimeout: 5 * time.Second,
	})
	if err != nil || !isRejectedMediaContentType(probe.ContentType) {
		return nil
	}
	if isVideo {
		return wechatPlatformError(
			"wechat.invalid_video_format",
			"目标地址返回的不是有效的视频内容，链接可能已过期或为流媒体格式",
			false,
			"refresh_source",
			fmt.Errorf("rejected media content-type %q", probe.ContentType),
		)
	}
	return wechatPlatformError(
		"wechat.invalid_resource",
		"目标地址返回的不是有效的媒体内容，链接可能已过期",
		false,
		"refresh_source",
		fmt.Errorf("rejected media content-type %q", probe.ContentType),
	)
}

func detectWeChatAssetMediaType(filePath, rawURL, kind string) string {
	header := readFileHeaderPrefix(filePath, 16)
	if kind == MediaKindAudio {
		if len(header) >= 8 && string(header[4:8]) == "ftyp" {
			return "audio/mp4"
		}
		if len(header) >= 3 && string(header[0:3]) == "ID3" {
			return "audio/mpeg"
		}
		if len(header) >= 2 && header[0] == 0xFF && (header[1]&0xE0) == 0xE0 {
			return "audio/mpeg"
		}
		if len(header) >= 4 && string(header[0:4]) == "OggS" {
			return "audio/ogg"
		}
		if u, err := url.Parse(rawURL); err == nil {
			switch strings.ToLower(path.Ext(u.Path)) {
			case ".mp3":
				return "audio/mpeg"
			case ".aac":
				return "audio/aac"
			case ".ogg":
				return "audio/ogg"
			case ".wav":
				return "audio/wav"
			}
		}
		return "audio/mp4"
	}

	// Image MIME detection
	if len(header) >= 3 && header[0] == 0xFF && header[1] == 0xD8 && header[2] == 0xFF {
		return "image/jpeg"
	}
	if len(header) >= 8 && string(header[0:8]) == "\x89PNG\r\n\x1a\n" {
		return "image/png"
	}
	if len(header) >= 12 && string(header[0:4]) == "RIFF" && string(header[8:12]) == "WEBP" {
		return "image/webp"
	}
	if len(header) >= 6 && (string(header[0:6]) == "GIF87a" || string(header[0:6]) == "GIF89a") {
		return "image/gif"
	}
	if len(header) >= 12 && string(header[4:8]) == "ftyp" {
		brand := string(header[8:12])
		if brand == "avif" || brand == "avis" {
			return "image/avif"
		}
	}
	if u, err := url.Parse(rawURL); err == nil {
		switch strings.ToLower(path.Ext(u.Path)) {
		case ".png":
			return "image/png"
		case ".webp":
			return "image/webp"
		case ".gif":
			return "image/gif"
		case ".avif":
			return "image/avif"
		}
	}
	return "image/jpeg"
}

func detectImageExtension(filePath, rawURL string) string {
	switch detectWeChatAssetMediaType(filePath, rawURL, MediaKindImage) {
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/avif":
		return ".avif"
	default:
		return ".jpg"
	}
}

func readFileHeaderPrefix(filePath string, n int) []byte {
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, n)
	readN, err := f.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	return buf[:readN]
}

func bestEffortRemoveWeChatTempDir(execution downloadtask.TaskExecutionContext, dirPath, role string) {
	if strings.TrimSpace(dirPath) == "" {
		return
	}
	if err := os.RemoveAll(dirPath); err != nil && !os.IsNotExist(err) {
		_ = execution.RecordPostPublishCleanupFailure(downloadtask.TaskArtifact{
			Kind: downloadtask.TaskArtifactTemporary,
			Path: dirPath,
			Metadata: map[string]string{
				"platform":     string(downloadtask.PlatformWeChat),
				"role":         role,
				"cleanupError": err.Error(),
			},
		})
	}
}

func (Adapter) CleanupTask(_ context.Context, task downloadtask.TaskSnapshot, reason downloadtask.StopReason) error {
	if reason != downloadtask.StopReasonCancel && reason != downloadtask.StopReasonTaskRemoval {
		return nil
	}
	targetPath := plannedPath(task)
	if targetPath == "" {
		return nil
	}
	temporaryPath := wechatTemporaryPath(task.ID, targetPath)
	var cleanupErr error
	for _, path := range []string{
		temporaryPath,
		temporaryPath + ".resume.json",
		temporaryPath + ".assemble.tmp",
		wechatDecryptTemporaryPath(temporaryPath),
	} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			cleanupErr = errors.Join(cleanupErr, err)
		}
	}
	if err := os.RemoveAll(temporaryPath + ".multipart"); err != nil && !os.IsNotExist(err) {
		cleanupErr = errors.Join(cleanupErr, err)
	}
	if err := os.RemoveAll(utils.AlbumTempDir(temporaryPath)); err != nil && !os.IsNotExist(err) {
		cleanupErr = errors.Join(cleanupErr, err)
	}
	return cleanupErr
}

func taskPlatformData(task downloadtask.TaskSnapshot) (PlatformData, error) {
	var data PlatformData
	if err := downloadtask.RequireCurrentPlatformDataVersion(task); err != nil {
		return data, err
	}
	if len(task.PlatformData) == 0 {
		return data, errors.New("missing wechat platform data")
	}
	if err := json.Unmarshal(task.PlatformData, &data); err != nil {
		return data, fmt.Errorf("invalid wechat platform data: %w", err)
	}
	data.normalize()
	return data, nil
}

func prepareDownloadURL(rawURL, fileFormat string) string {
	rawURL = strings.TrimSpace(rawURL)
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	query := parsedURL.Query()
	query.Del("X-snsvideoflag")
	if fileFormat != "" {
		query.Set("X-snsvideoflag", fileFormat)
		logger.Info("[WeChat Download] Using quality format: %s", fileFormat)
	}
	parsedURL.RawQuery = query.Encode()
	return parsedURL.String()
}

func wechatDownloadHeaders(overrides map[string]string) map[string]string {
	headers := map[string]string{
		"User-Agent":      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
		"Referer":         "https://channels.weixin.qq.com/",
		"Accept-Encoding": "identity",
		"Accept":          "*/*",
	}
	for key, value := range cleanHeaders(overrides) {
		headers[key] = value
	}
	return headers
}

func cleanHeaders(headers map[string]string) map[string]string {
	result := make(map[string]string, len(headers))
	for key, value := range headers {
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if key != "" && value != "" {
			result[key] = value
		}
	}
	return result
}

func plannedPath(task downloadtask.TaskSnapshot) string {
	return strings.TrimSpace(task.OutputPolicy.PlannedFinalPath)
}

func wechatTemporaryPath(taskID, targetPath string) string {
	sum := sha256.Sum256([]byte(taskID))
	return filepath.Join(filepath.Dir(targetPath), "."+hex.EncodeToString(sum[:8])+".wechat.part")
}

func wechatDecryptTemporaryPath(encryptedPath string) string {
	return encryptedPath + ".decrypt"
}

func writeDecryptedTemporaryWithContext(ctx context.Context, sourcePath, destinationPath string, decryptedPrefix []byte) (string, error) {
	if err := os.Remove(destinationPath); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	source, err := os.Open(sourcePath)
	if err != nil {
		return "", err
	}
	defer source.Close()
	if _, err := source.Seek(int64(len(decryptedPrefix)), io.SeekStart); err != nil {
		return "", err
	}
	destination, err := os.OpenFile(destinationPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	removeDestination := true
	defer func() {
		_ = destination.Close()
		if removeDestination {
			_ = os.Remove(destinationPath)
		}
	}()

	hash := sha256.New()
	writer := io.MultiWriter(destination, hash)
	if len(decryptedPrefix) > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if _, err := writer.Write(decryptedPrefix); err != nil {
			return "", err
		}
	}

	buf := make([]byte, 256*1024)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, readErr := source.Read(buf)
		if n > 0 {
			written, writeErr := writer.Write(buf[:n])
			if writeErr != nil {
				return "", writeErr
			}
			if written != n {
				return "", io.ErrShortWrite
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}
	if err := destination.Sync(); err != nil {
		return "", err
	}
	if err := destination.Close(); err != nil {
		return "", err
	}
	removeDestination = false
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func wechatExecutionError(err error) error {
	if err == nil {
		return nil
	}
	var taskErr *downloadtask.TaskError
	if errors.As(err, &taskErr) {
		return err
	}
	var fetchErr *fetch.Error
	if errors.As(err, &fetchErr) {
		switch fetchErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
			return wechatPlatformError("wechat.resource_expired", "微信视频链接已过期", false, "refresh_source", err)
		case http.StatusTooManyRequests:
			return wechatPlatformError("wechat.risk_control", "微信视频请求频率受限，请稍后重试", true, "retry_later", err)
		}
	}
	return err
}

func bestEffortRemoveWeChatTemporary(execution downloadtask.TaskExecutionContext, path, role string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		_ = execution.RecordPostPublishCleanupFailure(downloadtask.TaskArtifact{
			Kind: downloadtask.TaskArtifactTemporary,
			Path: path,
			Metadata: map[string]string{
				"platform":     string(downloadtask.PlatformWeChat),
				"role":         role,
				"cleanupError": err.Error(),
			},
		})
	}
}

func wechatPlatformError(code, message string, retryable bool, userAction string, cause error) error {
	taskErr := &downloadtask.TaskError{
		Code:       code,
		Category:   downloadtask.TaskErrorCategoryPlatform,
		Message:    message,
		Retryable:  retryable,
		UserAction: userAction,
	}
	if cause != nil {
		taskErr.Cause = cause.Error()
	}
	return taskErr
}
