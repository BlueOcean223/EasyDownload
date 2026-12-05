package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"EasyDownload/internal/api"
	"EasyDownload/internal/detection"
	"EasyDownload/internal/download"
	"EasyDownload/internal/download/bilibili"
	"EasyDownload/internal/download/douyin"
	"EasyDownload/internal/download/fetch"
	downloadtask "EasyDownload/internal/download/task"
	"EasyDownload/internal/download/wechat"

	"github.com/stretchr/testify/require"
)

// fixtureDetectionAdapter is a real second ingress adapter used to prove that
// Store, public event DTO and the opaque download command are source-agnostic.
type fixtureDetectionAdapter struct{}

func (fixtureDetectionAdapter) Adapt(secretURL, headerSecret, decodeSecret string) detection.Video {
	return detection.Video{
		Source: detection.Source("fixture_adapter"), Platform: "wechat", Title: "Fixture video",
		Candidates: []detection.Resource{{
			ID: "fixture-original", URL: secretURL,
			Headers: map[string]string{"Authorization": headerSecret}, DecodeKey: decodeSecret,
			FileFormat: "hd", Default: true,
		}},
	}
}

type blockingAppFetcher struct{}

func (blockingAppFetcher) Download(ctx context.Context, _ fetch.FetchRequest, _ fetch.Destination, _ fetch.ProgressReporter) (fetch.FetchResult, error) {
	<-ctx.Done()
	return fetch.FetchResult{}, ctx.Err()
}

func (blockingAppFetcher) Probe(context.Context, fetch.ProbeRequest) (fetch.ProbeResult, error) {
	return fetch.ProbeResult{}, nil
}

func TestSecondDetectionAdapterUsesPublicEventAndOpaqueV2DownloadCommand(t *testing.T) {
	store := detection.NewMemoryStore(10)
	internalAPI := api.NewInternalAPI(0, store)
	var publicEvent detection.PublicChange
	internalAPI.SetVideoCallback(func(change detection.Change) { publicEvent = change.Public() })

	manager := downloader.NewDownloadManager(t.TempDir(), 1)
	require.NoError(t, manager.RegisterPlatformAdapter(wechat.NewAdapter()))
	manager.SetExecutionCapabilities(blockingAppFetcher{}, nil, nil)
	manager.SetStatePath(t.TempDir() + "/downloads.json")
	app := &App{detectionStore: store, internalAPI: internalAPI, downloadManager: manager}

	secretURL := "https://private.example/video.mp4?signature=media-secret"
	headerSecret := "Bearer header-secret"
	decodeSecret := "987654321"
	_, err := internalAPI.Ingest(context.Background(), (fixtureDetectionAdapter{}).Adapt(secretURL, headerSecret, decodeSecret))
	require.NoError(t, err)
	require.Equal(t, detection.Source("fixture_adapter"), publicEvent.Snapshot.Videos[0].Source)
	publicJSON, err := json.Marshal(publicEvent)
	require.NoError(t, err)
	for _, forbidden := range []string{"private.example", "media-secret", "header-secret", decodeSecret, "authorization", "decodekey", "headers"} {
		require.NotContains(t, strings.ToLower(string(publicJSON)), forbidden)
	}

	publicVideo := publicEvent.Snapshot.Videos[0]
	result, err := app.StartDetectedDownload(publicVideo.ID, publicVideo.Candidates[0].ID)
	require.NoError(t, err)
	require.Equal(t, "wechat", result.PlatformID)
	privateTask, err := manager.GetTask(result.ID)
	require.NoError(t, err)
	var platformData wechat.PlatformData
	require.NoError(t, json.Unmarshal(privateTask.PlatformData, &platformData))
	require.Equal(t, secretURL, platformData.URL)
	require.Equal(t, headerSecret, platformData.Headers["Authorization"])
	require.Equal(t, decodeSecret, platformData.DecodeKey)

	resultJSON, err := json.Marshal(result)
	require.NoError(t, err)
	for _, forbidden := range []string{"private.example", "media-secret", "header-secret", decodeSecret, "platformdata"} {
		require.NotContains(t, strings.ToLower(string(resultJSON)), forbidden)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.True(t, manager.Shutdown(shutdownCtx).Completed)
}

func TestStartDetectedDownloadReturnsStructuredExpiredCandidateError(t *testing.T) {
	app := &App{detectionStore: detection.NewMemoryStore(1)}
	_, err := app.StartDetectedDownload("missing", "candidate")
	require.Error(t, err)
	taskError, ok := err.(*downloadtask.TaskError)
	require.True(t, ok)
	require.Equal(t, "detection.candidate_expired", taskError.Code)
	require.Equal(t, "请重新检测后再下载", taskError.UserAction)
}

type appRoundTripFunc func(req *http.Request) (*http.Response, error)

func (f appRoundTripFunc) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestGetBilibiliVideoInfoWithAllPartsExpandsB23AndDeduplicatesPart0(t *testing.T) {
	var playURLCalls atomic.Int32
	bd := bilibili.NewBilibiliDownloader(appRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Host == "b23.tv":
			h := make(http.Header)
			h.Set("Location", "https://www.bilibili.com/video/BV1multi12345")
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     h,
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    req,
			}, nil
		case req.URL.Path == "/x/web-interface/view":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{
					"code": 0,
					"data": {
						"bvid": "BV1multi12345",
						"aid": 42,
						"title": "Multi Part",
						"duration": 120,
						"pages": [
							{"cid": 101, "page": 1, "part": "P1", "duration": 60},
							{"cid": 102, "page": 2, "part": "P2", "duration": 60}
						]
					}
				}`)),
				Request: req,
			}, nil
		case req.URL.Path == "/x/player/playurl":
			playURLCalls.Add(1)
			cid := req.URL.Query().Get("cid")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{
					"code": 0,
					"data": {
						"accept_quality": [80],
						"accept_description": ["1080P"],
						"dash": {
							"video": [{"id": 80, "baseUrl": "https://video.example.com/` + cid + `.m4s", "bandwidth": 1000000, "codecid": 7}],
							"audio": [{"id": 30280, "baseUrl": "https://audio.example.com/` + cid + `.m4s", "bandwidth": 128000}]
						}
					}
				}`)),
				Request: req,
			}, nil
		default:
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}
	}))

	app := &App{bilibiliDownloader: bd}
	video, err := app.GetBilibiliVideoInfoWithAllParts("【分享】https://b23.tv/abc123")
	require.NoError(t, err)
	require.Equal(t, "BV1multi12345", video.BV)
	require.Len(t, video.Parts, 2)
	require.Len(t, video.Streams, 1)
	require.Equal(t, "https://video.example.com/101.m4s", video.Streams[0].VideoURL)
	require.Equal(t, int32(2), playURLCalls.Load(), "part 0 streams should be reused without a duplicate playurl request")
}

