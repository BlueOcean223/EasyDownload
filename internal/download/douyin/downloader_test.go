package douyin

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"EasyDownload/internal/download/fetch"
	downloadtask "EasyDownload/internal/download/task"
	"EasyDownload/internal/utils"
)

type testExecutionContext struct {
	fetcher         fetch.Fetcher
	finalPath       string
	progressCalled  bool
	progressMu      sync.Mutex
	progressUpdates []downloadtask.TaskProgressUpdate
	completedPath   string
}

func (e *testExecutionContext) Fetcher() fetch.Fetcher {
	if e.fetcher == nil {
		return fetch.New(nil)
	}
	return e.fetcher
}
func (*testExecutionContext) FFmpeg() downloadtask.FFmpegLocator        { return nil }
func (*testExecutionContext) Credentials() downloadtask.CredentialStore { return nil }

func (e *testExecutionContext) UpdateTaskProgress(update downloadtask.TaskProgressUpdate) error {
	e.progressMu.Lock()
	defer e.progressMu.Unlock()
	e.progressCalled = true
	e.progressUpdates = append(e.progressUpdates, update)
	return nil
}
func (e *testExecutionContext) RecordArtifact(downloadtask.TaskArtifact) error {
	return nil
}
func (e *testExecutionContext) RecordPostPublishCleanupFailure(downloadtask.TaskArtifact) error {
	return nil
}
func (e *testExecutionContext) RecordCheckpoint(downloadtask.PlatformCheckpointEnvelope) error {
	return nil
}
func (e *testExecutionContext) PublishFinal(_ context.Context, temporaryPath string, draft downloadtask.TaskArtifactDraft) (downloadtask.TaskArtifact, error) {
	target := e.finalPath
	if target == "" {
		target = temporaryPath
	}
	if target != temporaryPath {
		if err := os.Rename(temporaryPath, target); err != nil {
			return downloadtask.TaskArtifact{}, err
		}
	}
	e.completedPath = target
	return downloadtask.TaskArtifact{Kind: downloadtask.TaskArtifactFinal, Path: target, Size: draft.Size, MediaType: draft.MediaType, Primary: draft.Primary}, nil
}

func TestDouyinExpiredResourceReturnsStructuredPlatformError(t *testing.T) {
	err := douyinExecutionError(&fetch.Error{Kind: fetch.ErrorStatusCode, StatusCode: http.StatusForbidden})
	var taskErr *downloadtask.TaskError
	if !errors.As(err, &taskErr) {
		t.Fatalf("expected structured task error, got %T", err)
	}
	if taskErr.Code != "douyin.resource_expired" || taskErr.UserAction != "refresh_source" {
		t.Fatalf("unexpected task error: %+v", taskErr)
	}
}

func TestDownloadVideoSuccess(t *testing.T) {
	data := []byte("video-data-123")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != defaultReferer {
			t.Fatalf("unexpected referer: %s", r.Header.Get("Referer"))
		}
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		_, _ = w.Write(data)
	}))
	defer ts.Close()

	item := &DouyinItem{
		Type: "video",
		Streams: []Stream{
			{QualityKey: "1080p", URL: ts.URL + "/video.mp4"},
		},
	}

	dl := NewDownloader()
	dl.httpClient = ts.Client()
	dl.fetcher = fetch.New(ts.Client())

	dest := filepath.Join(t.TempDir(), "video.mp4")
	var progress []float64
	if err := dl.DownloadVideo(item, "1080p", dest, func(p float64) { progress = append(progress, p) }); err != nil {
		t.Fatalf("DownloadVideo error: %v", err)
	}

	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("unexpected content: %q", string(got))
	}
	if len(progress) == 0 || progress[len(progress)-1] < 99 {
		t.Fatalf("progress not reported to completion: %v", progress)
	}
}

func TestDownloadVideoSelectFallback(t *testing.T) {
	item := &DouyinItem{
		Type: "video",
		Streams: []Stream{
			{QualityKey: "720p", URL: "http://example.com/720"},
			{QualityKey: "1080p", URL: "http://example.com/1080"},
		},
	}

	if s := selectStream(item, "1080p"); s == nil || s.QualityKey != "1080p" {
		t.Fatalf("expected 1080p stream, got %+v", s)
	}
	if s := selectStream(item, ""); s == nil || s.QualityKey != "720p" {
		t.Fatalf("expected fallback first stream, got %+v", s)
	}
	if s := selectStream(&DouyinItem{}, "1080p"); s != nil {
		t.Fatal("expected nil stream for empty list")
	}
}

