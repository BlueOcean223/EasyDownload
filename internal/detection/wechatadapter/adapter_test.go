package wechatadapter

import (
	"context"
	"testing"
	"time"

	"EasyDownload/internal/detection"
	"EasyDownload/internal/download/wechat"

	"github.com/stretchr/testify/require"
)

func TestFromVideoInfoBuildsStablePrivateCandidates(t *testing.T) {
	observedAt := time.Date(2026, 7, 10, 8, 0, 0, 0, time.UTC)
	input := wechat.VideoInfo{
		ID: "content-1", URL: "https://finder.example/stodownload?token=one",
		Title: "Video", DecodeKey: "private-key", Width: 1920, Height: 1080,
		FileFormats: []string{"hd", "sd"},
		Specs:       []wechat.VideoSpec{{FileFormat: "hd", Width: 1280, Height: 720}},
	}

	first := FromVideoInfo(input, observedAt)
	require.Equal(t, detection.SourceWeChatProxy, first.Source)
	require.Len(t, first.Candidates, 3)
	require.True(t, first.Candidates[0].Default)
	require.Equal(t, "private-key", first.Candidates[2].DecodeKey)
	require.Equal(t, "https://channels.weixin.qq.com/", first.Candidates[1].Headers["Referer"])
	require.NotContains(t, first.ID, "content-1", "public detection ID must remain opaque")
	store := detection.NewMemoryStore(10)
	stored, err := store.Upsert(context.Background(), first)
	require.NoError(t, err)
	require.Len(t, stored.Snapshot.Videos[0].Candidates, 3,
		"explicit original/hd/sd renditions sharing a URL must remain selectable")

	input.URL = "https://finder.example/stodownload?token=two"
	second := FromVideoInfo(input, observedAt.Add(time.Minute))
	require.Equal(t, first.ID, second.ID, "platform content ID must survive signed URL rotation")
	require.Equal(t, first.Candidates[1].ID, second.Candidates[1].ID)

	withoutID := wechat.VideoInfo{URL: "https://finder.video.qq.com/7/stodownload?encfilekey=stable&m=media&token=one"}
	rotated := withoutID
	rotated.URL = "https://finder.video.qq.com/7/stodownload?encfilekey=stable&m=media&token=two"
	require.Equal(t,
		FromVideoInfo(withoutID, observedAt).ID,
		FromVideoInfo(rotated, observedAt).ID,
		"known WeChat volatile query parameters must not split one detection",
	)
}

func TestFromVideoInfoFormatsRichSpecLabelsAndImageMime(t *testing.T) {
	observedAt := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	videoInput := wechat.VideoInfo{
		ID:        "vid-rich",
		URL:       "https://finder.video.qq.com/251/stodownload?encfilekey=abc&m=1",
		Title:     "Rich Spec Video",
		MediaType: 4,
		Width:     1080,
		Height:    1920,
		FileSize:  10485760, // 10.0 MB
		Specs: []wechat.VideoSpec{
			{
				FileFormat: "xWT112",
				Width:      1280,
				Height:     720,
				LevelOrder: 200,
			},
			{
				FileFormat:   "xWT111",
				Width:        1080,
				Height:       1920,
				DurationMs:   60000,
				FileSize:     44354764, // ~42.3 MB
				VideoBitrate: 4200,     // 4.2 Mbps
				CodingFormat: "h265",
				LevelOrder:   100,
			},
			{
				FileFormat: "xWT111", // duplicate should be deduplicated
				Width:      1080,
				Height:     1920,
			},
			{
				FileFormat: "legacyFmt",
			},
		},
	}

	detected := FromVideoInfo(videoInput, observedAt)
	require.Len(t, detected.Candidates, 4)
	require.Equal(t, "video/mp4", detected.Candidates[0].MimeType)
	require.Equal(t, "原始画质 · 1080P · 10.0 MB", detected.Candidates[0].Label)
	require.Equal(t, "1080P · H.265 · 4.2 Mbps · 42.3 MB", detected.Candidates[1].Quality)
	require.Equal(t, int64(44354764), detected.Candidates[1].SizeBytes)
	require.Equal(t, "video/mp4", detected.Candidates[1].MimeType)
	require.Equal(t, "720P", detected.Candidates[2].Quality)
	require.Empty(t, detected.Candidates[3].Quality)

	store := detection.NewMemoryStore(10)
	change, err := store.Upsert(context.Background(), detected)
	require.NoError(t, err)
	cands := change.Public().Snapshot.Videos[0].Candidates
	require.Equal(t, "原始画质 · 1080P · 10.0 MB", cands[0].Label)
	require.Equal(t, "1080P · H.265 · 4.2 Mbps · 42.3 MB", cands[1].Label)
	require.Equal(t, "720P", cands[2].Label)
	require.Equal(t, "legacyFmt", cands[3].Label)

	// Image carousel post (mediaType == 2) sets image/jpeg MimeType and exposes all images.
	imgInput := wechat.VideoInfo{
		ID:        "img-post",
		URL:       "https://shmmsns.qpic.cn/mmsns/p1",
		Title:     "图文",
		MediaType: 2,
		Images: []string{
			"https://shmmsns.qpic.cn/mmsns/p1",
			"https://shmmsns.qpic.cn/mmsns/p2.png",
		},
	}
	imgDetected := FromVideoInfo(imgInput, observedAt)
	require.Len(t, imgDetected.Candidates, 3)
	require.Equal(t, "image/jpeg", imgDetected.Candidates[0].MimeType)
	require.Equal(t, "全部原图 (2张)", imgDetected.Candidates[0].Label)
	require.Equal(t, "image/jpeg", imgDetected.Candidates[1].MimeType)
	require.Equal(t, "image/png", imgDetected.Candidates[2].MimeType)
	require.Equal(t, "图片 2/2", imgDetected.Candidates[2].Quality)

	// Live stream (mediaType == 9) must NOT be misclassified as an image post.
	liveInput := wechat.VideoInfo{
		ID:        "live-post",
		URL:       "https://finder.video.qq.com/live/cover.jpg",
		Title:     "直播",
		MediaType: 9,
	}
	liveDetected := FromVideoInfo(liveInput, observedAt)
	require.Len(t, liveDetected.Candidates, 1)
	require.Equal(t, "video/mp4", liveDetected.Candidates[0].MimeType)
	require.Empty(t, liveDetected.Metadata["mediaType"])
}
