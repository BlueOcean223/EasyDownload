package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"EasyDownload/internal/download"
	"EasyDownload/internal/download/wechat"
	"github.com/stretchr/testify/require"
)

func TestDownloadWechatShareMediaVideoImagesAndBGM(t *testing.T) {
	manager := downloader.NewDownloadManager(t.TempDir(), 2)
	require.NoError(t, manager.RegisterPlatformAdapter(wechat.NewAdapter()))
	manager.SetExecutionCapabilities(blockingAppFetcher{}, nil, nil)
	manager.SetStatePath(filepath.Join(t.TempDir(), "downloads.json"))

	app := &App{downloadManager: manager}
	app.cacheWechatShareInfo(&wechat.WechatShareInfo{
		ShortID:  "abc123",
		Title:    "测试视频号动态",
		CoverURL: "https://cdn.example/cover.jpg",
		Videos: []wechat.WechatShareVideoOption{
			{ID: "h264", Label: "H.264 高清", Codec: "h264", URL: "https://finder.video.qq.com/251/20302/direct_h264.mp4"},
			{ID: "h265", Label: "H.265 高清", Codec: "h265", URL: "https://finder.video.qq.com/251/20302/direct_h265.mp4"},
		},
		Images: []wechat.WechatShareImage{
			{Index: 0, URL: "https://cdn.example/1.jpg"},
			{Index: 1, URL: "https://cdn.example/2.png"},
		},
		BGM: &wechat.WechatShareBGM{
			Title: "背景音乐",
			URL:   "https://cdn.example/bgm.m4a",
		},
	})

	// 1. Video option selection
	vTaskPub, err := app.DownloadWechatShareMedia(WechatShareDownloadRequest{
		ShortID:       "abc123",
		MediaKind:     "video",
		VideoOptionID: "h265",
	})
	require.NoError(t, err)
	vTask, err := manager.GetTask(vTaskPub.ID)
	require.NoError(t, err)
	var vData wechat.PlatformData
	require.NoError(t, json.Unmarshal(vTask.PlatformData, &vData))
	require.Equal(t, "https://finder.video.qq.com/251/20302/direct_h265.mp4", vData.URL)
	require.Equal(t, wechat.MediaKindVideo, vData.MediaKind)
	require.True(t, vData.ValidateMP4Magic)

	// 2. Single image selection -> preserves .png extension
	imgTaskPub, err := app.DownloadWechatShareMedia(WechatShareDownloadRequest{
		ShortID:      "abc123",
		MediaKind:    "images",
		ImageIndices: []int{1},
	})
	require.NoError(t, err)
	imgTask, err := manager.GetTask(imgTaskPub.ID)
	require.NoError(t, err)
	require.True(t, filepath.Ext(imgTask.OutputPolicy.PlannedFinalPath) == ".png")

	// 3. Multi-image carousel -> .zip
	zipTaskPub, err := app.DownloadWechatShareMedia(WechatShareDownloadRequest{
		ShortID:   "abc123",
		MediaKind: "images",
	})
	require.NoError(t, err)
	zipTask, err := manager.GetTask(zipTaskPub.ID)
	require.NoError(t, err)
	require.Equal(t, ".zip", filepath.Ext(zipTask.OutputPolicy.PlannedFinalPath))

	// 4. BGM audio -> .m4a
	bgmTaskPub, err := app.DownloadWechatShareMedia(WechatShareDownloadRequest{
		ShortID:   "abc123",
		MediaKind: "audio",
	})
	require.NoError(t, err)
	bgmTask, err := manager.GetTask(bgmTaskPub.ID)
	require.NoError(t, err)
	require.Equal(t, ".m4a", filepath.Ext(bgmTask.OutputPolicy.PlannedFinalPath))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.True(t, manager.Shutdown(ctx).Completed)
}

func TestDecryptWechatVideoFileWritesNonClobberingCopy(t *testing.T) {
	dir := t.TempDir()
	// Build a minimal valid MP4 (ftyp + moov) and XOR-encrypt it with key "123456".
	plain := make([]byte, 256)
	binary.BigEndian.PutUint32(plain[0:4], 24)
	copy(plain[4:8], "ftyp")
	copy(plain[8:12], "isom")
	binary.BigEndian.PutUint32(plain[24:28], uint32(len(plain)-24))
	copy(plain[28:32], "moov")
	binary.BigEndian.PutUint32(plain[32:36], uint32(len(plain)-32))
	copy(plain[36:40], "mvhd")

	key := "123456"
	encrypted := append([]byte(nil), plain...)
	wechat.DecryptData(encrypted, uint32(len(encrypted)), 123456)

	inputPath := filepath.Join(dir, "sample.mp4")
	require.NoError(t, os.WriteFile(inputPath, encrypted, 0o600))

	app := &App{}
	out1, err := app.DecryptWechatVideoFile(inputPath, key)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "sample_decrypted.mp4"), out1)

	got1, err := os.ReadFile(out1)
	require.NoError(t, err)
	require.Equal(t, plain, got1)

	// Original file must remain untouched.
	origAfter, err := os.ReadFile(inputPath)
	require.NoError(t, err)
	require.Equal(t, encrypted, origAfter)

	// Second call must not clobber the first decrypted output.
	out2, err := app.DecryptWechatVideoFile(inputPath, key)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "sample_decrypted (1).mp4"), out2)

	// Invalid key fails fast via DecryptPrefix without writing a new output file.
	_, err = app.DecryptWechatVideoFile(inputPath, "999999")
	require.Error(t, err)
	_, statErr := os.Stat(filepath.Join(dir, "sample_decrypted (2).mp4"))
	require.True(t, os.IsNotExist(statErr))
}

func TestSelectBestWechatFileFormatRanksByLevelOrderAndBitrate(t *testing.T) {
	specs := []wechat.VideoSpec{
		{FileFormat: "xWT112", Width: 1080, Height: 1920, LevelOrder: 200, VideoBitrate: 1500},
		{FileFormat: "xWT111", Width: 1080, Height: 1920, LevelOrder: 100, VideoBitrate: 3200},
	}
	require.Equal(t, "xWT111", selectBestWechatFileFormat(specs))
}