func TestDownloadVideoForbidden(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer ts.Close()

	item := &DouyinItem{
		Type:    "video",
		Streams: []Stream{{QualityKey: "any", URL: ts.URL}},
	}

	dl := NewDownloader()
	dl.httpClient = ts.Client()
	dl.fetcher = fetch.New(ts.Client())

	dest := filepath.Join(t.TempDir(), "video.mp4")
	if err := dl.DownloadVideo(item, "any", dest, nil); err == nil {
		t.Fatal("expected forbidden error")
	}
}

func TestDownloadAlbumZipAndRetry(t *testing.T) {
	type rec struct {
		count int
		body  string
	}
	records := map[string]*rec{
		"/img1.jpg": {body: "one"},
		"/img2.jpg": {body: "two"},
	}
	var mu sync.Mutex

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		rec, ok := records[r.URL.Path]
		if !ok {
			mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
			return
		}
		rec.count++
		count := rec.count
		body := rec.body
		mu.Unlock()

		if strings.Contains(r.URL.Path, "img1") && count == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer ts.Close()

	item := &DouyinItem{
		Type: "album",
		Images: []Image{
			{URL: ts.URL + "/img1.jpg"},
			{URL: ts.URL + "/img2.jpg"},
		},
	}

	dl := NewDownloader()
	dl.httpClient = ts.Client()
	dl.fetcher = fetch.New(ts.Client())

	dest := filepath.Join(t.TempDir(), "album.zip")
	var progress []float64
	if err := dl.DownloadAlbum(item, dest, func(p float64) { progress = append(progress, p) }); err != nil {
		t.Fatalf("DownloadAlbum error: %v", err)
	}

	zr, err := zip.OpenReader(dest)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer zr.Close()

	if len(zr.File) != 2 {
		t.Fatalf("expected 2 zip entries, got %d", len(zr.File))
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	sort.Strings(names)
	expected := []string{"1_img1.jpg", "2_img2.jpg"}
	sort.Strings(expected)
	if !equalStrings(names, expected) {
		t.Fatalf("unexpected zip names: %v", names)
	}

	if len(progress) == 0 || progress[len(progress)-1] < 99 {
		t.Fatalf("progress not completed: %v", progress)
	}

	mu.Lock()
	retries := records["/img1.jpg"].count
	mu.Unlock()
	if retries < 2 {
		t.Fatalf("expected retry for img1, got %d attempts", retries)
	}
}

func TestDownloadAlbumNoImages(t *testing.T) {
	dl := NewDownloader()
	err := dl.DownloadAlbum(&DouyinItem{}, filepath.Join(t.TempDir(), "x.zip"), nil)
	if !errors.Is(err, ErrNoImages) {
		t.Fatalf("expected ErrNoImages, got %v", err)
	}
}

func TestAdapterRunTaskVideo(t *testing.T) {
	data := []byte("hello")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		_, _ = w.Write(data)
	}))
	defer ts.Close()

	item := &DouyinItem{
		Type: "video",
		Streams: []Stream{
			{QualityKey: "720p", URL: ts.URL},
		},
	}

	dl := NewDownloader()
	dl.httpClient = ts.Client()
	dl.fetcher = fetch.New(ts.Client())

	destDir := t.TempDir()
	platformData, err := MarshalTaskData(item, "720p", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	finalPath := filepath.Join(destDir, "video.mp4")
	execution := &testExecutionContext{fetcher: fetch.New(ts.Client()), finalPath: finalPath}
	err = NewAdapter(dl).RunTask(context.Background(), downloadtask.TaskSnapshot{
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		ID:                  "douyin-test",
		OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: finalPath},
		PlatformData:        platformData,
	}, execution)
	if err != nil {
		t.Fatalf("adapter run error: %v", err)
	}
	if !execution.progressCalled {
		t.Fatal("expected progress callback")
	}
	if execution.completedPath == "" {
		t.Fatal("expected completion callback")
	}
	info, err := os.Stat(execution.completedPath)
	if err != nil || info.Size() == 0 {
		t.Fatalf("expected output file, got err=%v size=%d", err, info.Size())
	}
}

