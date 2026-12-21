package wechat

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"EasyDownload/internal/download/fetch"
	downloadtask "EasyDownload/internal/download/task"

	"github.com/stretchr/testify/require"
)

type preservingEncryptedFetcher struct {
	payload []byte
	calls   int
	dest    fetch.Destination
}

func (f *preservingEncryptedFetcher) Download(_ context.Context, _ fetch.FetchRequest, destination fetch.Destination, progress fetch.ProgressReporter) (fetch.FetchResult, error) {
	f.calls++
	f.dest = destination
	if f.calls == 1 {
		if err := os.WriteFile(destination.TemporaryPath, f.payload, 0o600); err != nil {
			return fetch.FetchResult{}, err
		}
		if err := os.WriteFile(destination.ResumeStatePath, []byte(`{"version":1}`), 0o600); err != nil {
			return fetch.FetchResult{}, err
		}
	} else {
		current, err := os.ReadFile(destination.TemporaryPath)
		if err != nil {
			return fetch.FetchResult{}, err
		}
		if !bytes.Equal(current, f.payload) {
			return fetch.FetchResult{}, os.ErrInvalid
		}
	}
	if progress != nil {
		progress(fetch.Progress{Downloaded: int64(len(f.payload)), Total: int64(len(f.payload)), Kind: fetch.ProgressUpdate})
	}
	digest := sha256.Sum256(f.payload)
	return fetch.FetchResult{
		TemporaryPath:   destination.TemporaryPath,
		ResumeStatePath: destination.ResumeStatePath,
		Downloaded:      int64(len(f.payload)),
		Total:           int64(len(f.payload)),
		SHA256:          hex.EncodeToString(digest[:]),
	}, nil
}

func (*preservingEncryptedFetcher) Probe(context.Context, fetch.ProbeRequest) (fetch.ProbeResult, error) {
	return fetch.ProbeResult{}, nil
}

type wechatTestExecution struct {
	fetcher   fetch.Fetcher
	final     string
	lastDraft downloadtask.TaskArtifactDraft
}

func (e *wechatTestExecution) Fetcher() fetch.Fetcher                  { return e.fetcher }
func (*wechatTestExecution) FFmpeg() downloadtask.FFmpegLocator        { return nil }
func (*wechatTestExecution) Credentials() downloadtask.CredentialStore { return nil }
func (*wechatTestExecution) UpdateTaskProgress(downloadtask.TaskProgressUpdate) error {
	return nil
}
func (*wechatTestExecution) RecordArtifact(downloadtask.TaskArtifact) error { return nil }
func (*wechatTestExecution) RecordPostPublishCleanupFailure(downloadtask.TaskArtifact) error {
	return nil
}
func (*wechatTestExecution) RecordCheckpoint(downloadtask.PlatformCheckpointEnvelope) error {
	return nil
}
func (e *wechatTestExecution) PublishFinal(_ context.Context, temporaryPath string, draft downloadtask.TaskArtifactDraft) (downloadtask.TaskArtifact, error) {
	e.lastDraft = draft
	if err := os.Rename(temporaryPath, e.final); err != nil {
		return downloadtask.TaskArtifact{}, err
	}
	return downloadtask.TaskArtifact{Kind: downloadtask.TaskArtifactFinal, Path: e.final, MediaType: draft.MediaType, Size: draft.Size, Primary: true}, nil
}

func TestWechatDecryptFailurePreservesTrustedEncryptedFetchForRetry(t *testing.T) {
	const correctKey = uint64(123456789)
	plain := testMP4Payload()
	encrypted := append([]byte(nil), plain...)
	DecryptData(encrypted, uint32(len(encrypted)), correctKey)

	dir := t.TempDir()
	finalPath := filepath.Join(dir, "video.mp4")
	fetcher := &preservingEncryptedFetcher{payload: encrypted}
	execution := &wechatTestExecution{fetcher: fetcher, final: finalPath}
	makeTask := func(key string) downloadtask.TaskSnapshot {
		platformData, err := MarshalPlatformData(
			"https://finder.video.qq.com/123/stodownload?encfilekey=key123&m=mmm",
			nil,
			key,
			"",
		)
		require.NoError(t, err)
		return downloadtask.TaskSnapshot{
			PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
			ID:                  "wechat-decrypt-retry",
			OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: finalPath},
			PlatformData:        platformData,
		}
	}

	err := NewAdapter().RunTask(context.Background(), makeTask("987654321"), execution)
	var taskErr *downloadtask.TaskError
	require.ErrorAs(t, err, &taskErr)
	require.Equal(t, "wechat.decrypt_failed", taskErr.Code)
	require.Equal(t, encrypted, mustReadWechatFile(t, fetcher.dest.TemporaryPath))
	require.FileExists(t, fetcher.dest.ResumeStatePath)
	require.NoFileExists(t, wechatDecryptTemporaryPath(fetcher.dest.TemporaryPath))

	// Simulate a process crash that left an incomplete derived file. The next
	// attempt must discard it and derive again from the unchanged fetch bytes.
	require.NoError(t, os.WriteFile(wechatDecryptTemporaryPath(fetcher.dest.TemporaryPath), []byte("crash residue"), 0o600))
	require.NoError(t, NewAdapter().RunTask(context.Background(), makeTask("123456789"), execution))
	require.Equal(t, plain, mustReadWechatFile(t, finalPath))
	require.Equal(t, 2, fetcher.calls)
	require.NoFileExists(t, fetcher.dest.TemporaryPath)
	require.NoFileExists(t, fetcher.dest.ResumeStatePath)
}

