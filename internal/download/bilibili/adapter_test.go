package bilibili

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"EasyDownload/internal/download/fetch"
	downloadtask "EasyDownload/internal/download/task"

	"github.com/stretchr/testify/require"
)

type bilibiliTestExecution struct {
	fetcher    fetch.Fetcher
	final      string
	onProgress func(downloadtask.TaskProgressUpdate)
}

func (e *bilibiliTestExecution) Fetcher() fetch.Fetcher                  { return e.fetcher }
func (*bilibiliTestExecution) FFmpeg() downloadtask.FFmpegLocator        { return nil }
func (*bilibiliTestExecution) Credentials() downloadtask.CredentialStore { return nil }
func (e *bilibiliTestExecution) UpdateTaskProgress(update downloadtask.TaskProgressUpdate) error {
	if e.onProgress != nil {
		e.onProgress(update)
	}
	return nil
}
func (*bilibiliTestExecution) RecordArtifact(downloadtask.TaskArtifact) error { return nil }
func (*bilibiliTestExecution) RecordPostPublishCleanupFailure(downloadtask.TaskArtifact) error {
	return nil
}
func (*bilibiliTestExecution) RecordCheckpoint(downloadtask.PlatformCheckpointEnvelope) error {
	return nil
}
func (e *bilibiliTestExecution) PublishFinal(_ context.Context, temporaryPath string, draft downloadtask.TaskArtifactDraft) (downloadtask.TaskArtifact, error) {
	if err := os.Rename(temporaryPath, e.final); err != nil {
		return downloadtask.TaskArtifact{}, err
	}
	return downloadtask.TaskArtifact{Kind: downloadtask.TaskArtifactFinal, Path: e.final, Size: draft.Size, Primary: true}, nil
}

func TestBilibiliAdapterUsesInjectedFetcherHeadersAndPublishesTemporary(t *testing.T) {
	payload := []byte("bilibili video")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/fresh.m4s", r.URL.Path, "persisted media URLs must not be reused")
		require.Equal(t, "https://www.bilibili.com/", r.Header.Get("Referer"))
		require.Empty(t, r.Header.Get("Cookie"), "session cookies must never be sent to media CDN requests")
		w.Header().Set("Content-Length", "14")
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	apiCalls := 0
	downloader := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		apiCalls++
		require.Equal(t, "/x/player/playurl", req.URL.Path)
		require.Equal(t, "BV1refresh", req.URL.Query().Get("bvid"))
		require.Equal(t, "42", req.URL.Query().Get("cid"))
		body := fmt.Sprintf(`{"code":0,"data":{"quality":80,"accept_quality":[80],"accept_description":["1080P"],"dash":{"video":[{"id":80,"baseUrl":%q,"bandwidth":1000,"codecid":7,"mimeType":"video/mp4"}]}}}`, server.URL+"/fresh.m4s")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}))
	downloader.SetSessData("session-token")
	video := &BilibiliVideo{
		BV:    "BV1refresh",
		Title: "test",
		Parts: []BilibiliPart{{CID: 42, Duration: 10}},
		Streams: []BilibiliStream{{
			Quality:  80,
			VideoURL: server.URL + "/stale.m4s",
		}},
	}
	platformData, err := MarshalTaskData(video, 80, -1)
	require.NoError(t, err)
	dir := t.TempDir()
	finalPath := filepath.Join(dir, "video.mp4")
	execution := &bilibiliTestExecution{fetcher: fetch.New(server.Client()), final: finalPath}
	task := downloadtask.TaskSnapshot{
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		ID:                  "bilibili-adapter-test",
		OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: finalPath},
		PlatformData:        platformData,
	}

	require.NoError(t, NewAdapter(downloader).RunTask(context.Background(), task, execution))
	require.Equal(t, 1, apiCalls, "ordinary task execution must refresh the playurl")
	require.Equal(t, payload, mustReadBilibiliFile(t, finalPath))
	temporaryPath := bilibiliTaskTemporaryPath(task.ID, finalPath)
	require.NoFileExists(t, temporaryPath)
	require.NoFileExists(t, temporaryPath+".resume.json")
}

