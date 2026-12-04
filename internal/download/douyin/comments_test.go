package douyin

import (
	"archive/zip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"EasyDownload/internal/download/fetch"
	downloadtask "EasyDownload/internal/download/task"
	"EasyDownload/internal/infra/douyincli"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeDouyinCLIClient struct {
	available  bool
	status     *douyincli.AuthStatus
	meta       *douyincli.VideoMeta
	topPages   map[string]*douyincli.CommentPage
	replyPages map[string]*douyincli.CommentPage
	replyCalls atomic.Int64
}

func (f *fakeDouyinCLIClient) IsAvailable() bool { return f.available }
func (f *fakeDouyinCLIClient) GetPath() string {
	if f.available {
		return "/fake/douyin-open-cli"
	}
	return ""
}
func (f *fakeDouyinCLIClient) Status(_ context.Context) (*douyincli.AuthStatus, error) {
	return f.status, nil
}
func (f *fakeDouyinCLIClient) BeginLogin(_ context.Context) (*douyincli.QRLoginSession, error) {
	return nil, nil
}
func (f *fakeDouyinCLIClient) CompleteLogin(_ context.Context) (*douyincli.LoginPollResult, error) {
	return nil, nil
}
func (f *fakeDouyinCLIClient) Logout(_ context.Context) error { return nil }
func (f *fakeDouyinCLIClient) GetVideoMeta(_ context.Context, _ string) (*douyincli.VideoMeta, error) {
	return f.meta, nil
}
func (f *fakeDouyinCLIClient) CommentList(_ context.Context, _ string, _ int, cursor string) (*douyincli.CommentPage, error) {
	if page, ok := f.topPages[cursor]; ok {
		return page, nil
	}
	return &douyincli.CommentPage{}, nil
}
func (f *fakeDouyinCLIClient) CommentReplyList(_ context.Context, _, commentID string, _ int, _ string) (*douyincli.CommentPage, error) {
	f.replyCalls.Add(1)
	if page, ok := f.replyPages[commentID]; ok {
		return page, nil
	}
	return &douyincli.CommentPage{}, nil
}

func TestCommentScannerSmartAndAuthorOnlyAndCache(t *testing.T) {
	fake := &fakeDouyinCLIClient{
		available: true,
		status: &douyincli.AuthStatus{
			CLIAvailable:  true,
			LoggedIn:      true,
			CommentsReady: true,
		},
		meta: &douyincli.VideoMeta{
			Title:         "谁与我生死与共",
			Cover:         "https://example.com/cover.jpg",
			AuthorOpenUID: "uid_author",
			CommentCount:  4,
		},
		topPages: map[string]*douyincli.CommentPage{
			"0": {
				Total:   4,
				Cursor:  50,
				HasMore: false,
				Comments: []douyincli.RawComment{
					{
						CID:          "100",
						Text:         "求壁纸",
						DiggCount:    30,
						UserNickname: "粉丝A",
						UserOpenUID:  "uid_fan_a",
					},
					{
						CID:          "200",
						Text:         "第一",
						DiggCount:    2,
						UserNickname: "路人B",
						UserOpenUID:  "uid_fan_b",
						Images: []douyincli.RawCommentImage{
							{
								URI:        "tos/user-1",
								Width:      1206,
								Height:     2622,
								ThumbURL:   "https://example.com/thumb-user.jpg",
								OriginURLs: []string{"https://example.com/origin-user.jpg"},
							},
						},
					},
				},
			},
		},
		replyPages: map[string]*douyincli.CommentPage{
			"100": {
				Total: 1,
				Comments: []douyincli.RawComment{
					{
						CID:          "101",
						Text:         "",
						DiggCount:    10,
						UserNickname: "妹妹.",
						UserOpenUID:  "uid_author",
						Images: []douyincli.RawCommentImage{
							{
								URI:        "tos/author-1",
								Width:      2160,
								Height:     2880,
								ThumbURL:   "https://example.com/thumb-author.jpg",
								OriginURLs: []string{"https://example.com/origin-author.jpg", "https://example.com/origin-author.image"},
							},
						},
					},
				},
			},
		},
	}

	scanner := NewCommentScanner(NewParser(), fake)

	// Smart mode scans both top comments and replies, puts author images first.
	var progressEvents int
	res, err := scanner.Scan(context.Background(), "7706837708078108415", CommentScanOptions{
		Mode: CommentModeSmart,
	}, func(_ CommentScanProgress) {
		progressEvents++
	})
	require.NoError(t, err)
	assert.Greater(t, progressEvents, 0)
	assert.Equal(t, "谁与我生死与共", res.Title)
	assert.Equal(t, 2, res.ScannedTop)
	assert.Equal(t, 2, res.ScannedReplies)
	require.Len(t, res.Images, 2)
	assert.True(t, res.Images[0].IsAuthor)
	assert.True(t, res.Images[0].IsReply)
	assert.Equal(t, "101", res.Images[0].CommentID)
	assert.False(t, res.Images[1].IsAuthor)
	assert.Equal(t, "200", res.Images[1].CommentID)

	// Cached lookup returns the exact scan result.
	cached, ok := scanner.LookupScan(res.ScanID)
	require.True(t, ok)
	assert.Equal(t, res.AwemeID, cached.AwemeID)

	// AuthorOnly filters out non-author images.
	authorOnlyRes, err := scanner.Scan(context.Background(), "7706837708078108415", CommentScanOptions{
		Mode:       CommentModeSmart,
		AuthorOnly: true,
	}, nil)
	require.NoError(t, err)
	require.Len(t, authorOnlyRes.Images, 1)
	assert.True(t, authorOnlyRes.Images[0].IsAuthor)

	// Top-only mode skips reply-list calls completely.
	beforeCalls := fake.replyCalls.Load()
	topOnlyRes, err := scanner.Scan(context.Background(), "7706837708078108415", CommentScanOptions{
		Mode: CommentModeTop,
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, beforeCalls, fake.replyCalls.Load())
	require.Len(t, topOnlyRes.Images, 1)
	assert.Equal(t, "200", topOnlyRes.Images[0].CommentID)
}

type testExecContext struct {
	fetcher     fetch.Fetcher
	finalPath   string
	published   downloadtask.TaskArtifact
	progressCnt int
}

func (e *testExecContext) Fetcher() fetch.Fetcher                    { return e.fetcher }
func (e *testExecContext) FFmpeg() downloadtask.FFmpegLocator        { return nil }
func (e *testExecContext) Credentials() downloadtask.CredentialStore { return nil }
func (e *testExecContext) UpdateTaskProgress(_ downloadtask.TaskProgressUpdate) error {
	e.progressCnt++
	return nil
}
func (e *testExecContext) RecordArtifact(_ downloadtask.TaskArtifact) error { return nil }
func (e *testExecContext) RecordPostPublishCleanupFailure(_ downloadtask.TaskArtifact) error {
	return nil
}
func (e *testExecContext) RecordCheckpoint(_ downloadtask.PlatformCheckpointEnvelope) error {
	return nil
}
func (e *testExecContext) PublishFinal(_ context.Context, tempPath string, draft downloadtask.TaskArtifactDraft) (downloadtask.TaskArtifact, error) {
	if err := os.Rename(tempPath, e.finalPath); err != nil {
		return downloadtask.TaskArtifact{}, err
	}
	e.published = downloadtask.TaskArtifact{
		Kind:      downloadtask.TaskArtifactFinal,
		Path:      e.finalPath,
		MediaType: draft.MediaType,
		Size:      draft.Size,
		Primary:   draft.Primary,
	}
	return e.published, nil
}

func TestCommentImagesAdapterDedupeAndFallback(t *testing.T) {
	jpegBytesA := append([]byte{0xff, 0xd8, 0xff, 0xe0}, []byte("SAME-WALLPAPER-CONTENT")...)
	pngBytesB := append([]byte("\x89PNG\r\n\x1a\n"), []byte("UNIQUE-PNG-CONTENT")...)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bad":
			w.WriteHeader(http.StatusNotFound)
		case "/dup1.jpeg", "/dup2.jpeg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(jpegBytesA)
		case "/unique.image":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytesB)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	images := []CommentImage{
		{
			CommentID:    "101",
			IsAuthor:     true,
			DiggCount:    10,
			Width:        2160,
			Height:       2880,
			URL:          srv.URL + "/bad",
			FallbackURLs: []string{srv.URL + "/dup1.jpeg"},
		},
		{
			CommentID: "102",
			IsAuthor:  true,
			DiggCount: 5,
			Width:     2160,
			Height:    2880,
			URL:       srv.URL + "/dup2.jpeg",
		},
		{
			CommentID: "200",
			IsAuthor:  false,
			DiggCount: 1,
			Width:     1206,
			Height:    2622,
			URL:       srv.URL + "/unique.image",
		},
	}

	platformData, err := MarshalCommentImagesTaskData("测试评论图", images, true)
	require.NoError(t, err)

	tmpDir := t.TempDir()
	finalZip := filepath.Join(tmpDir, "comments.zip")
	snapshot := downloadtask.TaskSnapshot{
		ID:                  "douyin_comments_test_1",
		PlatformID:          downloadtask.PlatformDouyin,
		PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
		PlatformData:        platformData,
		OutputPolicy: downloadtask.OutputPolicy{
			Directory:        tmpDir,
			PlannedFilename:  "comments.zip",
			PlannedFinalPath: finalZip,
			ConflictStrategy: downloadtask.ConflictStrategyAutoRename,
		},
	}

	adapter := NewAdapter(NewDownloader())
	require.NoError(t, adapter.ValidateTask(snapshot))

	execCtx := &testExecContext{
		fetcher:   fetch.New(srv.Client()),
		finalPath: finalZip,
	}
	require.NoError(t, adapter.RunTask(context.Background(), snapshot, execCtx))
	assert.Equal(t, "application/zip", execCtx.published.MediaType)

	zr, err := zip.OpenReader(finalZip)
	require.NoError(t, err)
	defer zr.Close()
	require.Len(t, zr.File, 2, "identical wallpaper bytes must be deduped by SHA-256")
	assert.Contains(t, zr.File[0].Name, "01_author_2160x2880_digg10_101.jpg")
	assert.Contains(t, zr.File[1].Name, "02_user_1206x2622_digg1_200.png")

	rc, err := zr.File[1].Open()
	require.NoError(t, err)
	gotB, err := io.ReadAll(rc)
	require.NoError(t, err)
	_ = rc.Close()
	assert.Equal(t, pngBytesB, gotB)
}