func TestImageFileNameFallback(t *testing.T) {
	name := imageFileName(0, "")
	if !strings.HasPrefix(name, "1_image_") && !strings.HasPrefix(name, "1_image") {
		t.Fatalf("unexpected fallback name: %s", name)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestDownloadVideoNilItem(t *testing.T) {
	dl := NewDownloader()
	err := dl.DownloadVideo(nil, "1080p", "/tmp/test.mp4", nil)
	if err == nil {
		t.Fatal("expected error for nil item")
	}
}

func TestDownloadVideoEmptyDest(t *testing.T) {
	dl := NewDownloader()
	item := &DouyinItem{Streams: []Stream{{QualityKey: "720p", URL: "http://example.com"}}}
	err := dl.DownloadVideo(item, "720p", "", nil)
	if err == nil {
		t.Fatal("expected error for empty dest")
	}
}

func TestDownloadAlbumNilItem(t *testing.T) {
	dl := NewDownloader()
	err := dl.DownloadAlbum(nil, "/tmp/album.zip", nil)
	if err == nil {
		t.Fatal("expected error for nil item")
	}
}

func TestDownloadAlbumEmptyDest(t *testing.T) {
	dl := NewDownloader()
	item := &DouyinItem{Images: []Image{{URL: "http://example.com/img.jpg"}}}
	err := dl.DownloadAlbum(item, "", nil)
	if err == nil {
		t.Fatal("expected error for empty dest")
	}
}

func TestOriginFromRefererEmpty(t *testing.T) {
	origin := originFromReferer("")
	if origin != "https://www.douyin.com" {
		t.Fatalf("expected default origin, got %s", origin)
	}
}

func TestOriginFromRefererInvalid(t *testing.T) {
	origin := originFromReferer("not-a-url")
	if origin != "not-a-url" {
		t.Fatalf("expected passthrough for invalid url, got %s", origin)
	}
}

func TestSelectStreamNilItem(t *testing.T) {
	if s := selectStream(nil, "1080p"); s != nil {
		t.Fatal("expected nil for nil item")
	}
}

func TestDouyinFileBaseEmpty(t *testing.T) {
	item := &DouyinItem{}
	base := douyinFileBase(item)
	if base != "douyin" {
		t.Fatalf("expected 'douyin', got %s", base)
	}
}

func TestSanitizeFileComponent(t *testing.T) {
	result := utils.SanitizeFileName("test:file?name", 80)
	if strings.ContainsAny(result, ":?") {
		t.Fatalf("expected sanitized name, got %s", result)
	}
}

func TestSanitizeFileComponentEmpty(t *testing.T) {
	result := utils.SanitizeFileName("", 80)
	if result != "" {
		t.Fatalf("expected empty for empty, got %s", result)
	}
}

func TestSanitizeFileComponentLong(t *testing.T) {
	long := strings.Repeat("a", 100)
	result := utils.SanitizeFileName(long, 80)
	if len(result) > 80 {
		t.Fatalf("expected truncated to 80, got %d", len(result))
	}
}

func TestFilterNonEmpty(t *testing.T) {
	result := utils.FilterNonEmpty([]string{"", "a", "  ", "b"})
	if len(result) != 2 || result[0] != "a" || result[1] != "b" {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestGetHTTPClientNil(t *testing.T) {
	dl := &Downloader{}
	client := dl.getHTTPClient()
	if client == nil {
		t.Fatal("expected non-nil client")
	}
}

func TestApplyHeadersDefaults(t *testing.T) {
	dl := &Downloader{}
	req, _ := http.NewRequest("GET", "http://example.com", nil)
	dl.applyHeaders(req)
	if req.Header.Get("User-Agent") != defaultUserAgent {
		t.Fatal("expected default UA")
	}
	if req.Header.Get("Referer") != defaultReferer {
		t.Fatal("expected default referer")
	}
}

func TestImageFileNameWithExt(t *testing.T) {
	name := imageFileName(2, "http://example.com/photo.png")
	if !strings.Contains(name, ".png") {
		t.Fatalf("expected .png extension, got %s", name)
	}
	if !strings.HasPrefix(name, "3_") {
		t.Fatalf("expected prefix '3_', got %s", name)
	}
}

func TestAdapterRunTaskAlbum(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("image-data"))
	}))
	defer ts.Close()

	item := &DouyinItem{
		Type:   "album",
		Images: []Image{{URL: ts.URL + "/img.jpg"}},
	}

	dl := NewDownloader()
	dl.httpClient = ts.Client()
	dl.fetcher = fetch.New(ts.Client())

	destDir := t.TempDir()
	platformData, err := MarshalTaskData(item, "", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	finalPath := filepath.Join(destDir, "album.zip")
	execution := &testExecutionContext{fetcher: fetch.New(ts.Client()), finalPath: finalPath}
	err = NewAdapter(dl).RunTask(context.Background(), downloadtask.TaskSnapshot{
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		ID:                  "douyin-album-test",
		OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: finalPath},
		PlatformData:        platformData,
	}, execution)
	if err != nil {
		t.Fatalf("adapter run error: %v", err)
	}
	if !strings.HasSuffix(execution.completedPath, ".zip") {
		t.Fatalf("expected .zip extension, got %s", execution.completedPath)
	}
	execution.progressMu.Lock()
	updates := append([]downloadtask.TaskProgressUpdate(nil), execution.progressUpdates...)
	execution.progressMu.Unlock()
	var sawExplicitPercent, sawByteOnlyUpdate bool
	for _, update := range updates {
		if update.StagePercent != nil {
			sawExplicitPercent = true
		}
		if (update.BytesLoaded > 0 || update.BytesTotal > 0) && update.StagePercent == nil {
			sawByteOnlyUpdate = true
		}
	}
	if !sawExplicitPercent || !sawByteOnlyUpdate {
		t.Fatalf("album progress must distinguish percent and byte-only updates: %+v", updates)
	}
}

