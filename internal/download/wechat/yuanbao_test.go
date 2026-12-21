package wechat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExtractWechatShareShortID(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		wantID string
		wantOK bool
	}{
		{
			name:   "direct weixin.qq.com sph url",
			input:  "https://weixin.qq.com/sph/AbCdEf12345",
			wantID: "AbCdEf12345",
			wantOK: true,
		},
		{
			name:   "weixin.qq.com sph url with query",
			input:  "https://weixin.qq.com/sph/XyZ_987-12?from=singlemessage",
			wantID: "XyZ_987-12",
			wantOK: true,
		},
		{
			name:   "finder-preview sph url",
			input:  "https://channels.weixin.qq.com/finder-preview/pages/sph?foo=1&id=PreviewId_42&bar=2",
			wantID: "PreviewId_42",
			wantOK: true,
		},
		{
			name:   "Chinese share text with trailing punctuation",
			input:  "我发现了一个超好看的视频：https://weixin.qq.com/sph/ShareID888，快来微信视频号看看！",
			wantID: "ShareID888",
			wantOK: true,
		},
		{
			name:   "Chinese brackets around finder-preview url",
			input:  "【视频号】https://channels.weixin.qq.com/finder-preview/pages/sph?id=BracketID99）点击打开",
			wantID: "BracketID99",
			wantOK: true,
		},
		{
			name:   "non-wechat url rejected",
			input:  "https://www.bilibili.com/video/BV1xx411c7mD",
			wantOK: false,
		},
		{
			name:   "empty input rejected",
			input:  "   ",
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, ok := ExtractWechatShareShortID(tc.input)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantID, id)
		})
	}
}