func testMP4Payload() []byte {
	payload := make([]byte, 32)
	binary.BigEndian.PutUint32(payload[0:4], 16)
	copy(payload[4:8], "ftyp")
	copy(payload[8:16], "isom0000")
	binary.BigEndian.PutUint32(payload[16:20], 16)
	copy(payload[20:24], "mdat")
	copy(payload[24:32], "payload!")
	return payload
}

func mustReadWechatFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

func TestWechatExecutionErrorMapsExpiredAndRiskControlStatus(t *testing.T) {
	expired := wechatExecutionError(&fetch.Error{
		Kind:       fetch.ErrorStatusCode,
		StatusCode: 403,
	})
	var taskErr *downloadtask.TaskError
	require.ErrorAs(t, expired, &taskErr)
	require.Equal(t, "wechat.resource_expired", taskErr.Code)
	require.False(t, taskErr.Retryable)

	rateLimited := wechatExecutionError(&fetch.Error{
		Kind:       fetch.ErrorStatusCode,
		StatusCode: 429,
	})
	require.ErrorAs(t, rateLimited, &taskErr)
	require.Equal(t, "wechat.risk_control", taskErr.Code)
	require.True(t, taskErr.Retryable)
}

func TestDecryptPrefixValidatesWithoutFileCopy(t *testing.T) {
	const key = uint64(123456789)
	plain := testMP4Payload()
	encrypted := append([]byte(nil), plain...)
	DecryptData(encrypted, uint32(len(encrypted)), key)

	encPath := filepath.Join(t.TempDir(), "enc.mp4")
	require.NoError(t, os.WriteFile(encPath, encrypted, 0o600))

	decryptor := NewVideoDecryptor()
	out, size, err := decryptor.DecryptPrefix(encPath, "123456789")
	require.NoError(t, err)
	require.Equal(t, int64(len(plain)), size)
	require.Equal(t, plain, out)

	_, _, err = decryptor.DecryptPrefix(encPath, "987654321")
	require.Error(t, err)
}

type mapURLFetcher struct {
	payloads map[string][]byte
}

func (f *mapURLFetcher) Download(_ context.Context, req fetch.FetchRequest, destination fetch.Destination, _ fetch.ProgressReporter) (fetch.FetchResult, error) {
	data, ok := f.payloads[req.URL]
	if !ok {
		return fetch.FetchResult{}, &fetch.Error{Kind: fetch.ErrorStatusCode, URL: req.URL, StatusCode: 404}
	}
	if err := os.MkdirAll(filepath.Dir(destination.TemporaryPath), 0o755); err != nil {
		return fetch.FetchResult{}, err
	}
	if err := os.WriteFile(destination.TemporaryPath, data, 0o600); err != nil {
		return fetch.FetchResult{}, err
	}
	sum := sha256.Sum256(data)
	return fetch.FetchResult{
		TemporaryPath:   destination.TemporaryPath,
		ResumeStatePath: destination.ResumeStatePath,
		Downloaded:      int64(len(data)),
		Total:           int64(len(data)),
		SHA256:          hex.EncodeToString(sum[:]),
	}, nil
}

func (*mapURLFetcher) Probe(context.Context, fetch.ProbeRequest) (fetch.ProbeResult, error) {
	return fetch.ProbeResult{}, nil
}

