package douyin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"EasyDownload/internal/infra/logger"
	"EasyDownload/internal/utils"
)

// Default values for download operations.
const (
	// defaultReferer is used in HTTP headers to mimic browser requests.
	defaultReferer = "https://www.douyin.com/"
	// albumConcurrency is the number of concurrent image downloads for albums.
	albumConcurrency = 4
	// albumMaxRetry is the maximum retry attempts for failed image downloads.
	albumMaxRetry = 3
	// albumStateSaveBatch controls how often album download state is persisted.
	// State is saved every N completed images to reduce IO overhead.
	albumStateSaveBatch = 5
)

// Error definitions for download operations.
var (
	// ErrStreamNotFound indicates the requested video quality stream was not found.
	ErrStreamNotFound = errors.New("douyin stream not found")
	// ErrNoImages indicates an album has no images to download.
	ErrNoImages = errors.New("douyin album has no images")
)

// Downloader handles downloading Douyin videos and albums.
// It supports resumable downloads, multi-part downloads for videos,
// and concurrent image downloads for albums with ZIP packaging.
type Downloader struct {
	httpClient *http.Client // HTTP client for download requests
	fetcher    fetch.Fetcher
	userAgent  string // User-Agent header for requests
	referer    string // Referer header for requests
}

// NewDownloader creates a new Downloader with default settings.
func NewDownloader() *Downloader {
	return &Downloader{
		httpClient: &http.Client{Timeout: 0},
		userAgent:  defaultUserAgent,
		referer:    defaultReferer,
	}
}

// DownloadVideo downloads a video at the specified quality to the destination path.
// The qualityKey should match one of the available stream quality keys (e.g., "720p", "1080p").
// If the quality is not found, it falls back to the first available stream.
// Progress is reported via the progressFn callback (0-100 percentage).
func (d *Downloader) DownloadVideo(item *DouyinItem, qualityKey string, destPath string, progressFn func(float64)) error {
	return d.downloadVideoWithContext(context.Background(), item, qualityKey, destPath, progressFn, nil)
}

// downloadVideoWithContext is the internal implementation for video downloads.
// It supports context cancellation and provides both percentage and byte-level progress.
// Uses multi-part download for large files if the server supports range requests.
func (d *Downloader) downloadVideoWithContext(ctx context.Context, item *DouyinItem, qualityKey string, destPath string, progressFn func(float64), bytesFn func(downloaded, total int64)) error {
	if item == nil {
		return fmt.Errorf("nil douyin item")
	}
	if destPath == "" {
		return fmt.Errorf("empty dest path")
	}

	stream := selectStream(item, qualityKey)
	if stream == nil {
		return ErrStreamNotFound
	}

	result, err := d.downloadVideoURLWithFetcher(ctx, d.fetcher, stream.URL, destPath, stream.Size, progressFn, bytesFn)
	if err != nil {
		return err
	}
	return removeFetchResumeState(result.ResumeStatePath)
}

// DownloadAlbum downloads all images from an album and packages them into a ZIP file.
// Progress is reported via the progressFn callback (0-100 percentage).
// Supports resumable downloads - if interrupted, progress is preserved and can be resumed.
func (d *Downloader) DownloadAlbum(item *DouyinItem, destPath string, progressFn func(float64)) error {
	return d.downloadAlbumWithContext(context.Background(), item, destPath, progressFn, nil)
}

// downloadAlbumWithContext downloads all album images with context support.
func (d *Downloader) downloadAlbumWithContext(ctx context.Context, item *DouyinItem, destPath string, progressFn func(float64), bytesFn func(downloaded, total int64)) error {
	return d.downloadImagesCore(ctx, d.fetcher, item, nil, destPath, progressFn, bytesFn)
}

func (d *Downloader) downloadAlbumWithFetcher(ctx context.Context, fetcher fetch.Fetcher, item *DouyinItem, destPath string, progressFn func(float64), bytesFn func(downloaded, total int64)) error {
	return d.downloadImagesCore(ctx, fetcher, item, nil, destPath, progressFn, bytesFn)
}