func TestYuanbaoClient_AnonymousPreview(t *testing.T) {
	var gotCookie string
	var gotBody map[string]any

	channelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/finder-preview/api/feed/get_feed_info", r.URL.Path)
		gotCookie = r.Header.Get("Cookie")
		require.NoError(t, json.NewDecoder(r.Body).Decode(&gotBody))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"errCode": 0,
			"data": {
				"feedInfo": {
					"exportId": "exp_anon_1",
					"description": "匿名预览视频标题",
					"coverUrl": "https://img.example/cover.jpg",
					"createTime": 1734000000,
					"likeCount": 120,
					"commentCount": 15,
					"favCount": 30,
					"forwardCount": 9,
					"mediaType": 4
				},
				"authorInfo": {
					"nickname": "示例作者",
					"headImgUrl": "https://img.example/avatar.jpg"
				}
			}
		}`))
	}))
	defer channelsSrv.Close()

	client := NewYuanbaoClient(channelsSrv.Client())
	client.channelsBaseURL = channelsSrv.URL
	client.minParseInterval = 0

	info, err := client.ParseShareLink(context.Background(), "https://weixin.qq.com/sph/AnonShort1", "")
	require.NoError(t, err)
	require.Empty(t, gotCookie)
	require.Equal(t, "AnonShort1", gotBody["shortUri"])
	require.Equal(t, "AnonShort1", info.ShortID)
	require.Equal(t, "exp_anon_1", info.ExportID)
	require.Equal(t, "匿名预览视频标题", info.Title)
	require.Equal(t, "示例作者", info.Author)
	require.Equal(t, "https://img.example/avatar.jpg", info.AuthorAvatar)
	require.Equal(t, "https://img.example/cover.jpg", info.CoverURL)
	require.Equal(t, int64(120), info.LikeCount)
	require.Equal(t, int64(15), info.CommentCount)
	require.Equal(t, int64(30), info.FavCount)
	require.Equal(t, int64(9), info.ForwardCount)
	require.True(t, info.RequiresLogin)
	require.False(t, info.AuthExpired)
	require.Empty(t, info.Videos)
}

func TestYuanbaoClient_TwoStepVideoAndNoCookieInStep2(t *testing.T) {
	var step1Cookie, step1Origin, step1Source string
	var step2Cookie, step2Referer, step2Rid string
	var step2Body map[string]any

	yuanbaoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/weixin/get_parse_result", r.URL.Path)
		step1Cookie = r.Header.Get("Cookie")
		step1Origin = r.Header.Get("Origin")
		step1Source = r.Header.Get("x-source")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"code": 0,
			"data": {
				"playable_url": "https://channels.weixin.qq.com/finder-preview/pages/feed?token=temp_tok_999&eid=export_abc_123",
				"wx_export_id": "export_abc_123"
			}
		}`))
	}))
	defer yuanbaoSrv.Close()

	channelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/finder-preview/api/feed/get_feed_info", r.URL.Path)
		step2Cookie = r.Header.Get("Cookie")
		step2Referer = r.Header.Get("Referer")
		step2Rid = r.URL.Query().Get("_rid")
		require.NoError(t, json.NewDecoder(r.Body).Decode(&step2Body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"errCode": 0,
			"data": {
				"feedInfo": {
					"exportId": "export_abc_123",
					"description": "双步解析高清视频",
					"coverUrl": "https://cdn.example/cover.jpg",
					"publishTime": 1734500000,
					"likeCount": "500",
					"commentCount": 25,
					"favCount": 80,
					"forwardCount": 12,
					"mediaType": 4,
					"h264VideoInfo": {
						"videoUrl": "https://finder.video.qq.com/251/h264.mp4",
						"width": 1080,
						"height": 1920,
						"durationMs": 45000,
						"fileSize": 18874368
					},
					"h265VideoInfo": {
						"videoUrl": "https://finder.video.qq.com/251/h265.mp4",
						"width": 1080,
						"height": 1920,
						"durationMs": 45000,
						"fileSize": 12582912
					},
					"videoUrl": "https://finder.video.qq.com/251/h264.mp4",
					"bgmInfo": {
						"title": "背景音乐",
						"author": "作曲家",
						"bgmUrl": "https://cdn.example/bgm.m4a"
					}
				},
				"authorInfo": {
					"nickname": "视频创作者",
					"headImgUrl": "https://cdn.example/head.jpg"
				}
			}
		}`))
	}))
	defer channelsSrv.Close()

	client := NewYuanbaoClient(yuanbaoSrv.Client())
	client.yuanbaoBaseURL = yuanbaoSrv.URL
	client.channelsBaseURL = channelsSrv.URL
	client.minParseInterval = 0

	cookie := "hy_user=u_secret; hy_token=t_secret; hy_source=web"
	info, err := client.ParseShareLink(context.Background(), "快来看 https://weixin.qq.com/sph/ShortVid777！", cookie)
	require.NoError(t, err)

	// Step 1 headers verified
	require.Equal(t, cookie, step1Cookie)
	require.Equal(t, "https://yuanbao.tencent.com", step1Origin)
	require.Equal(t, "web", step1Source)

	// Step 2 MUST NEVER carry Yuanbao Cookie header
	require.Empty(t, step2Cookie, "Step 2 must not send Yuanbao Cookie to channels.weixin.qq.com")
	require.Equal(t, "https://channels.weixin.qq.com/finder-preview/pages/feed?token=temp_tok_999&eid=export_abc_123", step2Referer)
	require.NotEmpty(t, step2Rid)
	require.Equal(t, "export_abc_123", step2Body["exportId"])
	baseReq, ok := step2Body["baseReq"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "temp_tok_999", baseReq["generalToken"])

	// Result fields verified (including deduplication of duplicate videoUrl)
	require.False(t, info.RequiresLogin)
	require.False(t, info.AuthExpired)
	require.Equal(t, "ShortVid777", info.ShortID)
	require.Equal(t, "export_abc_123", info.ExportID)
	require.Equal(t, int64(500), info.LikeCount)
	require.Len(t, info.Videos, 2)
	require.Equal(t, "h264", info.Videos[0].Codec)
	require.Equal(t, "H.264 高清 (兼容优先)", info.Videos[0].Label)
	require.Equal(t, "https://finder.video.qq.com/251/h264.mp4", info.Videos[0].URL)
	require.Equal(t, int64(18874368), info.Videos[0].SizeBytes)
	require.Equal(t, "h265", info.Videos[1].Codec)
	require.Equal(t, "H.265 高清 (体积更小)", info.Videos[1].Label)
	require.Equal(t, "https://finder.video.qq.com/251/h265.mp4", info.Videos[1].URL)
	require.NotNil(t, info.BGM)
	require.Equal(t, "背景音乐", info.BGM.Title)
	require.Equal(t, "作曲家", info.BGM.Author)
	require.Equal(t, "https://cdn.example/bgm.m4a", info.BGM.URL)
}

func TestYuanbaoClient_ImagePostParsing(t *testing.T) {
	yuanbaoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{"playable_url":"https://channels.weixin.qq.com/finder-preview/pages/feed?token=tk1&eid=eid_img"}}`))
	}))
	defer yuanbaoSrv.Close()

	channelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"errCode": 0,
			"data": {
				"feedInfo": {
					"exportId": "eid_img",
					"description": "图文集分享",
					"mediaType": 2,
					"picInfo": [
						{"url": "https://img.example/1.jpg", "width": 1080, "height": 1440},
						{"url": "https://img.example/2.jpg", "width": 1080, "height": 1440}
					],
					"bgmInfo": {
						"songName": "图集配乐",
						"singer": "歌手A",
						"bgmUrl": "https://cdn.example/album.m4a"
					}
				},
				"authorInfo": {"nickname": "图文作者"}
			}
		}`))
	}))
	defer channelsSrv.Close()

	client := NewYuanbaoClient(yuanbaoSrv.Client())
	client.yuanbaoBaseURL = yuanbaoSrv.URL
	client.channelsBaseURL = channelsSrv.URL
	client.minParseInterval = 0

	info, err := client.ParseShareLink(context.Background(), "https://weixin.qq.com/sph/ImgPost1", "hy_user=u; hy_token=t; hy_source=web")
	require.NoError(t, err)
	require.False(t, info.RequiresLogin)
	require.Equal(t, 2, info.MediaType)
	require.Len(t, info.Images, 2)
	require.Equal(t, 0, info.Images[0].Index)
	require.Equal(t, "https://img.example/1.jpg", info.Images[0].URL)
	require.Equal(t, 1, info.Images[1].Index)
	require.Equal(t, "https://img.example/1.jpg", info.CoverURL)
	require.NotNil(t, info.BGM)
	require.Equal(t, "https://cdn.example/album.m4a", info.BGM.URL)
}

func TestYuanbaoClient_AuthExpiredDetection(t *testing.T) {
	cases := []struct {
		name       string
		statusCode int
		body       string
	}{
		{name: "HTTP 401", statusCode: http.StatusUnauthorized, body: `{"msg":"unauthorized"}`},
		{name: "HTTP 403", statusCode: http.StatusForbidden, body: `{"msg":"forbidden"}`},
		{name: "JSON code 20000", statusCode: http.StatusOK, body: `{"code":20000,"msg":"not logged in"}`},
		{name: "JSON ret 401", statusCode: http.StatusOK, body: `{"ret":401,"msg":"expired"}`},
		{name: "JSON errCode 1001", statusCode: http.StatusOK, body: `{"errCode":1001,"msg":"auth fail"}`},
		{name: "JSON code string 20036", statusCode: http.StatusOK, body: `{"code":"20036","msg":"session invalid"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name+"_preview_fallback", func(t *testing.T) {
			yuanbaoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer yuanbaoSrv.Close()

			channelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"errCode":0,"data":{"feedInfo":{"exportId":"e1","description":"过期预览"},"authorInfo":{"nickname":"作者"}}}`))
			}))
			defer channelsSrv.Close()

			client := NewYuanbaoClient(yuanbaoSrv.Client())
			client.yuanbaoBaseURL = yuanbaoSrv.URL
			client.channelsBaseURL = channelsSrv.URL
			client.minParseInterval = 0

			info, err := client.ParseShareLink(context.Background(), "https://weixin.qq.com/sph/ExpID1", "hy_user=u; hy_token=t; hy_source=web")
			require.NoError(t, err)
			require.True(t, info.RequiresLogin)
			require.True(t, info.AuthExpired)
			require.Equal(t, "过期预览", info.Title)
		})

		t.Run(tc.name+"_preview_unavailable_returns_sentinel", func(t *testing.T) {
			yuanbaoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer yuanbaoSrv.Close()

			channelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer channelsSrv.Close()

			client := NewYuanbaoClient(yuanbaoSrv.Client())
			client.yuanbaoBaseURL = yuanbaoSrv.URL
			client.channelsBaseURL = channelsSrv.URL
			client.minParseInterval = 0

			info, err := client.ParseShareLink(context.Background(), "https://weixin.qq.com/sph/ExpID2", "hy_user=u; hy_token=t; hy_source=web")
			require.Nil(t, info)
			require.True(t, IsAuthExpiredError(err))
		})
	}
}

func TestYuanbaoClient_RateLimiterSerialAndContextCancel(t *testing.T) {
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var timestampsMu sync.Mutex
	var timestamps []time.Time

	yuanbaoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		timestampsMu.Lock()
		timestamps = append(timestamps, time.Now())
		timestampsMu.Unlock()
		time.Sleep(15 * time.Millisecond)
		inFlight.Add(-1)
		_, _ = w.Write([]byte(`{"code":0,"data":{"playable_url":"https://channels.weixin.qq.com/finder-preview/pages/feed?token=tk&eid=eid1"}}`))
	}))
	defer yuanbaoSrv.Close()

	channelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"errCode":0,"data":{"feedInfo":{"exportId":"eid1","description":"ok","videoUrl":"https://finder.video.qq.com/a.mp4"}}}`))
	}))
	defer channelsSrv.Close()

	client := NewYuanbaoClient(yuanbaoSrv.Client())
	client.yuanbaoBaseURL = yuanbaoSrv.URL
	client.channelsBaseURL = channelsSrv.URL
	client.minParseInterval = 80 * time.Millisecond

	var wg sync.WaitGroup
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer wg.Done()
			_, err := client.ParseShareLink(context.Background(), "https://weixin.qq.com/sph/RateID1", "hy_user=u; hy_token=t; hy_source=web")
			require.NoError(t, err)
		}()
	}
	wg.Wait()

	require.Equal(t, int32(1), maxInFlight.Load(), "Step 1 calls must be strictly serialized")
	require.Len(t, timestamps, 2)
	require.GreaterOrEqual(t, timestamps[1].Sub(timestamps[0]), 65*time.Millisecond)

	// Next call with a long rate-limit interval must honor context cancellation immediately.
	client.minParseInterval = 10 * time.Second
	cancelCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := client.ParseShareLink(cancelCtx, "https://weixin.qq.com/sph/RateID2", "hy_user=u; hy_token=t; hy_source=web")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), time.Second)
}