func TestGetBilibiliVideoInfoWithAllPartsFollowsRedirectURLBangumi(t *testing.T) {
	bd := bilibili.NewBilibiliDownloader(appRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/x/web-interface/view":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{
					"code": 0,
					"data": {
						"bvid": "BV1bangumi123",
						"aid": 99,
						"title": "Redirected Bangumi",
						"redirect_url": "https://www.bilibili.com/bangumi/play/ep500"
					}
				}`)),
				Request: req,
			}, nil
		case "/pgc/view/web/season":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{
					"code": 0,
					"result": {
						"season_id": 7,
						"season_title": "番剧标题",
						"episodes": [
							{"aid": 99, "bvid": "BV1bangumi123", "cid": 777, "ep_id": 500, "title": "1", "duration": 60000, "status": 2}
						]
					}
				}`)),
				Request: req,
			}, nil
		case "/pgc/player/web/playurl":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{
					"code": 0,
					"result": {
						"accept_quality": [80],
						"accept_description": ["1080P"],
						"dash": {
							"video": [{"id": 80, "baseUrl": "https://video.example.com/ep500.m4s", "bandwidth": 2000000, "codecid": 12}],
							"audio": [{"id": 30280, "baseUrl": "https://audio.example.com/ep500.m4s", "bandwidth": 128000}]
						}
					}
				}`)),
				Request: req,
			}, nil
		default:
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}
	}))

	app := &App{bilibiliDownloader: bd}
	video, err := app.GetBilibiliVideoInfoWithAllParts("https://www.bilibili.com/video/BV1bangumi123")
	require.NoError(t, err)
	require.True(t, video.IsBangumi)
	require.Equal(t, int64(500), video.EpID)
	require.Len(t, video.Streams, 1)
	require.Equal(t, "https://video.example.com/ep500.m4s", video.Streams[0].VideoURL)
}

func TestGetBilibiliVideoInfoWithAllPartsKeepsCollectionLazy(t *testing.T) {
	var playURLCalls atomic.Int32
	bd := bilibili.NewBilibiliDownloader(appRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/x/polymer/web-space/seasons_archives_list":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{
					"code": 0,
					"data": {
						"meta": {"name": "懒加载合集", "total": 2},
						"archives": [{"bvid": "BV1lazy000001"}, {"bvid": "BV1lazy000002"}]
					}
				}`)),
				Request: req,
			}, nil
		case "/x/web-interface/view":
			bvid := req.URL.Query().Get("bvid")
			cid := "101"
			if bvid == "BV1lazy000002" {
				cid = "202"
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"bvid":"` + bvid + `","aid":1,"title":"` + bvid + `","cid":` + cid + `,"duration":30,"owner":{"name":"UP"}}}`)),
				Request:    req,
			}, nil
		case "/x/player/playurl":
			playURLCalls.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"accept_quality":[80],"accept_description":["1080P"],"dash":{"video":[{"id":80,"baseUrl":"https://v.example/1.m4s","bandwidth":1000,"codecid":7}],"audio":[{"id":30280,"baseUrl":"https://a.example/1.m4s","bandwidth":100}]}}}`)),
				Request:    req,
			}, nil
		default:
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}
	}))

	app := &App{bilibiliDownloader: bd}
	video, err := app.GetBilibiliVideoInfoWithAllParts("https://space.bilibili.com/10/lists/20")
	require.NoError(t, err)
	require.Equal(t, bilibili.ContentTypeCollection, video.EffectiveContentType())
	require.Len(t, video.Parts, 2)
	require.Equal(t, int32(1), playURLCalls.Load(), "collection should only fetch preview streams for the first item")
}