// downloadImagesCore is the unified core method for downloading album images.
// It supports both full album downloads (indices == nil) and selective downloads.
//
// Album Download Process:
//  1. Load or create download state from temp directory
//  2. Download images concurrently (up to albumConcurrency at once)
//  3. Save progress periodically to support resume
//  4. Package completed images into a ZIP file
//  5. Clean up temp directory
//
// The state file tracks which images have been downloaded, allowing resume
// after interruption without re-downloading completed images.
func (d *Downloader) downloadImagesCore(
	ctx context.Context,
	fetcher fetch.Fetcher,
	item *DouyinItem,
	indices []int,
	destPath string,
	progressFn func(float64),
	bytesFn func(downloaded, total int64),
) error {
	if item == nil {
		return fmt.Errorf("nil douyin item")
	}
	if len(item.Images) == 0 {
		return ErrNoImages
	}
	if destPath == "" {
		return fmt.Errorf("empty dest path")
	}
	if indices != nil && len(indices) == 0 {
		return fmt.Errorf("empty indices")
	}
	if fetcher == nil {
		return fmt.Errorf("fetcher is required")
	}

	// Determine which indices to download.
	// nil means all images; otherwise use the provided indices.
	selected := indices
	if selected == nil {
		selected = make([]int, len(item.Images))
		for i := range item.Images {
			selected[i] = i
		}
	} else {
		selected = append([]int(nil), indices...)
		for _, idx := range selected {
			if idx < 0 || idx >= len(item.Images) {
				return fmt.Errorf("index out of range: %d", idx)
			}
		}
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return err
	}

	total := len(selected)
	tempDir := utils.AlbumTempDir(destPath)

	// Load existing download state or create new one.
	// State tracks which images have been completed for resume support.
	state, err := utils.LoadAlbumState(tempDir)
	if err != nil {
		logger.Warn("[Douyin] corrupted album state in %s, resetting: %v", tempDir, err)
		state = nil
	}

	// Normalize indices for consistent comparison (order-independent).
	normalizedSelected := utils.NormalizeIndices(selected)

	// Check if state needs reset (different dest, different selection, etc.).
	reset := state == nil || state.Total != total || state.DestPath != destPath
	if !reset {
		if indices == nil {
			reset = len(state.Indices) != 0
		} else {
			reset = !utils.SameIntSlice(state.Indices, normalizedSelected)
		}
	}
	if reset {
		if err := os.RemoveAll(tempDir); err != nil {
			logger.Warn("[Douyin] failed to remove temp dir %s: %v", tempDir, err)
		}
		state = &utils.AlbumState{
			Total:    total,
			DestPath: destPath,
			TempDir:  tempDir,
		}
		if indices != nil {
			state.Indices = normalizedSelected
		}
		if err := utils.SaveAlbumState(state); err != nil {
			return err
		}
	}

	// Build target set for validation.
	targetSet := make(map[int]struct{}, len(selected))
	for _, idx := range selected {
		targetSet[idx] = struct{}{}
	}

	// Validate completed items from state - verify temp files still exist.
	completed := make(map[int]struct{}, len(state.Completed))
	for _, idx := range state.Completed {
		if idx < 0 || idx >= len(item.Images) {
			continue
		}
		if _, ok := targetSet[idx]; !ok {
			continue
		}
		if isNonEmptyRegularFile(utils.AlbumImageTempPath(tempDir, idx)) {
			completed[idx] = struct{}{}
		}
	}
	state.Completed = state.Completed[:0]
	for idx := range completed {
		state.Completed = append(state.Completed, idx)
	}
	sort.Ints(state.Completed) // Ensure stable ordering for reproducible state files.
	if err := utils.SaveAlbumState(state); err != nil {
		return err
	}

	// Track actual downloaded bytes (not image count) for accurate progress.
	var downloadedBytes int64
	completedCount := len(completed)

	// Sum up bytes from already completed temp files.
	for idx := range completed {
		if fi, err := os.Stat(utils.AlbumImageTempPath(tempDir, idx)); err == nil {
			downloadedBytes += fi.Size()
		}
	}

	// Report initial progress (from resumed state).
	if bytesFn != nil {
		bytesFn(downloadedBytes, 0) // total=0 means unknown
	}
	if progressFn != nil && total > 0 {
		progressFn(float64(completedCount) / float64(total) * 100)
	}

	// Already complete? Skip to final packaging.
	if completedCount == total && utils.FileExists(destPath) {
		if progressFn != nil {
			progressFn(100)
		}
		if bytesFn != nil {
			bytesFn(downloadedBytes, downloadedBytes) // final: downloaded == total
		}
		return nil
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Concurrent download coordination.
	var wg sync.WaitGroup
	sem := make(chan struct{}, albumConcurrency) // Limit concurrent downloads.
	var firstErr error
	var mu sync.Mutex
	var progressMu sync.Mutex
	var stateSaveMu sync.Mutex
	var lastSavedCount int
	completedSinceSave := 0

	saveStateSerialized := func(snapshot *utils.AlbumState) error {
		stateSaveMu.Lock()
		defer stateSaveMu.Unlock()
		if len(snapshot.Completed) < lastSavedCount {
			return nil
		}
		if err := utils.SaveAlbumState(snapshot); err != nil {
			return err
		}
		lastSavedCount = len(snapshot.Completed)
		return nil
	}

	// setErr captures the first error and cancels remaining downloads.
	setErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		mu.Unlock()
	}

	// Launch concurrent media downloads (images or videos).
	for _, idx := range selected {
		if _, ok := completed[idx]; ok {
			continue // Already downloaded in previous session.
		}
		idx := idx // Capture for goroutine.
		img := item.Images[idx]

		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			// Determine download URL: prefer VideoURL for video items, otherwise use image URL.
			downloadURL := strings.TrimSpace(img.URL)
			if v := strings.TrimSpace(img.VideoURL); v != "" {
				downloadURL = v
			}
			if downloadURL == "" {
				setErr(fmt.Errorf("empty album media url: index %d", idx))
				return
			}

			tempPath := utils.AlbumImageTempPath(tempDir, idx)
			var dataSize int64

			headers := d.effectiveHeaders()
			_, err := d.downloadMediaFileWithOptions(ctx, fetcher, downloadURL, nil, "", tempPath, headers, 0, false, nil)
			if err != nil {
				setErr(err)
				return
			}
			if fi, err := os.Stat(tempPath); err == nil {
				dataSize = fi.Size()
			}

			// Update state under lock, then run state persistence & callbacks outside lock.
			var stateCopy *utils.AlbumState
			var reportPercent float64
			var reportBytes int64
			recorded := false
			mu.Lock()
			if _, ok := completed[idx]; !ok {
				completed[idx] = struct{}{}
				state.Completed = append(state.Completed, idx)

				completedCount++
				downloadedBytes += dataSize
				completedSinceSave++
				recorded = true
				reportPercent = float64(completedCount) / float64(total) * 100
				reportBytes = downloadedBytes

				if completedSinceSave >= albumStateSaveBatch {
					completedClone := append([]int(nil), state.Completed...)
					sort.Ints(completedClone)
					stateCopy = &utils.AlbumState{
						Total:     state.Total,
						Completed: completedClone,
						DestPath:  state.DestPath,
						TempDir:   state.TempDir,
						Indices:   append([]int(nil), state.Indices...),
					}
					completedSinceSave = 0
				}
			}
			mu.Unlock()

			if recorded {
				progressMu.Lock()
				if progressFn != nil {
					progressFn(reportPercent)
				}
				if bytesFn != nil {
					bytesFn(reportBytes, 0) // total=0 means unknown
				}
				progressMu.Unlock()
			}

			if stateCopy != nil {
				if err := saveStateSerialized(stateCopy); err != nil {
					setErr(err)
					return
				}
			}
		}()
	}

	wg.Wait()

	sort.Ints(state.Completed)
	// Handle errors - save state for resume on next attempt.
	if firstErr != nil {
		_ = saveStateSerialized(state)
		return firstErr
	}
	if ctx.Err() != nil {
		_ = saveStateSerialized(state)
		return ctx.Err()
	}

	// Force final state save.
	if err := saveStateSerialized(state); err != nil {
		return err
	}

	// Package all downloaded images into a ZIP archive (context-aware, Store method).
	if err := writeAlbumZipContext(ctx, destPath, tempDir, item.Images, selected); err != nil {
		return err
	}

	if progressFn != nil {
		progressFn(100)
	}
	if bytesFn != nil {
		bytesFn(downloadedBytes, downloadedBytes) // final: downloaded == total
	}

	return nil
}