func TestYuanbaoClient_EngagementFmtNestedErrMsgHeadersFallbackProbeAndDuration(t *testing.T) {
	// 1. Engagement *CountFmt parsing + preserved raw strings + location + dynamicExportId + musicInfo + Step1 headers/fallback + bounded parallel size probe.
	var probeH264Cookie, probeH264Range, probeH264Ref string
	var probeH265Range string
	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/h264.mp4":
			probeH264Cookie = r.Header.Get("Cookie")
			probeH264Range = r.Header.Get("Range")
			probeH264Ref = r.Header.Get("Referer")
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Range", "bytes 0-0/18874368")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("x"))
		case "/h265.mp4":
			probeH265Range = r.Header.Get("Range")
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Range", "bytes 0-0/11534336")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("x"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cdnSrv.Close()

	var step1XReqWith, step1XID, step1TUserID string
	var step2Cookie, step2XID, step2TUserID, step2Referer, step2Rid string

	yuanbaoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step1XReqWith = r.Header.Get("X-Requested-With")
		step1XID = r.Header.Get("X-Id")
		step1TUserID = r.Header.Get("T-Userid")
		// Non-channels host in playable_url must NOT be accepted as Step 2 Referer.
		_, _ = w.Write([]byte(`{
			"code": 0,
			"data": {
				"playable_url": "https://evil.example/feed?token=tok_fb&eid=eid_step1",
				"author": "Step1作者",
				"author_icon": "https://cdn.example/step1_icon.jpg",
				"cover_url": "https://cdn.example/step1_cover.jpg",
				"desc": "Step1回退标题\n第二行"
			}
		}`))
	}))
	defer yuanbaoSrv.Close()

	channelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step2Cookie = r.Header.Get("Cookie")
		step2XID = r.Header.Get("X-Id")
		step2TUserID = r.Header.Get("T-Userid")
		step2Referer = r.Header.Get("Referer")
		step2Rid = r.URL.Query().Get("_rid")
		_, _ = w.Write([]byte(`{
			"errCode": 0,
			"data": {
				"errMsg": {"type": 0},
				"feedInfo": {
					"likeCountFmt": "1.2万",
					"commentCountFmt": "96",
					"favCountFmt": "10万+",
					"forwardCountFmt": "1.3亿",
					"duration": 45,
					"mediaType": 4,
					"jumpInfo": {"wording": "北京市 · 朝阳区"},
					"sceneInfo": {"dynamicExportId": "dyn_exp_999"},
					"h264VideoInfo": {"videoUrl": "` + cdnSrv.URL + `/h264.mp4"},
					"h265VideoInfo": {"videoUrl": "` + cdnSrv.URL + `/h265.mp4"},
					"musicInfo": {
						"songName": "流媒体配乐",
						"artist": "音乐人",
						"mediaStreamingUrl": "https://cdn.example/stream_bgm.m4a"
					}
				}
			}
		}`))
	}))
	defer channelsSrv.Close()

	client := NewYuanbaoClient(yuanbaoSrv.Client())
	client.yuanbaoBaseURL = yuanbaoSrv.URL
	client.channelsBaseURL = channelsSrv.URL
	client.minParseInterval = 0
	client.allowLoopbackProbe = true
	client.now = func() time.Time { return time.Unix(0x67676767, 0) }

	info, err := client.ParseShareLink(context.Background(), "https://weixin.qq.com/sph/FmtID123", "hy_user=u_99887766; hy_token=tok_secret; hy_source=web")
	require.NoError(t, err)

	// Step 1 headers sent ONLY on Step 1.
	require.Equal(t, "XMLHttpRequest", step1XReqWith)
	require.Equal(t, "u_99887766", step1XID)
	require.Equal(t, "u_99887766", step1TUserID)
	require.Empty(t, step2Cookie)
	require.Empty(t, step2XID)
	require.Empty(t, step2TUserID)

	// Step 2 Referer falls back when playable_url host is not channels.weixin.qq.com.
	require.Equal(t, "https://channels.weixin.qq.com/finder-preview/pages/feed", step2Referer)
	require.Regexp(t, `^67676767-[0-9a-f]{8}$`, step2Rid)

	// Step 1 fallback metadata populated when Step 2 omitted them.
	require.Equal(t, "Step1回退标题 第二行", info.Title)
	require.Equal(t, "Step1作者", info.Author)
	require.Equal(t, "https://cdn.example/step1_icon.jpg", info.AuthorAvatar)
	require.Equal(t, "https://cdn.example/step1_cover.jpg", info.CoverURL)
	require.Equal(t, "dyn_exp_999", info.ExportID)
	require.Equal(t, "北京市 · 朝阳区", info.Location)

	// Engagement *CountFmt parsed & preserved.
	require.Equal(t, int64(12000), info.LikeCount)
	require.Equal(t, "1.2万", info.LikeCountFmt)
	require.Equal(t, int64(96), info.CommentCount)
	require.Equal(t, "96", info.CommentCountFmt)
	require.Equal(t, int64(100000), info.FavCount)
	require.Equal(t, "10万+", info.FavCountFmt)
	require.Equal(t, int64(130000000), info.ForwardCount)
	require.Equal(t, "1.3亿", info.ForwardCountFmt)

	// Second-scale duration converted to ms, parallel size probes populated SizeBytes.
	require.Len(t, info.Videos, 2)
	require.Equal(t, int64(45000), info.Videos[0].DurationMs)
	require.Equal(t, int64(18874368), info.Videos[0].SizeBytes)
	require.Equal(t, int64(11534336), info.Videos[1].SizeBytes)
	require.Empty(t, probeH264Cookie)
	require.Equal(t, "bytes=0-0", probeH264Range)
	require.Equal(t, "bytes=0-0", probeH265Range)
	require.Equal(t, "https://channels.weixin.qq.com/", probeH264Ref)

	// BGM from musicInfo.mediaStreamingUrl.
	require.NotNil(t, info.BGM)
	require.Equal(t, "流媒体配乐", info.BGM.Title)
	require.Equal(t, "音乐人", info.BGM.Author)
	require.Equal(t, "https://cdn.example/stream_bgm.m4a", info.BGM.URL)
}

