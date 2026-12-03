package bilibili

import (
	"archive/zip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"EasyDownload/internal/download/fetch"
	downloadtask "EasyDownload/internal/download/task"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseInputExtendedForms(t *testing.T) {
	bd := NewBilibiliDownloader()

	tests := []struct {
		name       string
		input      string
		wantKind   string
		wantIDKind string
		wantID     string
		wantMid    string
		wantPage   int
	}{
		{
			name:     "video with page query",
			input:    "https://www.bilibili.com/video/BV1xx411c7mD?p=3",
			wantKind: ContentTypeVideo,
			wantID:   "BV1xx411c7mD",
			wantPage: 3,
		},
		{
			name:     "festival bvid query",
			input:    "https://www.bilibili.com/festival/2026bnj?bvid=BV1fest123456&p=2",
			wantKind: ContentTypeVideo,
			wantID:   "BV1fest123456",
			wantPage: 2,
		},
		{
			name:     "space collectiondetail",
			input:    "https://space.bilibili.com/12345/channel/collectiondetail?sid=67890",
			wantKind: ContentTypeCollection,
			wantMid:  "12345",
			wantID:   "67890",
		},
		{
			name:     "space seriesdetail",
			input:    "https://space.bilibili.com/12345/channel/seriesdetail?sid=54321",
			wantKind: ContentTypeSeries,
			wantMid:  "12345",
			wantID:   "54321",
		},
		{
			name:     "space lists path season",
			input:    "https://space.bilibili.com/12345/lists/67890?type=season",
			wantKind: ContentTypeCollection,
			wantMid:  "12345",
			wantID:   "67890",
		},
		{
			name:     "space lists path series",
			input:    "https://space.bilibili.com/12345/lists/54321?type=series",
			wantKind: ContentTypeSeries,
			wantMid:  "12345",
			wantID:   "54321",
		},
		{
			name:     "space lists query sid",
			input:    "https://space.bilibili.com/12345/lists?sid=67890",
			wantKind: ContentTypeCollection,
			wantMid:  "12345",
			wantID:   "67890",
		},
		{
			name:     "mobile space collection normalized",
			input:    "https://m.bilibili.com/space/12345/channel/collectiondetail?sid=67890",
			wantKind: ContentTypeCollection,
			wantMid:  "12345",
			wantID:   "67890",
		},
		{
			name:     "mobile space series normalized",
			input:    "https://m.bilibili.com/space/12345/lists/54321?type=series",
			wantKind: ContentTypeSeries,
			wantMid:  "12345",
			wantID:   "54321",
		},
		{
			name:     "web list with sid routes to collection",
			input:    "https://www.bilibili.com/list/12345?sid=67890",
			wantKind: ContentTypeCollection,
			wantMid:  "12345",
			wantID:   "67890",
		},
		{
			name:     "web list without sid routes to medialist",
			input:    "https://www.bilibili.com/list/ml99999",
			wantKind: ContentTypeMediaList,
			wantID:   "ml99999",
		},
		{
			name:       "cheese episode url",
			input:      "https://www.bilibili.com/cheese/play/ep111222",
			wantKind:   ContentTypeCheese,
			wantIDKind: "ep",
			wantID:     "111222",
		},
		{
			name:       "cheese season url",
			input:      "https://www.bilibili.com/cheese/play/ss333444",
			wantKind:   ContentTypeCheese,
			wantIDKind: "season",
			wantID:     "333444",
		},
		{
			name:       "cheese paid list url",
			input:      "https://www.bilibili.com/cheese",
			wantKind:   ContentTypeCheese,
			wantIDKind: "paid",
		},
		{
			name:       "bare cheese ep identifier",
			input:      "/cheese/play/ep111222",
			wantKind:   ContentTypeCheese,
			wantIDKind: "ep",
			wantID:     "111222",
		},
		{
			name:       "bare cheese ss identifier",
			input:      "/cheese/play/ss333444",
			wantKind:   ContentTypeCheese,
			wantIDKind: "season",
			wantID:     "333444",
		},
		{
			name:     "gongfang order url",
			input:    "https://gf.bilibili.com/order/hyg-download/987654321",
			wantKind: ContentTypeGongfang,
			wantID:   "987654321",
		},
		{
			name:     "share text with space collection url",
			input:    "推荐这个合集 https://space.bilibili.com/12345/lists/67890，超好看！",
			wantKind: ContentTypeCollection,
			wantMid:  "12345",
			wantID:   "67890",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed, err := bd.ParseInput(tt.input)
			require.NoError(t, err)
			assert.Equal(t, tt.wantKind, parsed.Kind)
			assert.Equal(t, tt.wantIDKind, parsed.IDKind)
			assert.Equal(t, tt.wantID, parsed.ID)
			assert.Equal(t, tt.wantMid, parsed.Mid)
			assert.Equal(t, tt.wantPage, parsed.Page)
		})
	}
}