func TestAdapterRunTaskWithFilePath(t *testing.T) {
	data := []byte("hello")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		_, _ = w.Write(data)
	}))
	defer ts.Close()

	item := &DouyinItem{
		Type:    "video",
		Streams: []Stream{{QualityKey: "720p", URL: ts.URL}},
	}

	dl := NewDownloader()
	dl.httpClient = ts.Client()
	dl.fetcher = fetch.New(ts.Client())

	destDir := t.TempDir()
	customPath := filepath.Join(destDir, "custom_video.mp4")
	platformData, err := MarshalTaskData(item, "720p", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	execution := &testExecutionContext{fetcher: fetch.New(ts.Client()), finalPath: customPath}
	err = NewAdapter(dl).RunTask(context.Background(), downloadtask.TaskSnapshot{
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		ID:                  "douyin-filepath-test",
		OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: customPath},
		PlatformData:        platformData,
	}, execution)
	if err != nil {
		t.Fatalf("adapter run error: %v", err)
	}
	if execution.completedPath != customPath {
		t.Fatalf("expected custom path with .mp4, got %s", execution.completedPath)
	}
}

func TestDownloadVideoTooManyRequests(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer ts.Close()

	item := &DouyinItem{
		Type:    "video",
		Streams: []Stream{{QualityKey: "any", URL: ts.URL}},
	}

	dl := NewDownloader()
	dl.httpClient = ts.Client()
	dl.fetcher = fetch.New(ts.Client())

	err := dl.DownloadVideo(item, "any", filepath.Join(t.TempDir(), "video.mp4"), nil)
	if err == nil {
		t.Fatal("expected rate limit error")
	}
}

func TestDownloadVideoUnexpectedStatus(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer ts.Close()

	item := &DouyinItem{
		Type:    "video",
		Streams: []Stream{{QualityKey: "any", URL: ts.URL}},
	}

	dl := NewDownloader()
	dl.httpClient = ts.Client()
	dl.fetcher = fetch.New(ts.Client())

	err := dl.DownloadVideo(item, "any", filepath.Join(t.TempDir(), "video.mp4"), nil)
	if err == nil {
		t.Fatal("expected error for 500 status")
	}
}

// ==================== DownloadAlbumPartial Tests ====================