func TestYuanbaoClient_DataErrMsgAndNestedErrorCodeAndMaskUserID(t *testing.T) {
	// Nested data.errMsg object with type != 0 returns real unavailability error (not RequiresLogin=true).
	_, err := parseFinderPreviewResponse([]byte(`{
		"errCode": 0,
		"data": {
			"errMsg": {
				"type": 2,
				"title": "内容不可查看",
				"content": "该视频已被作者删除<br/>请返回&amp;重试"
			},
			"feedInfo": {}
		}
	}`), "DelShort1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "内容不可查看")
	require.Contains(t, err.Error(), "该视频已被作者删除 请返回&重试")
	require.NotContains(t, err.Error(), "<br")

	// Nested error.code triggers auth expired detection.
	yuanbaoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"error":{"code":20036,"message":"session expired"}}`))
	}))
	defer yuanbaoSrv.Close()
	channelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer channelsSrv.Close()

	client := NewYuanbaoClient(yuanbaoSrv.Client())
	client.yuanbaoBaseURL = yuanbaoSrv.URL
	client.channelsBaseURL = channelsSrv.URL
	client.minParseInterval = 0

	_, err = client.ParseShareLink(context.Background(), "https://weixin.qq.com/sph/NestedErr1", "hy_user=u1; hy_token=t1")
	require.True(t, IsAuthExpiredError(err))

	// parseChineseCountFmt & parseDurationMs unit cases.
	require.Equal(t, int64(1234), parseChineseCountFmt("1,234"))
	require.Equal(t, int64(15000), parseChineseCountFmt("1.5万+"))
	require.Equal(t, int64(12500), parseDurationMs(nil, 12.5, nil))
	require.Equal(t, int64(180000), parseDurationMs(nil, 180000, nil))
	require.Equal(t, int64(60000), parseDurationMs(nil, nil, 60))

	// MaskYuanbaoUserID never exposes full user ID or hy_token.
	require.Equal(t, "***5678", MaskYuanbaoUserID("hy_user=user_12345678; hy_token=secret_tok_9999; hy_source=web"))
	require.Equal(t, "***", MaskYuanbaoUserID("hy_user=ab12; hy_token=secret"))
	require.Equal(t, "", MaskYuanbaoUserID("hy_token=only_token"))
}