// DownloadAlbumPartial downloads only the specified image indices into a ZIP.
// Indices are 0-based. This allows users to select specific images from an album.
func (d *Downloader) DownloadAlbumPartial(item *DouyinItem, indices []int, destPath string, progressFn func(float64)) error {
	return d.DownloadAlbumPartialWithContext(context.Background(), item, indices, destPath, progressFn)
}

// DownloadAlbumPartialWithContext is the context-aware variant for selective album downloads.
// Used by DownloadManager for cancellation support.
func (d *Downloader) DownloadAlbumPartialWithContext(ctx context.Context, item *DouyinItem, indices []int, destPath string, progressFn func(float64)) error {
	return d.DownloadAlbumPartialWithBytes(ctx, item, indices, destPath, progressFn, nil)
}

// DownloadAlbumPartialWithBytes is the full variant with both percentage and byte-level progress.
func (d *Downloader) DownloadAlbumPartialWithBytes(ctx context.Context, item *DouyinItem, indices []int, destPath string, progressFn func(float64), bytesFn func(downloaded, total int64)) error {
	return d.downloadAlbumPartialWithFetcher(ctx, d.fetcher, item, indices, destPath, progressFn, bytesFn)
}

func (d *Downloader) downloadAlbumPartialWithFetcher(ctx context.Context, fetcher fetch.Fetcher, item *DouyinItem, indices []int, destPath string, progressFn func(float64), bytesFn func(downloaded, total int64)) error {
	if item == nil {
		return fmt.Errorf("nil douyin item")
	}
	if len(item.Images) == 0 {
		return ErrNoImages
	}
	if destPath == "" {
		return fmt.Errorf("empty dest path")
	}
	if len(indices) == 0 {
		return fmt.Errorf("empty indices")
	}

	// Normalize and deduplicate indices to prevent duplicate downloads.
	normalized := make([]int, 0, len(indices))
	seen := make(map[int]struct{}, len(indices))
	for _, idx := range indices {
		if idx < 0 || idx >= len(item.Images) {
			return fmt.Errorf("index out of range: %d", idx)
		}
		if _, ok := seen[idx]; ok {
			continue
		}
		seen[idx] = struct{}{}
		normalized = append(normalized, idx)
	}
	if len(normalized) == 0 {
		return fmt.Errorf("empty indices")
	}

	return d.downloadImagesCore(ctx, fetcher, item, normalized, destPath, progressFn, bytesFn)
}