func TestGetCollectionInfoExpandsMultiBVAndMultiParts(t *testing.T) {
	bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/x/polymer/web-space/seasons_archives_list":
			assert.Equal(t, "100", req.URL.Query().Get("mid"))
			assert.Equal(t, "200", req.URL.Query().Get("season_id"))
			return jsonResponse(req, `{
				"code": 0,
				"data": {
					"meta": {"name": "Go 教程合集", "cover": "https://img.example.com/col.jpg", "total": 2},
					"archives": [
						{"bvid": "BV1colVideo01", "pic": "https://img.example.com/1.jpg"},
						{"bvid": "BV1colVideo02", "pic": "https://img.example.com/2.jpg"}
					]
				}
			}`), nil
		case "/x/web-interface/view":
			switch req.URL.Query().Get("bvid") {
			case "BV1colVideo01":
				return jsonResponse(req, `{
					"code": 0,
					"data": {
						"bvid": "BV1colVideo01", "aid": 11, "title": "第一课", "pic": "https://img.example.com/1.jpg",
						"duration": 90, "owner": {"name": "讲师A"},
						"pages": [{"cid": 101, "page": 1, "part": "第一课", "duration": 90}]
					}
				}`), nil
			case "BV1colVideo02":
				return jsonResponse(req, `{
					"code": 0,
					"data": {
						"bvid": "BV1colVideo02", "aid": 22, "title": "第二课", "pic": "https://img.example.com/2.jpg",
						"duration": 180, "owner": {"name": "讲师A"},
						"pages": [
							{"cid": 201, "page": 1, "part": "上篇", "duration": 80},
							{"cid": 202, "page": 2, "part": "下篇", "duration": 100}
						]
					}
				}`), nil
			}
		case "/x/player/playurl":
			bvid := req.URL.Query().Get("bvid")
			cid := req.URL.Query().Get("cid")
			return jsonResponse(req, `{
				"code": 0,
				"data": {
					"accept_quality": [80],
					"accept_description": ["1080P"],
					"dash": {
						"video": [{"id": 80, "baseUrl": "https://video.example.com/`+bvid+`_`+cid+`.m4s", "bandwidth": 1000000, "codecid": 7}],
						"audio": [{"id": 30280, "baseUrl": "https://audio.example.com/`+bvid+`_`+cid+`.m4s", "bandwidth": 128000}]
					}
				}
			}`), nil
		}
		t.Fatalf("unexpected request: %s", req.URL.String())
		return nil, nil
	}))

	video, err := bd.GetInfoByInput("https://space.bilibili.com/100/lists/200")
	require.NoError(t, err)
	assert.Equal(t, ContentTypeCollection, video.EffectiveContentType())
	assert.Equal(t, "Go 教程合集", video.Title)
	assert.Equal(t, "讲师A", video.Author)
	assert.Equal(t, 3, video.TotalEps)
	require.Len(t, video.Parts, 3)
	assert.Equal(t, "[01] 第一课", video.Parts[0].PartName)
	assert.Equal(t, "BV1colVideo01", video.Parts[0].BV)
	assert.Equal(t, "[02] 第二课 P1 上篇", video.Parts[1].PartName)
	assert.Equal(t, "BV1colVideo02", video.Parts[1].BV)
	assert.Equal(t, int64(201), video.Parts[1].CID)
	assert.Equal(t, "[02] 第二课 P2 下篇", video.Parts[2].PartName)
	require.Len(t, video.Streams, 1)
	assert.Equal(t, "https://video.example.com/BV1colVideo01_101.m4s", video.Streams[0].VideoURL)

	// Verify part 1 resolves streams against BV1colVideo02 (not video.BV).
	part1Streams, err := bd.GetPartStreamsContext(context.Background(), video, 1)
	require.NoError(t, err)
	require.Len(t, part1Streams, 1)
	assert.Equal(t, "https://video.example.com/BV1colVideo02_201.m4s", part1Streams[0].VideoURL)
}