func TestBilibiliPartResolutionHonorsTaskCancellation(t *testing.T) {
	requestStarted := make(chan struct{})
	doer := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		close(requestStarted)
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	downloader := NewBilibiliDownloader(doer)
	video := &BilibiliVideo{
		Title: "parted",
		BV:    "BV1cancel",
		Parts: []BilibiliPart{{CID: 42, Duration: 10}},
	}
	platformData, err := MarshalTaskData(video, 80, 0)
	require.NoError(t, err)
	dir := t.TempDir()
	finalPath := filepath.Join(dir, "video.mp4")
	task := downloadtask.TaskSnapshot{
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		ID:                  "bilibili-context-test",
		OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: finalPath},
		PlatformData:        platformData,
	}

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- NewAdapter(downloader).RunTask(ctx, task, &bilibiliTestExecution{final: finalPath})
	}()
	<-requestStarted
	cancel()

	require.ErrorIs(t, <-errCh, context.Canceled)
}

func TestBilibiliForbiddenWithoutSessionReturnsStructuredAuthError(t *testing.T) {
	err := bilibiliExecutionError(NewBilibiliDownloader(), &fetch.Error{
		Kind:       fetch.ErrorStatusCode,
		StatusCode: http.StatusForbidden,
	})
	var taskErr *downloadtask.TaskError
	require.ErrorAs(t, err, &taskErr)
	require.Equal(t, "bilibili.auth_required", taskErr.Code)
	require.Equal(t, downloadtask.TaskErrorCategoryPlatform, taskErr.Category)
	require.Equal(t, "login_bilibili", taskErr.UserAction)
}

func TestBilibiliStreamResolutionClassifiesAuthAndRiskControl(t *testing.T) {
	tests := []struct {
		name string
		err  error
		code string
	}{
		{name: "HTTP rate limit", err: &bilibiliAPIError{StatusCode: http.StatusTooManyRequests}, code: "bilibili.risk_control"},
		{name: "HTTP precondition failed", err: &bilibiliAPIError{StatusCode: http.StatusPreconditionFailed}, code: "bilibili.risk_control"},
		{name: "business risk control -412", err: &bilibiliAPIError{Code: -412, Message: "request was banned"}, code: "bilibili.risk_control"},
		{name: "business risk control -352", err: &bilibiliAPIError{Code: -352, Message: "risk control"}, code: "bilibili.risk_control"},
		{name: "not logged in", err: &bilibiliAPIError{Code: -101, Message: "account not logged in"}, code: "bilibili.auth_required"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := bilibiliStreamResolutionError(NewBilibiliDownloader(), 0, test.err)
			var taskErr *downloadtask.TaskError
			require.ErrorAs(t, err, &taskErr)
			require.Equal(t, test.code, taskErr.Code)
			require.False(t, taskErr.Retryable)
		})
	}
}

func mustReadBilibiliFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

type stubFFmpegMerger struct{}

func (stubFFmpegMerger) GetPath() string   { return "stub-ffmpeg" }
func (stubFFmpegMerger) IsAvailable() bool { return true }
func (stubFFmpegMerger) Merge(videoPath, audioPath, outputPath string) error {
	v, err := os.ReadFile(videoPath)
	if err != nil {
		return err
	}
	a, err := os.ReadFile(audioPath)
	if err != nil {
		return err
	}
	return os.WriteFile(outputPath, append(v, a...), 0o644)
}