func TestDownloadAlbumPartial_Success(t *testing.T) {
	runPartialVariants(t, func(t *testing.T, withCtx bool) {
		indices := []int{0, 2, 4}

		bodies := map[string]string{
			"/img1.jpg": "one",
			"/img2.jpg": "two",
			"/img3.jpg": "three",
			"/img4.jpg": "four",
			"/img5.jpg": "five",
		}

		ts, state := newAlbumImageServer(t, bodies)
		defer ts.Close()

		item := &DouyinItem{
			Type: "album",
			Images: []Image{
				{URL: ts.URL + "/img1.jpg"},
				{URL: ts.URL + "/img2.jpg"},
				{URL: ts.URL + "/img3.jpg"},
				{URL: ts.URL + "/img4.jpg"},
				{URL: ts.URL + "/img5.jpg"},
			},
		}

		dl := NewDownloader()
		dl.httpClient = ts.Client()
		dl.fetcher = fetch.New(ts.Client())

		dest := filepath.Join(t.TempDir(), "album_partial.zip")
		var progress []float64
		err := downloadAlbumPartialVariant(dl, item, indices, dest, func(p float64) {
			progress = append(progress, p)
		}, withCtx)
		if err != nil {
			t.Fatalf("download error: %v", err)
		}

		if len(progress) == 0 || progress[len(progress)-1] < 99 {
			t.Fatalf("progress not completed: %v", progress)
		}

		zipFiles := readZipFiles(t, dest)
		if len(zipFiles) != 3 {
			t.Fatalf("expected 3 zip entries, got %d", len(zipFiles))
		}

		var names []string
		for name := range zipFiles {
			names = append(names, name)
		}
		sort.Strings(names)

		expectedNames := []string{
			imageFileName(0, item.Images[0].URL),
			imageFileName(2, item.Images[2].URL),
			imageFileName(4, item.Images[4].URL),
		}
		sort.Strings(expectedNames)

		if !equalStrings(names, expectedNames) {
			t.Fatalf("unexpected zip names: %v", names)
		}

		state.mu.Lock()
		defer state.mu.Unlock()

		if len(state.badReferers) > 0 {
			t.Fatalf("unexpected referer(s): %v", state.badReferers)
		}
		if state.hits["/img1.jpg"] != 1 || state.hits["/img3.jpg"] != 1 || state.hits["/img5.jpg"] != 1 {
			t.Fatalf("unexpected hit counts: %v", state.hits)
		}
		if state.hits["/img2.jpg"] != 0 || state.hits["/img4.jpg"] != 0 {
			t.Fatalf("unexpected extra downloads: %v", state.hits)
		}
	})
}

func TestDownloadAlbumPartial_EmptyIndices(t *testing.T) {
	runPartialVariants(t, func(t *testing.T, withCtx bool) {
		bodies := map[string]string{"/img1.jpg": "one"}
		ts, state := newAlbumImageServer(t, bodies)
		defer ts.Close()

		item := &DouyinItem{
			Type:   "album",
			Images: []Image{{URL: ts.URL + "/img1.jpg"}},
		}

		dl := NewDownloader()
		dl.httpClient = ts.Client()
		dl.fetcher = fetch.New(ts.Client())

		dest := filepath.Join(t.TempDir(), "album_partial.zip")
		err := downloadAlbumPartialVariant(dl, item, []int{}, dest, nil, withCtx)
		if err == nil || !strings.Contains(err.Error(), "empty indices") {
			t.Fatalf("expected empty indices error, got %v", err)
		}

		state.mu.Lock()
		defer state.mu.Unlock()
		if len(state.hits) != 0 {
			t.Fatalf("expected no http calls, got %v", state.hits)
		}
	})
}

func TestDownloadAlbumPartial_IndexOutOfRange(t *testing.T) {
	runPartialVariants(t, func(t *testing.T, withCtx bool) {
		bodies := map[string]string{
			"/img1.jpg": "one",
			"/img2.jpg": "two",
		}
		ts, state := newAlbumImageServer(t, bodies)
		defer ts.Close()

		item := &DouyinItem{
			Type: "album",
			Images: []Image{
				{URL: ts.URL + "/img1.jpg"},
				{URL: ts.URL + "/img2.jpg"},
			},
		}

		dl := NewDownloader()
		dl.httpClient = ts.Client()
		dl.fetcher = fetch.New(ts.Client())

		dest := filepath.Join(t.TempDir(), "album_partial.zip")
		err := downloadAlbumPartialVariant(dl, item, []int{2}, dest, nil, withCtx)
		if err == nil || !strings.Contains(err.Error(), "index out of range") {
			t.Fatalf("expected out of range error, got %v", err)
		}

		state.mu.Lock()
		defer state.mu.Unlock()
		if len(state.hits) != 0 {
			t.Fatalf("expected no http calls, got %v", state.hits)
		}
	})
}