func TestGetSeriesAndMediaListRedirectAndFallback(t *testing.T) {
	t.Run("medialist HTML redirect delegates to series", func(t *testing.T) {
		bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/list/ml123":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`<script>location.href="https://space.bilibili.com/12/channel/seriesdetail?sid=34"</script>`)),
					Request:    req,
				}, nil
			case "/x/series/series":
				return jsonResponse(req, `{"code":0,"data":{"meta":{"name":"系列标题"}}}`), nil
			case "/x/series/archives":
				return jsonResponse(req, `{"code":0,"data":{"page":{"total":1},"archives":[{"bvid":"BV1ser000001"}]}}`), nil
			case "/x/web-interface/view":
				return jsonResponse(req, `{"code":0,"data":{"bvid":"BV1ser000001","aid":7,"title":"系列视频","cid":701,"duration":50,"owner":{"name":"UP"}}}`), nil
			case "/x/player/playurl":
				return jsonResponse(req, `{"code":0,"data":{"accept_quality":[80],"accept_description":["1080P"],"dash":{"video":[{"id":80,"baseUrl":"https://v.example/ser.m4s","bandwidth":1000,"codecid":7}],"audio":[{"id":30280,"baseUrl":"https://a.example/ser.m4s","bandwidth":100}]}}}`), nil
			}
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}))

		video, err := bd.GetInfoByInput("https://www.bilibili.com/list/ml123")
		require.NoError(t, err)
		assert.Equal(t, ContentTypeSeries, video.EffectiveContentType())
		assert.Equal(t, "系列标题", video.Title)
		require.Len(t, video.Parts, 1)
		assert.Equal(t, "[01] 系列视频", video.Parts[0].PartName)
	})

	t.Run("medialist falls back to medialist resource API", func(t *testing.T) {
		bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/list/9988":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`<html>no redirect</html>`)),
					Request:    req,
				}, nil
			case "/x/v2/medialist/resource/list":
				assert.Equal(t, "9988", req.URL.Query().Get("biz_id"))
				return jsonResponse(req, `{"code":0,"data":{"upper":{"name":"播单UP"},"media_list":[{"bv_id":"BV1ml000001"}]}}`), nil
			case "/x/web-interface/view":
				return jsonResponse(req, `{"code":0,"data":{"bvid":"BV1ml000001","aid":8,"title":"播单视频","cid":801,"duration":40,"owner":{"name":"播单UP"}}}`), nil
			case "/x/player/playurl":
				return jsonResponse(req, `{"code":0,"data":{"accept_quality":[80],"accept_description":["1080P"],"dash":{"video":[{"id":80,"baseUrl":"https://v.example/ml.m4s","bandwidth":1000,"codecid":7}],"audio":[{"id":30280,"baseUrl":"https://a.example/ml.m4s","bandwidth":100}]}}}`), nil
			}
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}))

		video, err := bd.GetInfoByInput("https://www.bilibili.com/list/9988")
		require.NoError(t, err)
		assert.Equal(t, ContentTypeMediaList, video.EffectiveContentType())
		assert.Equal(t, "播单UP", video.Title)
		require.Len(t, video.Parts, 1)
		assert.Equal(t, "BV1ml000001", video.Parts[0].BV)
	})
}