func TestBilibiliAdapterDASHPauseAndResumeReusesMultipartChunksAcrossRefreshedPlayURL(t *testing.T) {
	videoPayload := bytes.Repeat([]byte("VIDEODATA0123456"), 1536) // 24 KiB = 6 x 4 KiB parts
	audioPayload := bytes.Repeat([]byte("AUDIODAT"), 512)          // 4 KiB (below multipart threshold)

	var phase atomic.Int32
	phase.Store(1)

	part0Done := make(chan struct{})
	var part0Once sync.Once
	var run2Mu sync.Mutex
	var run2VideoRanges []string

	cdnServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get("Cookie"))
		var payload []byte
		var etag string
		switch r.URL.Path {
		case "/upgcxcode/75/67/44074336775/44074336775-1-30080.m4s":
			payload = videoPayload
			etag = `"bili-video-etag"`
		case "/upgcxcode/75/67/44074336775/44074336775-1-30280.m4s":
			payload = audioPayload
			etag = `"bili-audio-etag"`
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Accept-Ranges", "bytes")
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			w.WriteHeader(http.StatusOK)
			return
		}
		rangeHeader := r.Header.Get("Range")
		if rangeHeader == "" {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
			return
		}
		var start, end int64
		if _, err := fmt.Sscanf(rangeHeader, "bytes=%d-%d", &start, &end); err != nil {
			http.Error(w, "bad range", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", fmt.Sprintf("%d", end-start+1))
		w.WriteHeader(http.StatusPartialContent)

		if start == 0 && end == 0 {
			_, _ = w.Write(payload[:1])
			return
		}
		if phase.Load() == 1 && payload[0] == videoPayload[0] {
			if start == 0 {
				_, _ = w.Write(payload[start : end+1])
				w.(http.Flusher).Flush()
				part0Once.Do(func() { close(part0Done) })
				return
			}
			// Hold remaining video chunks open until pause cancels Run 1.
			<-r.Context().Done()
			return
		}
		if payload[0] == videoPayload[0] {
			require.Equal(t, etag, r.Header.Get("If-Range"))
			run2Mu.Lock()
			run2VideoRanges = append(run2VideoRanges, rangeHeader)
			run2Mu.Unlock()
		}
		_, _ = w.Write(payload[start : end+1])
	}))
	defer cdnServer.Close()

	var apiCalls atomic.Int32
	downloader := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		callNum := apiCalls.Add(1)
		videoURL := fmt.Sprintf("%s/upgcxcode/75/67/44074336775/44074336775-1-30080.m4s?deadline=%d&sign=sig-%d", cdnServer.URL, 1000+callNum, callNum)
		audioURL := fmt.Sprintf("%s/upgcxcode/75/67/44074336775/44074336775-1-30280.m4s?deadline=%d&sign=sig-%d", cdnServer.URL, 1000+callNum, callNum)
		body := fmt.Sprintf(`{"code":0,"data":{"quality":80,"accept_quality":[80],"accept_description":["1080P"],"dash":{"video":[{"id":80,"baseUrl":%q,"bandwidth":1000,"codecid":7,"mimeType":"video/mp4"}],"audio":[{"id":30280,"baseUrl":%q,"bandwidth":192000,"codecid":0,"mimeType":"audio/mp4"}]}}}`, videoURL, audioURL)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}))
	downloader.SetFFmpegManager(stubFFmpegMerger{})
	downloader.multipartPartSize = 4096
	downloader.multipartThreshold = 8192

	video := &BilibiliVideo{
		BV:    "BV1resumeTest",
		Title: "resume-dash",
		Parts: []BilibiliPart{{CID: 44074336775, Duration: 10}},
	}
	platformData, err := MarshalTaskData(video, 80, -1)
	require.NoError(t, err)

	dir := t.TempDir()
	finalPath := filepath.Join(dir, "resume-dash.mp4")
	task := downloadtask.TaskSnapshot{
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		ID:                  "bilibili-dash-resume-test",
		OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: finalPath},
		PlatformData:        platformData,
	}

	// Run 1: pause once part 0 (4 KiB) is committed on disk.
	var lastLoaded atomic.Int64
	var lastPercentBits atomic.Uint64
	ctx1, cancel1 := context.WithCancel(context.Background())
	exec1 := &bilibiliTestExecution{
		fetcher: fetch.New(cdnServer.Client()),
		final:   finalPath,
		onProgress: func(update downloadtask.TaskProgressUpdate) {
			if update.BytesLoaded > 0 {
				lastLoaded.Store(update.BytesLoaded)
			}
			if update.StagePercent != nil && *update.StagePercent > 0 {
				lastPercentBits.Store(uint64(*update.StagePercent * 100))
			}
		},
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- NewAdapter(downloader).RunTask(ctx1, task, exec1)
	}()

	<-part0Done
	tempBase := strings.TrimSuffix(bilibiliTaskTemporaryPath(task.ID, finalPath), ".mp4")
	videoPartsDir := tempBase + "_video.m4s.multipart"
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		info, statErr := os.Stat(filepath.Join(videoPartsDir, "part-000000"))
		if statErr == nil && info.Size() == 4096 {
			cancel1()
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel1()

	run1Err := <-errCh
	require.ErrorIs(t, run1Err, context.Canceled)
	require.DirExists(t, videoPartsDir)
	require.FileExists(t, tempBase+"_video.m4s.resume.json")

	// Run 2: resume with refreshed signed URLs and prior task progress snapshot.
	phase.Store(2)
	task.Progress = downloadtask.TaskProgressSummary{
		Percent:     float64(lastPercentBits.Load()) / 100,
		BytesLoaded: max(lastLoaded.Load(), int64(4096)),
		BytesTotal:  int64(len(videoPayload) + len(audioPayload)),
	}
	var run2ProgressMu sync.Mutex
	var run2Updates []downloadtask.TaskProgressUpdate
	exec2 := &bilibiliTestExecution{
		fetcher: fetch.New(cdnServer.Client()),
		final:   finalPath,
		onProgress: func(update downloadtask.TaskProgressUpdate) {
			run2ProgressMu.Lock()
			run2Updates = append(run2Updates, update)
			run2ProgressMu.Unlock()
		},
	}

	require.NoError(t, NewAdapter(downloader).RunTask(context.Background(), task, exec2))
	require.Equal(t, int32(2), apiCalls.Load(), "resume must refresh Bilibili playurl")
	require.NotContains(t, run2VideoRanges, "bytes=0-4095", "completed chunk 0 must be reused across refreshed signed URLs")
	require.Contains(t, run2VideoRanges, "bytes=4096-8191")
	require.Equal(t, append(append([]byte(nil), videoPayload...), audioPayload...), mustReadBilibiliFile(t, finalPath))
	require.NoDirExists(t, videoPartsDir)
	require.NoFileExists(t, tempBase+"_video.m4s")
	require.NoFileExists(t, tempBase+"_video.m4s.resume.json")
	require.NotEmpty(t, run2Updates)
	for _, update := range run2Updates {
		require.Greater(t, update.BytesLoaded, int64(0), "resumed task progress must not reset to 0 bytes")
	}
}