// getHTTPClient returns the configured HTTP client or a default one.
func (d *Downloader) getHTTPClient() *http.Client {
	if d.httpClient != nil {
		return d.httpClient
	}
	return &http.Client{Timeout: 0}
}

// applyHeaders sets required HTTP headers for Douyin download requests.
func (d *Downloader) applyHeaders(req *http.Request) {
	ua := strings.TrimSpace(d.userAgent)
	if ua == "" {
		ua = defaultUserAgent
	}
	referer := strings.TrimSpace(d.referer)
	if referer == "" {
		referer = defaultReferer
	}

	req.Header.Set("User-Agent", ua)
	req.Header.Set("Referer", referer)
	req.Header.Set("Origin", originFromReferer(referer))
	req.Header.Set("Accept", "*/*")
}

// originFromReferer extracts the origin (scheme + host) from a referer URL.
func originFromReferer(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "https://www.douyin.com"
	}
	u, err := url.Parse(ref)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ref
	}
	return fmt.Sprintf("%s://%s", u.Scheme, u.Host)
}

// selectStream finds a stream matching the requested quality key.
// Falls back to the first (highest quality) stream if not found.
func selectStream(item *DouyinItem, qualityKey string) *Stream {
	if item == nil || len(item.Streams) == 0 {
		logger.Warn("[Douyin] selectStream: no streams available")
		return nil
	}

	q := strings.ToLower(strings.TrimSpace(qualityKey))
	logger.Debug("[Douyin] selectStream: requested qualityKey=%q, available streams=%d", qualityKey, len(item.Streams))

	if q != "" {
		for i := range item.Streams {
			if strings.ToLower(item.Streams[i].QualityKey) == q {
				s := &item.Streams[i]
				logger.Debug("[Douyin] selectStream: matched stream QualityKey=%s, Resolution=%dx%d, Bitrate=%d",
					s.QualityKey, s.Width, s.Height, s.Bitrate)
				return s
			}
		}
		logger.Warn("[Douyin] selectStream: requested quality %q not found, falling back to first stream", qualityKey)
	}

	s := &item.Streams[0]
	logger.Debug("[Douyin] selectStream: using first stream QualityKey=%s, Resolution=%dx%d, Bitrate=%d",
		s.QualityKey, s.Width, s.Height, s.Bitrate)
	return s
}

// imageFileName generates a filename for an album image.
// Format: {sequence}_{original_name}.{ext}
// Example: "1_abc123.jpg", "2_image_2.png"
func imageFileName(idx int, rawURL string) string {
	seq := idx + 1
	base := ""

	if u, err := url.Parse(rawURL); err == nil && u.Path != "" {
		base = path.Base(u.Path)
	}
	if base == "" || base == "/" || base == "." {
		base = fmt.Sprintf("image_%d", seq)
	}

	extRaw := path.Ext(base)
	ext := strings.ToLower(extRaw)
	name := strings.TrimSuffix(base, extRaw)
	name = utils.SanitizeFileName(name, 50)
	if name == "" || name == "." || name == ".." {
		name = fmt.Sprintf("image_%d", seq)
	}

	if ext == "" {
		ext = ".jpg"
	}
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
	default:
		ext = ".jpg"
	}

	return fmt.Sprintf("%d_%s%s", seq, name, ext)
}