func TestWechatAdapter_UnencryptedDirectMP4ValidatesMagicBytes(t *testing.T) {
	directURL := "https://finder.video.qq.com/251/direct_yuanbao.mp4"

	// 1. Valid unencrypted MP4 succeeds without DecodeKey.
	dir := t.TempDir()
	finalMP4 := filepath.Join(dir, "ok.mp4")
	validExec := &wechatTestExecution{
		fetcher: &mapURLFetcher{payloads: map[string][]byte{directURL: testMP4Payload()}},
		final:   finalMP4,
	}
	platformData, err := MarshalPlatformData(directURL, nil, "", "")
	require.NoError(t, err)
	err = NewAdapter().RunTask(context.Background(), downloadtask.TaskSnapshot{
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		ID:                  "wechat-direct-mp4-ok",
		OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: finalMP4},
		PlatformData:        platformData,
	}, validExec)
	require.NoError(t, err)
	require.Equal(t, "video/mp4", validExec.lastDraft.MediaType)
	require.Equal(t, testMP4Payload(), mustReadWechatFile(t, finalMP4))

	// 2. Expired direct URL returning HTML fails with wechat.invalid_video_format.
	badFinal := filepath.Join(dir, "bad.mp4")
	badExec := &wechatTestExecution{
		fetcher: &mapURLFetcher{payloads: map[string][]byte{directURL: []byte("<html>403 Forbidden</html>")}},
		final:   badFinal,
	}
	err = NewAdapter().RunTask(context.Background(), downloadtask.TaskSnapshot{
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		ID:                  "wechat-direct-mp4-html",
		OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: badFinal},
		PlatformData:        platformData,
	}, badExec)
	var taskErr *downloadtask.TaskError
	require.ErrorAs(t, err, &taskErr)
	require.Equal(t, "wechat.invalid_video_format", taskErr.Code)
	require.NoFileExists(t, badFinal)
}

func TestWechatAdapter_SingleImageMultiImageAlbumAndAudio(t *testing.T) {
	jpegBytes := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, []byte("fake-jpeg-data")...)
	pngBytes := append([]byte("\x89PNG\r\n\x1a\n"), []byte("fake-png-data")...)
	m4aBytes := testMP4Payload()

	img1 := "https://shmmsns.qpic.cn/mmsns/img1"
	img2 := "https://shmmsns.qpic.cn/mmsns/img2"
	bgmURL := "https://finder.video.qq.com/bgm/song.m4a"
	fetcher := &mapURLFetcher{payloads: map[string][]byte{
		img1:   jpegBytes,
		img2:   pngBytes,
		bgmURL: m4aBytes,
	}}

	// Single image publishes with image/jpeg (NOT video/mp4) and skips ValidateVideoFormat.
	dir := t.TempDir()
	imgFinal := filepath.Join(dir, "photo.jpg")
	imgExec := &wechatTestExecution{fetcher: fetcher, final: imgFinal}
	imgData, err := MarshalMediaPlatformData(PlatformData{URL: img1, MediaKind: MediaKindImage})
	require.NoError(t, err)
	require.NoError(t, NewAdapter().RunTask(context.Background(), downloadtask.TaskSnapshot{
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		ID:                  "wechat-single-img",
		OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: imgFinal},
		PlatformData:        imgData,
	}, imgExec))
	require.Equal(t, "image/jpeg", imgExec.lastDraft.MediaType)
	require.Equal(t, jpegBytes, mustReadWechatFile(t, imgFinal))

	// Multi-image carousel packs into atomic zip with sniffed extensions.
	zipFinal := filepath.Join(dir, "carousel.zip")
	zipExec := &wechatTestExecution{fetcher: fetcher, final: zipFinal}
	albumData, err := MarshalMediaPlatformData(PlatformData{
		MediaKind: MediaKindImages,
		ImageURLs: []string{img1, img2},
	})
	require.NoError(t, err)
	require.NoError(t, NewAdapter().RunTask(context.Background(), downloadtask.TaskSnapshot{
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		ID:                  "wechat-album-zip",
		OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: zipFinal},
		PlatformData:        albumData,
	}, zipExec))
	require.Equal(t, "application/zip", zipExec.lastDraft.MediaType)
	zr, err := zip.OpenReader(zipFinal)
	require.NoError(t, err)
	defer zr.Close()
	require.Len(t, zr.File, 2)
	require.Equal(t, "01.jpg", zr.File[0].Name)
	require.Equal(t, "02.png", zr.File[1].Name)

	// BGM audio publishes with audio/mp4 (NOT video/mp4).
	bgmFinal := filepath.Join(dir, "bgm.m4a")
	bgmExec := &wechatTestExecution{fetcher: fetcher, final: bgmFinal}
	bgmData, err := MarshalMediaPlatformData(PlatformData{URL: bgmURL, MediaKind: MediaKindAudio})
	require.NoError(t, err)
	require.NoError(t, NewAdapter().RunTask(context.Background(), downloadtask.TaskSnapshot{
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		ID:                  "wechat-bgm-audio",
		OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: bgmFinal},
		PlatformData:        bgmData,
	}, bgmExec))
	require.Equal(t, "audio/mp4", bgmExec.lastDraft.MediaType)
	require.Equal(t, m4aBytes, mustReadWechatFile(t, bgmFinal))
}