func TestGetCheeseInfoPaidListAndAdapter(t *testing.T) {
	t.Run("cheese ep resolves sections and adapter refreshes pugv playurl without bvid", func(t *testing.T) {
		mediaPayload := []byte("cheese video bytes")
		mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Empty(t, r.Header.Get("Cookie"))
			w.Header().Set("Content-Length", "18")
			_, _ = w.Write(mediaPayload)
		}))
		defer mediaServer.Close()

		var playCalls atomic.Int32
		bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/pugv/view/web/season":
				assert.Equal(t, "200", req.URL.Query().Get("ep_id"))
				return jsonResponse(req, `{
					"code": 0,
					"data": {
						"season_id": 55,
						"title": "Rust 实战课程",
						"subtitle": "从入门到精通",
						"cover": "https://img.example.com/course.jpg",
						"up_info": {"uname": "课程讲师"},
						"sections": [
							{
								"title": "第一章",
								"episodes": [
									{"id": 199, "title": "导学", "duration": 60, "label": "试看"},
									{"id": "200", "title": "核心概念", "duration": 120, "label": "试看"}
								]
							}
						]
					}
				}`), nil
			case "/pugv/player/web/playurl":
				playCalls.Add(1)
				assert.Equal(t, "16", req.URL.Query().Get("fnval"))
				assert.Equal(t, "200", req.URL.Query().Get("ep_id"))
				return jsonResponse(req, `{
					"code": 0,
					"data": {
						"accept_quality": [80],
						"accept_description": ["1080P"],
						"dash": {
							"video": [{"id": 80, "baseUrl": "`+mediaServer.URL+`/ep200.m4s", "bandwidth": 1000000, "codecid": 7}]
						}
					}
				}`), nil
			}
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}))

		video, err := bd.GetInfoByInput("https://www.bilibili.com/cheese/play/ep200")
		require.NoError(t, err)
		assert.Equal(t, ContentTypeCheese, video.EffectiveContentType())
		assert.Equal(t, "Rust 实战课程", video.Title)
		assert.Equal(t, "课程讲师", video.Author)
		assert.Equal(t, 1, video.CurrentPartIndex)
		require.Len(t, video.Parts, 2)
		assert.Equal(t, "第一章 -- 核心概念", video.Parts[1].PartName)
		assert.Equal(t, "试看", video.Parts[1].Badge)
		assert.Equal(t, int64(200), video.Parts[1].EpID)
		assert.Empty(t, video.Parts[1].BV)
		assert.Zero(t, video.Parts[1].CID)

		// Run through Adapter (validates ep_id without requiring BV/CID).
		platformData, err := MarshalTaskData(video, 80, 1)
		require.NoError(t, err)
		finalPath := filepath.Join(t.TempDir(), "cheese.mp4")
		execCtx := &bilibiliTestExecution{fetcher: fetch.New(mediaServer.Client()), final: finalPath}
		task := downloadtask.TaskSnapshot{
			PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
			ID:                  "bilibili-cheese-test",
			OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: finalPath},
			PlatformData:        platformData,
		}
		require.NoError(t, NewAdapter(bd).RunTask(context.Background(), task, execCtx))
		assert.Equal(t, mediaPayload, mustReadBilibiliFile(t, finalPath))
		assert.Equal(t, int32(2), playCalls.Load())
	})

	t.Run("cheese paid list aggregates courses", func(t *testing.T) {
		bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/pugv/pay/web/my/paid":
				return jsonResponse(req, `{"code":0,"data":{"data":[{"id":77,"title":"已购课程A"}],"page":{"total":1}}}`), nil
			case "/pugv/view/web/season/v2":
				assert.Equal(t, "77", req.URL.Query().Get("season_id"))
				return jsonResponse(req, `{"code":0,"data":{"season_id":77,"title":"已购课程A","episodes":[{"id":7701,"title":"第1节","duration":100}]}}`), nil
			case "/pugv/player/web/playurl":
				return jsonResponse(req, `{"code":0,"data":{"accept_quality":[80],"accept_description":["1080P"],"dash":{"video":[{"id":80,"baseUrl":"https://v.example/c.m4s","bandwidth":1000,"codecid":7}]}}}`), nil
			}
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}))

		video, err := bd.GetInfoByInput("https://www.bilibili.com/cheese")
		require.NoError(t, err)
		assert.Equal(t, ContentTypeCheese, video.EffectiveContentType())
		require.Len(t, video.Parts, 1)
		assert.Equal(t, "已购课程A -- 第1节", video.Parts[0].PartName)
	})
}