// videoFileName generates a filename for an album video.
// Format: {sequence}_{original_name}.{ext}
// Example: "1_abc123.mp4", "2_video_2.mp4"
func videoFileName(idx int, rawURL string) string {
	seq := idx + 1
	base := ""

	if u, err := url.Parse(rawURL); err == nil && u.Path != "" {
		base = path.Base(u.Path)
	}
	if base == "" || base == "/" || base == "." {
		base = fmt.Sprintf("video_%d", seq)
	}

	extRaw := path.Ext(base)
	ext := strings.ToLower(extRaw)
	name := strings.TrimSuffix(base, extRaw)
	name = utils.SanitizeFileName(name, 50)
	if name == "" || name == "." || name == ".." {
		name = fmt.Sprintf("video_%d", seq)
	}

	if ext == "" {
		ext = ".mp4"
	}
	switch ext {
	case ".mp4", ".mov", ".m4v", ".webm":
	default:
		ext = ".mp4"
	}

	return fmt.Sprintf("%d_%s%s", seq, name, ext)
}

// albumEntryName generates a filename for an album entry (image or video).
// Uses videoFileName if the item has VideoURL, otherwise uses imageFileName.
func albumEntryName(idx int, img Image) string {
	if strings.TrimSpace(img.VideoURL) != "" {
		return videoFileName(idx, img.VideoURL)
	}
	return imageFileName(idx, img.URL)
}

// douyinFileBase generates a base filename from item metadata.
// Combines author, title, and ID for a descriptive filename.
func douyinFileBase(item *DouyinItem) string {
	parts := []string{
		strings.TrimSpace(item.Author),
		strings.TrimSpace(item.Title),
		strings.TrimSpace(item.ID),
	}
	joined := strings.Trim(strings.Join(utils.FilterNonEmpty(parts), "_"), "._ ")
	if joined == "" {
		joined = "douyin"
	}
	return utils.SanitizeFileName(joined, 80)
}

// effectiveHeaders returns the current header configuration as a map.
func (d *Downloader) effectiveHeaders() map[string]string {
	ua := strings.TrimSpace(d.userAgent)
	if ua == "" {
		ua = defaultUserAgent
	}
	referer := strings.TrimSpace(d.referer)
	if referer == "" {
		referer = defaultReferer
	}
	return map[string]string{
		"User-Agent": ua,
		"Referer":    referer,
		"Origin":     originFromReferer(referer),
		"Accept":     "*/*",
	}
}

// downloadVideoURLWithFetcher downloads one already-selected stream. Stream and
// quality fallback stay in the adapter; this method only transfers one byte
// entity through the composition-root Fetcher.
const (
	douyinMultipartPartSize  = 4 * 1024 * 1024
	douyinMultipartThreshold = 8 * 1024 * 1024
)

func (d *Downloader) downloadVideoURLWithFetcher(ctx context.Context, fetcher fetch.Fetcher, rawURL string, temporaryPath string, totalHint int64, progressFn func(float64), bytesFn func(downloaded, total int64)) (fetch.FetchResult, error) {
	result, err := d.downloadMediaFileWithOptions(ctx, fetcher, rawURL, nil, "", temporaryPath, d.effectiveHeaders(), totalHint, true, func(p fetch.Progress) {
		if bytesFn != nil {
			bytesFn(p.Downloaded, p.Total)
		}
		if progressFn != nil && p.Total > 0 {
			progressFn(float64(p.Downloaded) / float64(p.Total) * 100)
		}
	})
	if err != nil {
		return fetch.FetchResult{}, err
	}
	if progressFn != nil {
		progressFn(100)
	}
	return result, nil
}

func (d *Downloader) downloadVideoURLWithKey(ctx context.Context, fetcher fetch.Fetcher, resourceKey string, rawURL string, temporaryPath string, onProgress fetch.ProgressReporter) (fetch.FetchResult, error) {
	return d.downloadMediaFileWithOptions(ctx, fetcher, rawURL, nil, resourceKey, temporaryPath, d.effectiveHeaders(), 0, true, onProgress)
}