type inspectingFetcher struct {
	lastDownloadReq fetch.FetchRequest
	downloadCalls   int
	probeResult     fetch.ProbeResult
	payload         []byte
}

func (f *inspectingFetcher) Download(_ context.Context, req fetch.FetchRequest, destination fetch.Destination, _ fetch.ProgressReporter) (fetch.FetchResult, error) {
	f.downloadCalls++
	f.lastDownloadReq = req
	if err := os.MkdirAll(filepath.Dir(destination.TemporaryPath), 0o755); err != nil {
		return fetch.FetchResult{}, err
	}
	if err := os.WriteFile(destination.TemporaryPath, f.payload, 0o600); err != nil {
		return fetch.FetchResult{}, err
	}
	sum := sha256.Sum256(f.payload)
	return fetch.FetchResult{
		TemporaryPath:   destination.TemporaryPath,
		ResumeStatePath: destination.ResumeStatePath,
		Downloaded:      int64(len(f.payload)),
		Total:           int64(len(f.payload)),
		SHA256:          hex.EncodeToString(sum[:]),
	}, nil
}

func (f *inspectingFetcher) Probe(context.Context, fetch.ProbeRequest) (fetch.ProbeResult, error) {
	return f.probeResult, nil
}

func TestWechatAdapter_PreservesDirectURLVerbatimAndHardensHeadersAndContentType(t *testing.T) {
	// Unencrypted Yuanbao direct MP4 URL with X-snsvideoflag & custom param order MUST NOT be mutated.
	rawDirectURL := "https://finder.video.qq.com/251/direct.mp4?z=1&X-snsvideoflag=xWT111&a=2"
	dir := t.TempDir()
	finalPath := filepath.Join(dir, "direct.mp4")
	fetcher := &inspectingFetcher{payload: testMP4Payload()}
	execCtx := &wechatTestExecution{fetcher: fetcher, final: finalPath}

	platformData, err := MarshalMediaPlatformData(PlatformData{
		URL:       rawDirectURL,
		MediaKind: MediaKindVideo,
	})
	require.NoError(t, err)
	require.NoError(t, NewAdapter().RunTask(context.Background(), downloadtask.TaskSnapshot{
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		ID:                  "wechat-direct-verbatim",
		OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: finalPath},
		PlatformData:        platformData,
	}, execCtx))
	require.Equal(t, rawDirectURL, fetcher.lastDownloadReq.URL, "unencrypted direct URL must remain verbatim")
	require.Equal(t, "identity", fetcher.lastDownloadReq.Headers["Accept-Encoding"])
	require.Equal(t, "*/*", fetcher.lastDownloadReq.Headers["Accept"])

	// Early Content-Type rejection aborts before downloading body.
	for _, badCT := range []string{
		"text/html; charset=utf-8",
		"application/json",
		"application/xml",
		"application/vnd.apple.mpegurl",
		"application/x-mpegURL",
	} {
		t.Run("reject_"+badCT, func(t *testing.T) {
			badFetcher := &inspectingFetcher{
				probeResult: fetch.ProbeResult{StatusCode: 200, ContentType: badCT},
				payload:     testMP4Payload(),
			}
			badFinal := filepath.Join(dir, "rejected.mp4")
			err := NewAdapter().RunTask(context.Background(), downloadtask.TaskSnapshot{
				PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
				ID:                  "wechat-reject-ct",
				OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: badFinal},
				PlatformData:        platformData,
			}, &wechatTestExecution{fetcher: badFetcher, final: badFinal})
			var taskErr *downloadtask.TaskError
			require.ErrorAs(t, err, &taskErr)
			require.Equal(t, "wechat.invalid_video_format", taskErr.Code)
			require.Equal(t, 0, badFetcher.downloadCalls, "download must not start when Content-Type is rejected")
		})
	}
}