func TestGongfangInfoAndAdapterArchiveAndSingleFile(t *testing.T) {
	pngBytes := []byte("fake-png-content")
	mp3Bytes := []byte("fake-mp3-content-longer")
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("Cookie"), "SESSDATA must never be sent to Gongfang media CDN")
		switch r.URL.Path {
		case "/files/f1.png":
			_, _ = w.Write(pngBytes)
		case "/files/f2.mp3":
			_, _ = w.Write(mp3Bytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cdn.Close()

	bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/mall-c/order/detail":
			assert.Equal(t, "9001", req.URL.Query().Get("orderId"))
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`<html><script>window.__DATA__={"itemsName":"限定音声\u0026壁纸包"}</script></html>`)),
				Request:    req,
			}, nil
		case "/mall-c/ship/orderdetails/query":
			assert.Equal(t, http.MethodPost, req.Method)
			return jsonResponse(req, `{
				"code": 0,
				"data": {
					"shipOrderDetails": [
						{"shipOrderDetailsId": 1001, "fileContentType": "png", "fileName": "poster.png"},
						{"shipOrderDetailsId": "1002", "fileContentType": "mp3", "fileName": "theme song"}
					]
				}
			}`), nil
		case "/mall-c/ship/orderdetails/querydownloadurl":
			var body map[string]string
			require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
			if body["shipOrderDetailsId"] == "1001" {
				return jsonResponse(req, `{"code":0,"data":"`+cdn.URL+`/files/f1.png"}`), nil
			}
			return jsonResponse(req, `{"code":0,"data":{"url":"`+cdn.URL+`/files/f2.mp3"}}`), nil
		}
		t.Fatalf("unexpected request: %s", req.URL.String())
		return nil, nil
	}))
	bd.SetSessData("secret-session")

	video, err := bd.GetInfoByInput("https://gf.bilibili.com/order/hyg-download/9001")
	require.NoError(t, err)
	assert.Equal(t, ContentTypeGongfang, video.EffectiveContentType())
	assert.Equal(t, "9001", video.OrderID)
	assert.Equal(t, "限定音声&壁纸包", video.Title)
	require.Len(t, video.Parts, 2)
	assert.Equal(t, "1001", video.Parts[0].FileID)
	assert.Equal(t, "png", video.Parts[0].FileExt)
	assert.Equal(t, "1002", video.Parts[1].FileID)
	assert.Equal(t, "mp3", video.Parts[1].FileExt)

	t.Run("full order downloads and publishes zip archive without requiring FFmpeg", func(t *testing.T) {
		platformData, err := MarshalTaskData(video, 0, -1)
		require.NoError(t, err)
		dir := t.TempDir()
		finalZip := filepath.Join(dir, "order.zip")
		execCtx := &bilibiliTestExecution{fetcher: fetch.New(cdn.Client()), final: finalZip}
		task := downloadtask.TaskSnapshot{
			PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
			ID:                  "gongfang-zip-task",
			OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: finalZip},
			PlatformData:        platformData,
		}
		require.NoError(t, NewAdapter(bd).RunTask(context.Background(), task, execCtx))

		zr, err := zip.OpenReader(finalZip)
		require.NoError(t, err)
		defer zr.Close()
		entries := make(map[string][]byte)
		for _, f := range zr.File {
			rc, err := f.Open()
			require.NoError(t, err)
			data, err := io.ReadAll(rc)
			_ = rc.Close()
			require.NoError(t, err)
			entries[f.Name] = data
		}
		assert.Equal(t, pngBytes, entries["01_poster.png"])
		assert.Equal(t, mp3Bytes, entries["02_theme song.mp3"])
		assert.NoDirExists(t, bilibiliGongfangDirPath(task.ID, finalZip))
	})

	t.Run("single file selection publishes direct file artifact", func(t *testing.T) {
		platformData, err := MarshalTaskData(video, 0, 1)
		require.NoError(t, err)
		dir := t.TempDir()
		finalMP3 := filepath.Join(dir, "theme.mp3")
		execCtx := &bilibiliTestExecution{fetcher: fetch.New(cdn.Client()), final: finalMP3}
		task := downloadtask.TaskSnapshot{
			PlatformDataVersion: downloadtask.CurrentPlatformDataVersion,
			ID:                  "gongfang-single-task",
			OutputPolicy:        downloadtask.OutputPolicy{PlannedFinalPath: finalMP3},
			PlatformData:        platformData,
		}
		require.NoError(t, NewAdapter(bd).RunTask(context.Background(), task, execCtx))
		assert.Equal(t, mp3Bytes, mustReadBilibiliFile(t, finalMP3))
	})
}

func TestGetInfoByInputPageQuerySelectsCurrentPart(t *testing.T) {
	var seenCID string
	bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/x/web-interface/view":
			return jsonResponse(req, `{
				"code": 0,
				"data": {
					"bvid": "BV1paged12345", "aid": 100, "title": "多P测试", "duration": 180, "owner": {"name": "UP"},
					"pages": [
						{"cid": 101, "page": 1, "part": "P1", "duration": 60},
						{"cid": 102, "page": 2, "part": "P2", "duration": 120}
					]
				}
			}`), nil
		case "/x/player/playurl":
			seenCID = req.URL.Query().Get("cid")
			return jsonResponse(req, `{"code":0,"data":{"accept_quality":[80],"accept_description":["1080P"],"dash":{"video":[{"id":80,"baseUrl":"https://v.example/p2.m4s","bandwidth":1000,"codecid":7}],"audio":[{"id":30280,"baseUrl":"https://a.example/p2.m4s","bandwidth":100}]}}}`), nil
		}
		t.Fatalf("unexpected request: %s", req.URL.String())
		return nil, nil
	}))

	video, err := bd.GetInfoByInput("https://www.bilibili.com/video/BV1paged12345?p=2")
	require.NoError(t, err)
	assert.Equal(t, 1, video.CurrentPartIndex)
	assert.Equal(t, 120, video.Duration)
	assert.Equal(t, "102", seenCID)
	require.Len(t, video.Parts[1].Streams, 1)
}

func jsonResponse(req *http.Request, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}