func (d *Downloader) downloadMediaFile(ctx context.Context, fetcher fetch.Fetcher, rawURL string, temporaryPath string, headers map[string]string, totalHint int64, progress func(downloaded, total int64)) (fetch.FetchResult, error) {
	var reporter fetch.ProgressReporter
	if progress != nil {
		reporter = func(p fetch.Progress) {
			progress(p.Downloaded, p.Total)
		}
	}
	return d.downloadMediaFileWithOptions(ctx, fetcher, rawURL, nil, "", temporaryPath, headers, totalHint, false, reporter)
}

func (d *Downloader) downloadMediaFileWithOptions(
	ctx context.Context,
	fetcher fetch.Fetcher,
	rawURL string,
	equivalentMirrors []string,
	resourceKey string,
	temporaryPath string,
	headers map[string]string,
	totalHint int64,
	enableMultipart bool,
	reporter fetch.ProgressReporter,
) (fetch.FetchResult, error) {
	if fetcher == nil {
		return fetch.FetchResult{}, errors.New("fetcher is required")
	}
	req := fetch.Request{
		URL:                  rawURL,
		EquivalentMirrorURLs: equivalentMirrors,
		Headers:              headers,
		Identity: fetch.ResourceIdentity{
			Key:          strings.TrimSpace(resourceKey),
			ExpectedSize: totalHint,
		},
		ResumePolicy: fetch.ResumePolicy{
			Enabled:                 true,
			RestartWhenRangeIgnored: true,
		},
		RetryPolicy: fetch.RetryPolicy{
			MaxAttempts:    3,
			InitialBackoff: 200 * time.Millisecond,
			MaxBackoff:     2 * time.Second,
		},
	}
	if enableMultipart {
		req.MultipartPolicy = fetch.MultipartPolicy{
			Enabled:   true,
			PartSize:  douyinMultipartPartSize,
			Threshold: douyinMultipartThreshold,
		}
	}
	result, err := fetcher.Download(ctx, req, fetch.Destination{
		TemporaryPath:   temporaryPath,
		ResumeStatePath: temporaryPath + ".resume.json",
	}, reporter)
	if err != nil {
		var fetchErr *fetch.Error
		if errors.As(err, &fetchErr) && fetchErr.Kind == fetch.ErrorStatusCode {
			if fetchErr.StatusCode == http.StatusForbidden || fetchErr.StatusCode == http.StatusTooManyRequests {
				return fetch.FetchResult{}, fmt.Errorf("douyin download forbidden: status %d: %w", fetchErr.StatusCode, err)
			}
			return fetch.FetchResult{}, fmt.Errorf("unexpected douyin response: %d: %w", fetchErr.StatusCode, err)
		}
		return fetch.FetchResult{}, err
	}
	if reporter != nil {
		total := result.Total
		if total <= 0 {
			total = result.Downloaded
		}
		reporter(fetch.Progress{Downloaded: result.Downloaded, Total: total, Kind: fetch.ProgressUpdate})
	}
	return result, nil
}

func isNonEmptyRegularFile(filePath string) bool {
	fi, err := os.Stat(filePath)
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

func removeFetchResumeState(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove douyin resume state: %w", err)
	}
	return nil
}

// writeAlbumZip creates a ZIP archive containing all downloaded album images.
// Uses a temp file and atomic rename for crash safety.
func writeAlbumZip(destPath, tempDir string, images []Image, indices []int) error {
	return writeAlbumZipContext(context.Background(), destPath, tempDir, images, indices)
}

func writeAlbumZipContext(ctx context.Context, destPath, tempDir string, images []Image, indices []int) (err error) {
	if len(indices) == 0 {
		indices = make([]int, len(images))
		for i := range images {
			indices[i] = i
		}
	}

	const zipBufferSize = 256 * 1024

	files := make([]utils.ZipFile, 0, len(indices))
	for _, idx := range indices {
		if idx < 0 || idx >= len(images) {
			return fmt.Errorf("index out of range: %d", idx)
		}
		files = append(files, utils.ZipFile{
			Path: utils.AlbumImageTempPath(tempDir, idx),
			Name: albumEntryName(idx, images[idx]),
		})
	}

	return utils.WriteZipAtomicContext(ctx, destPath, files, utils.WriteZipOptions{
		BufferSize: zipBufferSize,
		Overwrite:  true,
		Store:      true,
	})
}