func TestDownloadAlbumPartial_SingleImage(t *testing.T) {
	runPartialVariants(t, func(t *testing.T, withCtx bool) {
		bodies := map[string]string{
			"/img1.jpg": "one",
			"/img2.jpg": "two",
			"/img3.jpg": "three",
		}
		ts, state := newAlbumImageServer(t, bodies)
		defer ts.Close()

		item := &DouyinItem{
			Type: "album",
			Images: []Image{
				{URL: ts.URL + "/img1.jpg"},
				{URL: ts.URL + "/img2.jpg"},
				{URL: ts.URL + "/img3.jpg"},
			},
		}

		dl := NewDownloader()
		dl.httpClient = ts.Client()
		dl.fetcher = fetch.New(ts.Client())

		dest := filepath.Join(t.TempDir(), "album_partial.zip")
		err := downloadAlbumPartialVariant(dl, item, []int{0}, dest, nil, withCtx)
		if err != nil {
			t.Fatalf("download error: %v", err)
		}

		zipFiles := readZipFiles(t, dest)
		if len(zipFiles) != 1 {
			t.Fatalf("expected 1 zip entry, got %d", len(zipFiles))
		}
		name := imageFileName(0, item.Images[0].URL)
		if !bytes.Equal(zipFiles[name], []byte(bodies["/img1.jpg"])) {
			t.Fatalf("unexpected content for %s", name)
		}

		state.mu.Lock()
		defer state.mu.Unlock()
		if state.hits["/img1.jpg"] != 1 || state.hits["/img2.jpg"] != 0 || state.hits["/img3.jpg"] != 0 {
			t.Fatalf("unexpected hit counts: %v", state.hits)
		}
	})
}

func TestDownloadAlbumPartial_NilItem(t *testing.T) {
	runPartialVariants(t, func(t *testing.T, withCtx bool) {
		dl := NewDownloader()
		dest := filepath.Join(t.TempDir(), "album_partial.zip")

		err := downloadAlbumPartialVariant(dl, nil, []int{0}, dest, nil, withCtx)
		if err == nil {
			t.Fatal("expected error for nil item")
		}
	})
}

func TestDownloadAlbumPartial_DuplicateIndices(t *testing.T) {
	runPartialVariants(t, func(t *testing.T, withCtx bool) {
		bodies := map[string]string{
			"/img1.jpg": "one",
			"/img2.jpg": "two",
			"/img3.jpg": "three",
		}
		ts, state := newAlbumImageServer(t, bodies)
		defer ts.Close()

		item := &DouyinItem{
			Type: "album",
			Images: []Image{
				{URL: ts.URL + "/img1.jpg"},
				{URL: ts.URL + "/img2.jpg"},
				{URL: ts.URL + "/img3.jpg"},
			},
		}

		dl := NewDownloader()
		dl.httpClient = ts.Client()
		dl.fetcher = fetch.New(ts.Client())

		dest := filepath.Join(t.TempDir(), "album_partial.zip")
		err := downloadAlbumPartialVariant(dl, item, []int{0, 0, 1}, dest, nil, withCtx)
		if err != nil {
			t.Fatalf("download error: %v", err)
		}

		zipFiles := readZipFiles(t, dest)
		if len(zipFiles) != 2 {
			t.Fatalf("expected 2 zip entries, got %d", len(zipFiles))
		}

		expectedNames := []string{
			imageFileName(0, item.Images[0].URL),
			imageFileName(1, item.Images[1].URL),
		}
		sort.Strings(expectedNames)

		var names []string
		for name := range zipFiles {
			names = append(names, name)
		}
		sort.Strings(names)

		if !equalStrings(names, expectedNames) {
			t.Fatalf("unexpected zip names: %v", names)
		}

		state.mu.Lock()
		defer state.mu.Unlock()
		if state.hits["/img1.jpg"] != 1 || state.hits["/img2.jpg"] != 1 || state.hits["/img3.jpg"] != 0 {
			t.Fatalf("unexpected hit counts: %v", state.hits)
		}
	})
}

type albumServerState struct {
	mu          sync.Mutex
	hits        map[string]int
	badReferers []string
}

func runPartialVariants(t *testing.T, fn func(t *testing.T, withCtx bool)) {
	t.Helper()

	t.Run("DownloadAlbumPartial", func(t *testing.T) {
		fn(t, false)
	})
	t.Run("DownloadAlbumPartialWithContext", func(t *testing.T) {
		fn(t, true)
	})
}