func TestBilibiliAdapterCleanupRemovesMultipartDirsOnCancelOnly(t *testing.T) {
	dir := t.TempDir()
	finalPath := filepath.Join(dir, "video.mp4")
	task := downloadtask.TaskSnapshot{
		ID:           "bilibili-cleanup-multipart",
		OutputPolicy: downloadtask.OutputPolicy{PlannedFinalPath: finalPath},
	}
	tempPath := bilibiliTaskTemporaryPath(task.ID, finalPath)
	basePath := strings.TrimSuffix(tempPath, ".mp4")
	videoPartsDir := basePath + "_video.m4s.multipart"
	audioPartsDir := basePath + "_audio.m4s.multipart"
	assembleTmp := basePath + "_video.m4s.assemble.tmp"
	require.NoError(t, os.MkdirAll(videoPartsDir, 0o700))
	require.NoError(t, os.MkdirAll(audioPartsDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(videoPartsDir, "part-000000"), []byte("chunk"), 0o600))
	require.NoError(t, os.WriteFile(assembleTmp, []byte("tmp"), 0o600))

	adapter := NewAdapter()
	require.NoError(t, adapter.CleanupTask(context.Background(), task, downloadtask.StopReasonPause))
	require.DirExists(t, videoPartsDir, "pause must preserve multipart chunks for resume")
	require.DirExists(t, audioPartsDir)
	require.FileExists(t, assembleTmp)

	require.NoError(t, adapter.CleanupTask(context.Background(), task, downloadtask.StopReasonCancel))
	require.NoDirExists(t, videoPartsDir, "cancel must remove multipart chunks")
	require.NoDirExists(t, audioPartsDir)
	require.NoFileExists(t, assembleTmp)
}