func (d *Downloader) downloadCommentImagesWithFetcher(
	ctx context.Context,
	fetcher fetch.Fetcher,
	images []CommentImage,
	dedupeByContent bool,
	destPath string,
	progressFn func(float64),
	bytesFn func(downloaded, total int64),
) error {
	if len(images) == 0 {
		return ErrNoImages
	}
	if destPath == "" {
		return fmt.Errorf("empty dest path")
	}
	if fetcher == nil {
		return fmt.Errorf("fetcher is required")
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return err
	}

	total := len(images)
	tempDir := utils.AlbumTempDir(destPath)
	state, err := utils.LoadAlbumState(tempDir)
	if err != nil {
		logger.Warn("[Douyin] corrupted comment album state in %s, resetting: %v", tempDir, err)
		state = nil
	}
	if state == nil || state.Total != total || state.DestPath != destPath {
		if err := os.RemoveAll(tempDir); err != nil {
			logger.Warn("[Douyin] failed to remove comment temp dir %s: %v", tempDir, err)
		}
		state = &utils.AlbumState{
			Total:    total,
			DestPath: destPath,
			TempDir:  tempDir,
		}
		if err := utils.SaveAlbumState(state); err != nil {
			return err
		}
	}

	completed := make(map[int]struct{}, len(state.Completed))
	for _, idx := range state.Completed {
		if idx < 0 || idx >= total {
			continue
		}
		if isNonEmptyRegularFile(utils.AlbumImageTempPath(tempDir, idx)) {
			completed[idx] = struct{}{}
		}
	}
	state.Completed = state.Completed[:0]
	for idx := range completed {
		state.Completed = append(state.Completed, idx)
	}
	sort.Ints(state.Completed)
	if err := utils.SaveAlbumState(state); err != nil {
		return err
	}

	var downloadedBytes int64
	completedCount := len(completed)
	for idx := range completed {
		if fi, err := os.Stat(utils.AlbumImageTempPath(tempDir, idx)); err == nil {
			downloadedBytes += fi.Size()
		}
	}
	if bytesFn != nil {
		bytesFn(downloadedBytes, 0)
	}
	if progressFn != nil && total > 0 {
		progressFn(float64(completedCount) / float64(total) * 100)
	}
	if completedCount == total && utils.FileExists(destPath) {
		if progressFn != nil {
			progressFn(100)
		}
		if bytesFn != nil {
			bytesFn(downloadedBytes, downloadedBytes)
		}
		return nil
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	sem := make(chan struct{}, albumConcurrency)
	var firstErr error
	var mu sync.Mutex
	var progressMu sync.Mutex
	var stateSaveMu sync.Mutex
	var lastSavedCount int
	completedSinceSave := 0

	saveStateSerialized := func(snapshot *utils.AlbumState) error {
		stateSaveMu.Lock()
		defer stateSaveMu.Unlock()
		if len(snapshot.Completed) < lastSavedCount {
			return nil
		}
		if err := utils.SaveAlbumState(snapshot); err != nil {
			return err
		}
		lastSavedCount = len(snapshot.Completed)
		return nil
	}

	setErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		mu.Unlock()
	}

	headers := map[string]string{
		"User-Agent": defaultUserAgent,
		"Accept":     "*/*",
	}

	for idx, img := range images {
		if _, ok := completed[idx]; ok {
			continue
		}
		idx := idx
		img := img
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			candidates := commentImageCandidateURLs(img)
			if len(candidates) == 0 {
				setErr(fmt.Errorf("empty douyin comment image url: index %d", idx))
				return
			}
			tempPath := utils.AlbumImageTempPath(tempDir, idx)
			resourceKey := ""
			if uri := strings.TrimSpace(img.URI); uri != "" {
				resourceKey = "douyin:comment_img:" + uri
			}
			if _, dlErr := d.downloadMediaFileWithOptions(ctx, fetcher, candidates[0], candidates[1:], resourceKey, tempPath, headers, 0, false, nil); dlErr != nil {
				setErr(dlErr)
				return
			}
			var dataSize int64
			if fi, err := os.Stat(tempPath); err == nil {
				dataSize = fi.Size()
			}

			var stateCopy *utils.AlbumState
			var reportPercent float64
			var reportBytes int64
			recorded := false
			mu.Lock()
			if _, ok := completed[idx]; !ok {
				completed[idx] = struct{}{}
				state.Completed = append(state.Completed, idx)
				completedCount++
				downloadedBytes += dataSize
				completedSinceSave++
				recorded = true
				reportPercent = float64(completedCount) / float64(total) * 100
				reportBytes = downloadedBytes
				if completedSinceSave >= albumStateSaveBatch {
					completedClone := append([]int(nil), state.Completed...)
					sort.Ints(completedClone)
					stateCopy = &utils.AlbumState{
						Total:     state.Total,
						Completed: completedClone,
						DestPath:  state.DestPath,
						TempDir:   state.TempDir,
					}
					completedSinceSave = 0
				}
			}
			mu.Unlock()

			if recorded {
				progressMu.Lock()
				if progressFn != nil {
					progressFn(reportPercent)
				}
				if bytesFn != nil {
					bytesFn(reportBytes, 0)
				}
				progressMu.Unlock()
			}

			if stateCopy != nil {
				if err := saveStateSerialized(stateCopy); err != nil {
					setErr(err)
					return
				}
			}
		}()
	}

	wg.Wait()

	sort.Ints(state.Completed)
	if firstErr != nil {
		_ = saveStateSerialized(state)
		return firstErr
	}
	if ctx.Err() != nil {
		_ = saveStateSerialized(state)
		return ctx.Err()
	}
	if err := saveStateSerialized(state); err != nil {
		return err
	}

	if err := writeCommentImagesZipContext(ctx, destPath, tempDir, images, dedupeByContent); err != nil {
		return err
	}
	if progressFn != nil {
		progressFn(100)
	}
	if bytesFn != nil {
		bytesFn(downloadedBytes, downloadedBytes)
	}
	return nil
}

