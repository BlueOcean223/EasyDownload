package bilibili

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSelectURLsPromotesBackupAndDeduplicates(t *testing.T) {
	primary, backups := selectURLs(
		"",
		"",
		[]string{"", " https://cdn.example.com/a ", "https://cdn.example.com/a"},
		[]string{"https://cdn.example.com/b", "https://cdn.example.com/a"},
	)

	assert.Equal(t, "https://cdn.example.com/a", primary)
	assert.Equal(t, []string{"https://cdn.example.com/b"}, backups)
}

func TestQRCodeLoginStoresSessionWithoutReturningIt(t *testing.T) {
	const secret = "qr-session-secret"
	doer := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, "/x/passport-login/web/qrcode/poll", req.URL.Path)
		header := make(http.Header)
		header.Add("Set-Cookie", "SESSDATA="+secret+"; Path=/; HttpOnly; Secure")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     header,
			Body: io.NopCloser(strings.NewReader(`{
				"code":0,
				"data":{"code":0,"message":"success","url":"https://www.bilibili.com/"}
			}`)),
		}, nil
	})
	downloader := NewBilibiliDownloader(doer)
	downloader.storeSessData = func(value string) error {
		require.Equal(t, secret, value)
		return nil
	}
	status, err := downloader.PollQRCodeStatus("qr-key")
	require.NoError(t, err)
	require.Equal(t, 0, status.Code)
	require.Equal(t, secret, downloader.GetSessData())
	encoded, err := json.Marshal(status)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), secret)
	require.NotContains(t, string(encoded), "sessData")
}

func TestBuildVideoViewAPIURLSupportsAV(t *testing.T) {
	assert.Equal(t, "https://api.bilibili.com/x/web-interface/view?aid=170001", buildVideoViewAPIURL("av170001"))
	assert.Equal(t, "https://api.bilibili.com/x/web-interface/view?bvid=BV1xx411c7mD", buildVideoViewAPIURL("BV1xx411c7mD"))
}

func TestGetStreamInfoSetsTryLookOnlyWhenUnauthenticated(t *testing.T) {
	const responseBody = `{"code":0,"data":{"accept_quality":[80],"accept_description":["1080P"],"dash":{"video":[{"id":80,"baseUrl":"https://video.example.com/80.m4s","bandwidth":1000,"codecid":13}],"audio":[{"id":30280,"baseUrl":"https://audio.example.com/a.m4s","bandwidth":128000}]}}}`

	var seenTryLook []string
	var seenCookies []string
	doer := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, "/x/player/playurl", req.URL.Path)
		seenTryLook = append(seenTryLook, req.URL.Query().Get("try_look"))
		seenCookies = append(seenCookies, req.Header.Get("Cookie"))
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(responseBody)),
			Request:    req,
		}, nil
	})

	bd := NewBilibiliDownloader(doer)
	streams, err := bd.getStreamInfoContext(context.Background(), "BV1xx411c7mD", 123, 60)
	require.NoError(t, err)
	require.Len(t, streams, 1)

	bd.SetSessData("session-token")
	streams, err = bd.getStreamInfoContext(context.Background(), "BV1xx411c7mD", 123, 60)
	require.NoError(t, err)
	require.Len(t, streams, 1)

	assert.Equal(t, []string{"1", ""}, seenTryLook)
	assert.Equal(t, []string{"", "SESSDATA=session-token"}, seenCookies)
}