func downloadAlbumPartialVariant(dl *Downloader, item *DouyinItem, indices []int, dest string, progressFn func(float64), withCtx bool) error {
	if withCtx {
		return dl.DownloadAlbumPartialWithContext(context.Background(), item, indices, dest, progressFn)
	}
	return dl.DownloadAlbumPartial(item, indices, dest, progressFn)
}

func newAlbumImageServer(t *testing.T, bodies map[string]string) (*httptest.Server, *albumServerState) {
	t.Helper()

	state := &albumServerState{
		hits: make(map[string]int),
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		state.hits[r.URL.Path]++
		if got := r.Header.Get("Referer"); got != defaultReferer {
			state.badReferers = append(state.badReferers, got)
		}
		state.mu.Unlock()

		body, ok := bodies[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))
	}))

	return ts, state
}

func readZipFiles(t *testing.T, zipPath string) map[string][]byte {
	t.Helper()

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer zr.Close()

	out := make(map[string][]byte, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", f.Name, err)
		}
		data, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr != nil {
			t.Fatalf("read zip entry %s: %v", f.Name, readErr)
		}
		out[f.Name] = data
	}
	return out
}

func TestDownloadAlbumPartial_EmptyDestPath(t *testing.T) {
	dl := NewDownloader()
	item := &DouyinItem{
		Type:   "album",
		Images: []Image{{URL: "http://example.com/img.jpg"}},
	}
	err := dl.DownloadAlbumPartial(item, []int{0}, "", nil)
	if err == nil || !strings.Contains(err.Error(), "empty dest path") {
		t.Fatalf("expected empty dest path error, got %v", err)
	}
}

func TestDownloadAlbumPartial_NoImages(t *testing.T) {
	dl := NewDownloader()
	item := &DouyinItem{Type: "album", Images: []Image{}}
	err := dl.DownloadAlbumPartial(item, []int{0}, "/tmp/test.zip", nil)
	if !errors.Is(err, ErrNoImages) {
		t.Fatalf("expected ErrNoImages, got %v", err)
	}
}

func TestDownloadAlbumPartial_NegativeIndex(t *testing.T) {
	dl := NewDownloader()
	item := &DouyinItem{
		Type:   "album",
		Images: []Image{{URL: "http://example.com/img.jpg"}},
	}
	err := dl.DownloadAlbumPartial(item, []int{-1}, "/tmp/test.zip", nil)
	if err == nil || !strings.Contains(err.Error(), "index out of range") {
		t.Fatalf("expected index out of range error, got %v", err)
	}
}

func TestEffectiveHeadersCustom(t *testing.T) {
	dl := &Downloader{
		userAgent: "CustomUA",
		referer:   "https://custom.com/",
	}
	headers := dl.effectiveHeaders()
	if headers["User-Agent"] != "CustomUA" {
		t.Fatalf("expected custom UA, got %s", headers["User-Agent"])
	}
	if headers["Referer"] != "https://custom.com/" {
		t.Fatalf("expected custom referer, got %s", headers["Referer"])
	}
}

func TestDownloadAlbumRecoversFromCorruptedStateJSON(t *testing.T) {
	bodies := map[string]string{
		"/img1.jpg": "image-one-data",
		"/img2.jpg": "image-two-data",
	}
	ts, _ := newAlbumImageServer(t, bodies)
	defer ts.Close()

	item := &DouyinItem{
		Type: "album",
		Images: []Image{
			{URL: ts.URL + "/img1.jpg"},
			{URL: ts.URL + "/img2.jpg"},
		},
	}

	dest := filepath.Join(t.TempDir(), "corrupt_recover.zip")
	tempDir := utils.AlbumTempDir(dest)
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		t.Fatalf("mkdir tempDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tempDir, "state.json"), []byte("{not valid json"), 0o600); err != nil {
		t.Fatalf("write corrupt state: %v", err)
	}

	dl := NewDownloader()
	dl.httpClient = ts.Client()
	dl.fetcher = fetch.New(ts.Client())

	if err := dl.DownloadAlbum(item, dest, nil); err != nil {
		t.Fatalf("expected album download to recover from corrupted state.json, got %v", err)
	}

	zipFiles := readZipFiles(t, dest)
	if len(zipFiles) != 2 {
		t.Fatalf("expected 2 entries in zip, got %d", len(zipFiles))
	}
}