func commentImageCandidateURLs(img CommentImage) []string {
	out := make([]string, 0, 1+len(img.FallbackURLs))
	if primary := strings.TrimSpace(img.URL); primary != "" {
		out = append(out, primary)
	}
	for _, fb := range img.FallbackURLs {
		if trimmed := strings.TrimSpace(fb); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func writeCommentImagesZip(destPath, tempDir string, images []CommentImage, dedupeByContent bool) error {
	return writeCommentImagesZipContext(context.Background(), destPath, tempDir, images, dedupeByContent)
}

func writeCommentImagesZipContext(ctx context.Context, destPath, tempDir string, images []CommentImage, dedupeByContent bool) error {
	const zipBufferSize = 256 * 1024
	files := make([]utils.ZipFile, 0, len(images))
	seenHashes := make(map[string]struct{}, len(images))
	seq := 0

	for idx, img := range images {
		if err := ctx.Err(); err != nil {
			return err
		}
		tempPath := utils.AlbumImageTempPath(tempDir, idx)
		if dedupeByContent {
			hashHex, err := sha256FileHex(tempPath)
			if err != nil {
				return err
			}
			if _, dup := seenHashes[hashHex]; dup {
				continue
			}
			seenHashes[hashHex] = struct{}{}
		}
		seq++
		ext := detectCommentImageExt(tempPath, img.URL)
		files = append(files, utils.ZipFile{
			Path: tempPath,
			Name: commentImageEntryName(seq, img, ext),
		})
	}
	if len(files) == 0 {
		return ErrNoImages
	}
	return utils.WriteZipAtomicContext(ctx, destPath, files, utils.WriteZipOptions{
		BufferSize: zipBufferSize,
		Overwrite:  true,
		Store:      true,
	})
}

func sha256FileHex(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func detectCommentImageExt(filePath, rawURL string) string {
	f, err := os.Open(filePath)
	if err == nil {
		var header [32]byte
		n, _ := f.Read(header[:])
		_ = f.Close()
		b := header[:n]
		if len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n" {
			return ".png"
		}
		if len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
			return ".webp"
		}
		if len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a") {
			return ".gif"
		}
		if len(b) >= 12 && (strings.Contains(string(b), "ftypheic") || strings.Contains(string(b), "ftypmif1")) {
			return ".heic"
		}
		if len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff {
			return ".jpg"
		}
	}
	if u, err := url.Parse(rawURL); err == nil {
		switch strings.ToLower(path.Ext(u.Path)) {
		case ".jpg", ".jpeg":
			return ".jpg"
		case ".png":
			return ".png"
		case ".webp":
			return ".webp"
		case ".gif":
			return ".gif"
		case ".heic":
			return ".heic"
		}
	}
	return ".jpg"
}

func commentImageEntryName(seq int, img CommentImage, ext string) string {
	role := "user"
	if img.IsAuthor {
		role = "author"
	}
	dims := ""
	if img.Width > 0 && img.Height > 0 {
		dims = fmt.Sprintf("_%dx%d", img.Width, img.Height)
	}
	cid := utils.SanitizeFileName(img.CommentID, 32)
	if cid == "" {
		cid = fmt.Sprintf("img_%d", seq)
	}
	return fmt.Sprintf("%02d_%s%s_digg%d_%s%s", seq, role, dims, img.DiggCount, cid, ext)
}
