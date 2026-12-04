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
	"path/filepath"
	"strings"
	"sync"
	"time"

	"EasyDownload/internal/download/fetch"
	downloadtask "EasyDownload/internal/download/task"
	"EasyDownload/internal/infra/logger"
)

// PlatformData is the complete persisted execution contract for a WeChat
// download. Runtime execution never reads legacy top-level DecodeKey/Quality.
type PlatformData struct {
	URL        string            `json:"url"`
	Headers    map[string]string `json:"headers,omitempty"`
	DecodeKey  string            `json:"decodeKey,omitempty"`
	FileFormat string            `json:"fileFormat,omitempty"`
}

func MarshalPlatformData(rawURL string, headers map[string]string, decodeKey, fileFormat string) (json.RawMessage, error) {
	data := PlatformData{
		URL:        strings.TrimSpace(rawURL),
		Headers:    cleanHeaders(headers),
		DecodeKey:  strings.TrimSpace(decodeKey),
		FileFormat: strings.TrimSpace(fileFormat),
	}
	if err := data.Validate(); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("marshal wechat platform data: %w", err)
	}
	return encoded, nil
}

func (data PlatformData) Validate() error {
	if strings.TrimSpace(data.URL) == "" {
		return errors.New("wechat task url is required")
	}
	if ok, reason := IsValidVODURL(data.URL); !ok {
		return fmt.Errorf("invalid wechat video url (%s)", reason)
	}
	if data.DecodeKey != "" {
		if _, err := ParseDecodeKey(data.DecodeKey); err != nil {
			return fmt.Errorf("invalid wechat decode key: %w", err)
		}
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
	downloadURL := prepareDownloadURL(data.URL, data.FileFormat)
	result, err := execution.Fetcher().Download(fetchContext, fetch.FetchRequest{
		URL:     downloadURL,
		Headers: wechatDownloadHeaders(data.Headers),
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
	data.URL = strings.TrimSpace(data.URL)
	data.DecodeKey = strings.TrimSpace(data.DecodeKey)
	data.FileFormat = strings.TrimSpace(data.FileFormat)
	data.Headers = cleanHeaders(data.Headers)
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
		"User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
		"Referer":    "https://channels.weixin.qq.com/",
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