func TestDownloadBilibiliGongfangUsesZipAndPartExtension(t *testing.T) {
	bd := bilibili.NewBilibiliDownloader(appRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/mall-c/order/detail":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"itemsName":"工坊素材包"}`)),
				Request:    req,
			}, nil
		case "/mall-c/ship/orderdetails/query":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{
					"code": 0,
					"data": {
						"shipOrderDetails": [
							{"shipOrderDetailsId": "11", "fileContentType": "png", "fileName": "cover.png"},
							{"shipOrderDetailsId": "22", "fileContentType": "mp3", "fileName": "voice.mp3"}
						]
					}
				}`)),
				Request: req,
			}, nil
		default:
			// Block querydownloadurl during task creation test if adapter starts immediately.
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
	}))

	manager := downloader.NewDownloadManager(t.TempDir(), 1)
	require.NoError(t, manager.RegisterPlatformAdapter(bilibili.NewAdapter(bd)))
	manager.SetExecutionCapabilities(blockingAppFetcher{}, nil, nil)
	manager.SetStatePath(t.TempDir() + "/downloads.json")
	app := &App{bilibiliDownloader: bd, downloadManager: manager}

	zipTaskID, err := app.DownloadBilibiliVideo("https://gf.bilibili.com/order/hyg-download/777", 0)
	require.NoError(t, err)
	zipTask, err := manager.GetTask(zipTaskID)
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(zipTask.OutputPolicy.PlannedFinalPath, ".zip"))

	mp3TaskID, err := app.DownloadBilibiliPart("https://gf.bilibili.com/order/hyg-download/777", 1, 0)
	require.NoError(t, err)
	mp3Task, err := manager.GetTask(mp3TaskID)
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(mp3Task.OutputPolicy.PlannedFinalPath, ".mp3"))

	shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.True(t, manager.Shutdown(shutdownCtx).Completed)
}

func TestAppDouyinCLIFeatureTemporarilyShortCircuited(t *testing.T) {
	app := &App{}

	status, err := app.GetDouyinCLIStatus()
	require.NoError(t, err)
	require.NotNil(t, status)
	require.False(t, status.CLIAvailable)
	require.False(t, status.LoggedIn)
	require.False(t, status.CommentsReady)

	_, err = app.InstallDouyinCLI()
	require.ErrorIs(t, err, errDouyinCLIFeatureTemporarilyDisabled)

	_, err = app.BeginDouyinLogin()
	require.ErrorIs(t, err, errDouyinCLIFeatureTemporarilyDisabled)

	_, err = app.PollDouyinLogin()
	require.ErrorIs(t, err, errDouyinCLIFeatureTemporarilyDisabled)

	err = app.DouyinLogout()
	require.ErrorIs(t, err, errDouyinCLIFeatureTemporarilyDisabled)

	_, err = app.ScanDouyinCommentImages("7706837708078108415", douyin.CommentScanOptions{})
	require.ErrorIs(t, err, errDouyinCLIFeatureTemporarilyDisabled)

	_, err = app.DownloadDouyinCommentImages("scan_1", nil, true)
	require.ErrorIs(t, err, errDouyinCLIFeatureTemporarilyDisabled)
}