func TestBilibiliAuthUsesInjectedHTTPDoer(t *testing.T) {
	doer := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, "passport.bilibili.com", req.URL.Host)
		assert.NotEmpty(t, req.Header.Get("User-Agent"))
		assert.Equal(t, "SESSDATA=session-token", req.Header.Get("Cookie"))
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{
				"code": 0,
				"message": "0",
				"data": {
					"url": "https://passport.bilibili.com/qrcode",
					"qrcode_key": "key"
				}
			}`)),
		}, nil
	})
	bd := NewBilibiliDownloader()
	bd.SetHTTPDoer(doer)
	bd.SetSessData("session-token")

	qr, err := bd.GetQRCode()
	require.NoError(t, err)
	require.Equal(t, "key", qr.QRCodeKey)
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSelectCurrentBangumiEpisode(t *testing.T) {
	episodes := []bangumiEpisode{
		{EpID: 1, SectionType: 1, Status: 2},
		{EpID: 2, SectionType: 0, Status: 13},
		{EpID: 3, SectionType: 0, Status: 2},
	}

	assert.Equal(t, 2, selectCurrentBangumiEpisode(episodes, 0))
	assert.Equal(t, 1, selectCurrentBangumiEpisode(episodes, 2))
}

func TestBangumiEpisodeToPart(t *testing.T) {
	part := bangumiEpisodeToPart(bangumiEpisode{
		AID:       123,
		BVID:      "BVbangumi",
		CID:       456,
		EpID:      789,
		Title:     "1",
		LongTitle: "开端",
		Badge:     "会员",
		Duration:  125000,
	}, 0)

	assert.Equal(t, int64(456), part.CID)
	assert.Equal(t, "第1话 开端", part.PartName)
	assert.Equal(t, 125, part.Duration)
	assert.Equal(t, "会员", part.Badge)
	assert.Equal(t, int64(789), part.EpID)
}

func TestStreamsFromPlayURLDataFallbackQualitiesAndDRM(t *testing.T) {
	data := playURLData{DRMTechType: 2}
	data.Dash.Video = []rawDashVideo{
		{
			ID:         80,
			BaseURL:    "https://video.example.com/80.m4s?kid=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Bandwidth:  8_000_000,
			CodecID:    7,
			Codecs:     "avc1",
			Width:      1920,
			Height:     1080,
			BiliDRMURI: "uri:bili://bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		},
		{
			ID:        80,
			BaseURL:   "https://video.example.com/80-av1.m4s",
			Bandwidth: 7_000_000,
			CodecID:   13,
			Codecs:    "av01",
			Width:     1920,
			Height:    1080,
		},
	}
	data.Dash.Audio = []rawDashAudio{{BaseURL: "https://audio.example.com/a.m4s", Bandwidth: 200_000}}

	streams := streamsFromPlayURLData(data, 10)

	assert.Len(t, streams, 1)
	assert.Equal(t, 80, streams[0].Quality)
	assert.Equal(t, 13, streams[0].CodecID)
	assert.Equal(t, "https://video.example.com/80-av1.m4s", streams[0].VideoURL)
	assert.Equal(t, int64(9_000_000), streams[0].Size)
	assert.Equal(t, 2, streams[0].DRMTechType)
}

func TestBuildQualityNameFallbacks(t *testing.T) {
	tests := []struct {
		name           string
		quality        int
		supportFormats []supportFormatEntry
		acceptDesc     string
		want           string
	}{
		{
			name:           "support format description",
			quality:        120,
			supportFormats: []supportFormatEntry{{Quality: 120}},
			acceptDesc:     "4K 超清",
			want:           "4K 超清",
		},
		{
			name:    "fallback map",
			quality: 80,
			want:    "1080P",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildQualityName(tt.quality, tt.supportFormats, tt.acceptDesc)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCollectDownloadURLsPrioritizesBilibiliCDN(t *testing.T) {
	t.Run("sorts bilibili media CDNs by tier while keeping relative order within tier", func(t *testing.T) {
		urls := collectDownloadURLs(
			"https://xy111.mcdn.bilivideo.cn:4483/video.m4s",
			[]string{
				"https://edge.szbdyd.com/video.m4s",
				"https://cn-hbwh-cm-01-01.bilivideo.com:4480/video.m4s",
				"https://mirror.example.net/video.m4s",
				"https://cn-sh-fx-01.bilivideo.com/video.m4s",
				"https://upos-sz-mirrorcos.bilivideo.com/video.m4s",
				"https://upos-sz-mirrorali.bilivideo.com/video.m4s",
				"https://cn-bj-cc-01.acgvideo.com/video.m4s",
			},
		)

		assert.Equal(t, []string{
			"https://upos-sz-mirrorcos.bilivideo.com/video.m4s",
			"https://upos-sz-mirrorali.bilivideo.com/video.m4s",
			"https://cn-sh-fx-01.bilivideo.com/video.m4s",
			"https://cn-bj-cc-01.acgvideo.com/video.m4s",
			"https://mirror.example.net/video.m4s",
			"https://xy111.mcdn.bilivideo.cn:4483/video.m4s",
			"https://edge.szbdyd.com/video.m4s",
			"https://cn-hbwh-cm-01-01.bilivideo.com:4480/video.m4s",
		}, urls)
	})

	t.Run("preserves original order when no bilibili CDN URL is present", func(t *testing.T) {
		urls := collectDownloadURLs(
			"http://127.0.0.1:18080/a.m4s",
			[]string{"https://cdn.example.com/b.m4s"},
		)
		assert.Equal(t, []string{
			"http://127.0.0.1:18080/a.m4s",
			"https://cdn.example.com/b.m4s",
		}, urls)
	})
}

func TestGetVideoInfoFollowsBangumiRedirectURL(t *testing.T) {
	var paths []string
	bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		paths = append(paths, req.URL.Path)
		switch req.URL.Path {
		case "/x/web-interface/view":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{
					"code": 0,
					"data": {
						"bvid": "BV1redirect",
						"aid": 1001,
						"title": "Bangumi via BV",
						"redirect_url": "https://www.bilibili.com/bangumi/play/ep789"
					}
				}`)),
				Request: req,
			}, nil
		case "/pgc/view/web/season":
			assert.Equal(t, "789", req.URL.Query().Get("ep_id"))
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{
					"code": 0,
					"result": {
						"season_id": 42,
						"season_title": "测试番剧",
						"episodes": [
							{"aid": 1001, "bvid": "BV1redirect", "cid": 555, "ep_id": 789, "title": "1", "long_title": "序章", "duration": 60000, "status": 2}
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
							"video": [{"id": 80, "baseUrl": "https://video.example.com/ep789.m4s", "bandwidth": 4000000, "codecid": 12}],
							"audio": [{"id": 30280, "baseUrl": "https://audio.example.com/ep789.m4s", "bandwidth": 128000}]
						}
					}
				}`)),
				Request: req,
			}, nil
		default:
			t.Fatalf("unexpected request path: %s", req.URL.Path)
			return nil, nil
		}
	}))

	video, err := bd.GetVideoInfo("BV1redirect")
	require.NoError(t, err)
	assert.True(t, video.IsBangumi)
	assert.Equal(t, int64(789), video.EpID)
	assert.Equal(t, "测试番剧", video.Title)
	require.Len(t, video.Streams, 1)
	assert.Equal(t, "https://video.example.com/ep789.m4s", video.Streams[0].VideoURL)
	assert.Equal(t, []string{"/x/web-interface/view", "/pgc/view/web/season", "/pgc/player/web/playurl"}, paths)
}

func TestStreamsFromPlayURLDataFallsBackToDolbyAndFLACAudio(t *testing.T) {
	t.Run("falls back to dolby audio when standard audio has no usable URL", func(t *testing.T) {
		raw := `{
			"accept_quality": [80],
			"accept_description": ["1080P"],
			"dash": {
				"video": [{"id": 80, "baseUrl": "https://video.example.com/v.m4s", "bandwidth": 1000000, "codecid": 7}],
				"audio": [{"id": 30280, "baseUrl": "", "bandwidth": 128000}],
				"dolby": {"audio": [{"id": 30250, "base_url": "https://audio.example.com/dolby.m4s", "bandwidth": 384000}]}
			}
		}`
		var data playURLData
		require.NoError(t, json.Unmarshal([]byte(raw), &data))

		streams := streamsFromPlayURLData(data, 10)
		require.Len(t, streams, 1)
		assert.Equal(t, "https://audio.example.com/dolby.m4s", streams[0].AudioURL)
	})

	t.Run("falls back to single-object flac audio", func(t *testing.T) {
		raw := `{
			"accept_quality": [80],
			"accept_description": ["1080P"],
			"dash": {
				"video": [{"id": 80, "baseUrl": "https://video.example.com/v.m4s", "bandwidth": 1000000, "codecid": 7}],
				"flac": {"audio": {"id": 30251, "baseUrl": "https://audio.example.com/flac-obj.m4s", "bandwidth": 900000}}
			}
		}`
		var data playURLData
		require.NoError(t, json.Unmarshal([]byte(raw), &data))

		streams := streamsFromPlayURLData(data, 10)
		require.Len(t, streams, 1)
		assert.Equal(t, "https://audio.example.com/flac-obj.m4s", streams[0].AudioURL)
	})

	t.Run("falls back to array flac audio", func(t *testing.T) {
		raw := `{
			"accept_quality": [80],
			"accept_description": ["1080P"],
			"dash": {
				"video": [{"id": 80, "baseUrl": "https://video.example.com/v.m4s", "bandwidth": 1000000, "codecid": 7}],
				"flac": {"audio": [
					{"id": 30251, "baseUrl": "https://audio.example.com/flac-low.m4s", "bandwidth": 500000},
					{"id": 30251, "baseUrl": "https://audio.example.com/flac-high.m4s", "bandwidth": 960000}
				]}
			}
		}`
		var data playURLData
		require.NoError(t, json.Unmarshal([]byte(raw), &data))

		streams := streamsFromPlayURLData(data, 10)
		require.Len(t, streams, 1)
		assert.Equal(t, "https://audio.example.com/flac-high.m4s", streams[0].AudioURL)
	})
}

func TestDoAPIJSONRetriesOnRiskControlWithEphemeralBuvid(t *testing.T) {
	t.Run("retries HTTP 412 with spi buvid and caches for subsequent calls", func(t *testing.T) {
		var spiCalls atomic.Int32
		var viewCalls atomic.Int32
		bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/x/frontend/finger/spi":
				spiCalls.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"b_3":"B3-TOKEN","b_4":"B4-TOKEN"}}`)),
					Request:    req,
				}, nil
			case "/x/web-interface/view":
				viewCalls.Add(1)
				if !strings.Contains(req.Header.Get("Cookie"), "buvid3=B3-TOKEN") {
					return &http.Response{
						StatusCode: http.StatusPreconditionFailed,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader("")),
						Request:    req,
					}, nil
				}
				assert.Contains(t, req.Header.Get("Cookie"), "buvid4=B4-TOKEN")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"bvid":"BV1test","aid":1,"title":"ok","cid":2,"duration":10}}`)),
					Request:    req,
				}, nil
			default:
				t.Fatalf("unexpected path: %s", req.URL.Path)
				return nil, nil
			}
		}))

		video, err := bd.GetVideoInfoWithParts("BV1test")
		require.NoError(t, err)
		assert.Equal(t, "ok", video.Title)
		assert.Equal(t, int32(1), spiCalls.Load())
		assert.Equal(t, int32(2), viewCalls.Load())

		// Second call reuses cached buvid immediately with no extra spi call.
		_, err = bd.GetVideoInfoWithParts("BV1test")
		require.NoError(t, err)
		assert.Equal(t, int32(1), spiCalls.Load())
		assert.Equal(t, int32(3), viewCalls.Load())
	})

	for _, riskCode := range []int{-412, -352} {
		t.Run("retries JSON business risk control", func(t *testing.T) {
			var spiCalls atomic.Int32
			bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/x/frontend/finger/spi" {
					spiCalls.Add(1)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"b_3":"B3-BIZ"}}`)),
						Request:    req,
					}, nil
				}
				if !strings.Contains(req.Header.Get("Cookie"), "buvid3=B3-BIZ") {
					body, _ := json.Marshal(map[string]any{"code": riskCode, "message": "risk"})
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(string(body))),
						Request:    req,
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"bvid":"BV1ok","aid":1,"title":"recovered","cid":2,"duration":10}}`)),
					Request:    req,
				}, nil
			}))

			video, err := bd.GetVideoInfoWithParts("BV1ok")
			require.NoError(t, err)
			assert.Equal(t, "recovered", video.Title)
			assert.Equal(t, int32(1), spiCalls.Load())
		})
	}

	t.Run("concurrent 412 callers share one in-flight spi fetch", func(t *testing.T) {
		var spiCalls atomic.Int32
		spiStarted := make(chan struct{})
		releaseSPI := make(chan struct{})
		bothHit412 := make(chan struct{}, 2)

		bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/x/frontend/finger/spi" {
				if spiCalls.Add(1) == 1 {
					close(spiStarted)
					<-releaseSPI
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"b_3":"B3-SHARED"}}`)),
					Request:    req,
				}, nil
			}
			if !strings.Contains(req.Header.Get("Cookie"), "buvid3=B3-SHARED") {
				bothHit412 <- struct{}{}
				return &http.Response{
					StatusCode: http.StatusPreconditionFailed,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    req,
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"code":0}`)),
				Request:    req,
			}, nil
		}))

		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := 0; i < 2; i++ {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = bd.doAPIJSON(context.Background(), "https://api.bilibili.com/x/web-interface/view?bvid=BV1shared", "")
			}()
		}
		<-spiStarted
		<-bothHit412
		<-bothHit412
		close(releaseSPI)
		wg.Wait()

		require.NoError(t, errs[0])
		require.NoError(t, errs[1])
		assert.Equal(t, int32(1), spiCalls.Load())
	})
}
