package wechat

import "testing"

func TestParseVideoPayload_NewFormat(t *testing.T) {
	data := []byte(`{
		"id":"vid1",
		"media":[{"url":"https://finder.video.qq.com/123/stodownload","urlToken":"?encfilekey=key123&m=mmm","coverUrl":"https://example.com/cover.jpg","fileSize":"456","decodeKey":"0x10","mediaType":4,"spec":[{"fileFormat":"mp4","durationMs":1000,"width":720,"height":1280}]}],
		"description":"  title from desc  ",
		"contact":{"nickname":"nick","head_url":"https://example.com/avatar.jpg"},
		"pageKey":"pk",
		"href":"https://channels.weixin.qq.com/abc",
		"ts":123,
		"source":"injector"
	}`)

	info, err := ParseVideoPayload(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if info.ID != "vid1" {
		t.Fatalf("expected id=vid1, got %q", info.ID)
	}
	if info.URL != "https://finder.video.qq.com/123/stodownload?encfilekey=key123&m=mmm" {
		t.Fatalf("unexpected url: %q", info.URL)
	}
	if info.Title != "title from desc" {
		t.Fatalf("unexpected title: %q", info.Title)
	}
	if info.Author != "nick" {
		t.Fatalf("unexpected author: %q", info.Author)
	}
	if info.FileSize != 456 {
		t.Fatalf("unexpected fileSize: %v", info.FileSize)
	}
	if len(info.FileFormats) != 1 || info.FileFormats[0] != "mp4" {
		t.Fatalf("unexpected formats: %+v", info.FileFormats)
	}
	if info.Duration != 1000 || info.Width != 720 || info.Height != 1280 {
		t.Fatalf("unexpected spec summary: duration=%d width=%d height=%d", info.Duration, info.Width, info.Height)
	}
}

func TestParseVideoPayload_FallsBackToWxProfile(t *testing.T) {
	data := []byte(`{
		"type":"media",
		"title":"t",
		"coverUrl":"https://example.com/cover.jpg",
		"url":"https://example.com/video.mp4",
		"size":123,
		"key":"123",
		"id":"profile1",
		"fileFormat":["mp4"]
	}`)

	info, err := ParseVideoPayload(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if info.ID != "profile1" {
		t.Fatalf("expected id=profile1, got %q", info.ID)
	}
	if info.URL != "https://example.com/video.mp4" {
		t.Fatalf("unexpected url: %q", info.URL)
	}
	if info.Title != "t" {
		t.Fatalf("unexpected title: %q", info.Title)
	}
	if len(info.FileFormats) != 1 || info.FileFormats[0] != "mp4" {
		t.Fatalf("unexpected formats: %+v", info.FileFormats)
	}
}

func TestParseVideoPayload_EmptyMediaErrors(t *testing.T) {
	_, err := ParseVideoPayload([]byte(`{"media":[]}`))
	if err == nil {
		t.Fatal("expected error for empty media")
	}
}

func TestParseVideoPayload_SpecMetadataAndCarouselImages(t *testing.T) {
	videoJSON := []byte(`{
		"id":"vid_spec",
		"media":[{
			"url":"https://finder.video.qq.com/251/stodownload",
			"urlToken":"?encfilekey=k1&m=m1",
			"mediaType":4,
			"spec":[
				{"fileFormat":"xWT111","durationMs":30000,"width":1080,"height":1920,"fileSize":"44354764","bitRate":8500000,"codingFormat":"h265"},
				{"fileFormat":"xWT112","durationMs":30000,"width":720,"height":1280,"fileSize":20971520,"bitRate":"4200000","codingFormat":"h264"}
			]
		}],
		"description":"spec test"
	}`)

	info, err := ParseVideoPayload(videoJSON)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(info.Specs) != 2 {
		t.Fatalf("expected 2 specs, got %d", len(info.Specs))
	}
	if info.Specs[0].FileSize != 44354764 || info.Specs[0].BitRate != 8500000 || info.Specs[0].CodingFormat != "h265" {
		t.Fatalf("unexpected spec[0]: %+v", info.Specs[0])
	}
	if info.Specs[1].FileSize != 20971520 || info.Specs[1].BitRate != 4200000 || info.Specs[1].CodingFormat != "h264" {
		t.Fatalf("unexpected spec[1]: %+v", info.Specs[1])
	}

	carouselJSON := []byte(`{
		"id":"img_post_1",
		"mediaType":2,
		"media":[
			{"url":"https://shmmsns.qpic.cn/mmsns/pic1","urlToken":"?t=1","mediaType":2},
			{"url":"https://shmmsns.qpic.cn/mmsns/pic2","urlToken":"?t=2","mediaType":2},
			{"url":"https://shmmsns.qpic.cn/mmsns/pic3","urlToken":"","mediaType":2}
		],
		"description":"图文轮播\n第二行"
	}`)
	imgInfo, err := ParseVideoPayload(carouselJSON)
	if err != nil {
		t.Fatalf("unexpected carousel parse error: %v", err)
	}
	if imgInfo.MediaType != 2 {
		t.Fatalf("expected mediaType 2, got %d", imgInfo.MediaType)
	}
	if imgInfo.Title != "图文轮播 第二行" {
		t.Fatalf("expected normalized single-line title, got %q", imgInfo.Title)
	}
	if len(imgInfo.Images) != 3 {
		t.Fatalf("expected all 3 carousel images preserved, got %+v", imgInfo.Images)
	}
	if imgInfo.Images[1] != "https://shmmsns.qpic.cn/mmsns/pic2?t=2" {
		t.Fatalf("unexpected second image url: %q", imgInfo.Images[1])
	}
}

func TestParseVideoPayload_FloatDimsSnakeCaseRankingFallbacksAndLiveStreamGuard(t *testing.T) {
	// Float dimensions, snake_case aliases, duplicate formats, LevelOrder ranking,
	// media-level dims/duration/thumbUrl, camelCase contact.headUrl, fallback title & MITM BGM.
	payload := []byte(`{
		"id":"vid_rich_1",
		"media":[{
			"url":"https://finder.video.qq.com/251/stodownload",
			"urlToken":"?encfilekey=k2&m=m2",
			"thumbUrl":"https://cdn.example/thumb.jpg",
			"mediaType":4,
			"width":1080.0,
			"height":1920.0,
			"videoPlayLen":42,
			"spec":[
				{"file_format":"xWT_low","width":720.0,"height":1280.0,"duration_ms":42000,"coding_format":"h264","video_bitrate":1800,"level_order":300},
				{"fileFormat":"xWT_high","width":1080.0,"height":1920.0,"durationMs":42100,"codingFormat":"h265","videoBitrate":4200,"audioBitrate":128,"levelOrder":100,"vfps":60,"dynamicRangeType":1},
				{"fileFormat":"xWT_high","width":1080.0,"height":1920.0,"bitRate":538},
				{"fileFormat":"xWT_mid","width":1080.0,"height":1920.0,"durationMs":42100,"codingFormat":"h264","bitRate":350,"levelOrder":200}
			]
		}],
		"flowCardDesc":{"description":"卡片回退标题\n带换行 &amp; <b>标签</b>"},
		"followPostInfo":{"musicInfo":{"mediaStreamingUrl":"https://cdn.example/mitm_bgm.m4a"}},
		"contact":{"nickname":"作者A","headUrl":"https://cdn.example/camel_avatar.jpg"}
	}`)

	info, err := ParseVideoPayload(payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if info.Title != "卡片回退标题 带换行 & 标签" {
		t.Fatalf("unexpected fallback title: %q", info.Title)
	}
	if info.CoverURL != "https://cdn.example/thumb.jpg" {
		t.Fatalf("unexpected thumb fallback cover: %q", info.CoverURL)
	}
	if info.AuthorAvatar != "https://cdn.example/camel_avatar.jpg" {
		t.Fatalf("unexpected camelCase headUrl: %q", info.AuthorAvatar)
	}
	if info.BGMURL != "https://cdn.example/mitm_bgm.m4a" {
		t.Fatalf("unexpected MITM BGMURL: %q", info.BGMURL)
	}
	if len(info.Specs) != 3 {
		t.Fatalf("expected 3 deduplicated specs, got %d: %+v", len(info.Specs), info.Specs)
	}
	if info.Specs[0].FileFormat != "xWT_high" || info.Specs[1].FileFormat != "xWT_mid" || info.Specs[2].FileFormat != "xWT_low" {
		t.Fatalf("expected specs sorted best-first by LevelOrder, got %+v", info.Specs)
	}
	if info.Specs[0].BitRate != 538 || info.Specs[0].VideoBitrate != 4200 || info.Specs[0].VFPS != 60 {
		t.Fatalf("expected duplicate spec fields merged, got %+v", info.Specs[0])
	}
	best := PickBestWechatSpec(info.Specs)
	if best == nil || best.FileFormat != "xWT_high" {
		t.Fatalf("PickBestWechatSpec = %+v, want xWT_high", best)
	}

	// Media-level width/height/videoPlayLen fill metadata even when spec is empty.
	noSpec := []byte(`{
		"id":"vid_nospec",
		"media":[{"url":"https://finder.video.qq.com/251/stodownload","urlToken":"?encfilekey=k3","width":1920.0,"height":1080.0,"videoPlayLen":35,"mediaType":4}],
		"finderNewlifeDesc":{"richTextTitle":"新生活标题"}
	}`)
	noSpecInfo, err := ParseVideoPayload(noSpec)
	if err != nil {
		t.Fatalf("unexpected noSpec error: %v", err)
	}
	if noSpecInfo.Width != 1920 || noSpecInfo.Height != 1080 || noSpecInfo.Duration != 35000 || noSpecInfo.Title != "新生活标题" {
		t.Fatalf("unexpected noSpec metadata: %+v", noSpecInfo)
	}

	// mediaType == 9 (live stream) or liveInfo != nil must NOT be classified as image posts.
	livePayload := []byte(`{
		"id":"live_1",
		"mediaType":9,
		"liveInfo":{"liveId":"999"},
		"media":[{"url":"https://shmmsns.qpic.cn/mmsns/live_cover.jpg","mediaType":9}],
		"description":"直播间"
	}`)
	liveInfo, err := ParseVideoPayload(livePayload)
	if err != nil {
		t.Fatalf("unexpected live parse error: %v", err)
	}
	if liveInfo.MediaType == 2 || len(liveInfo.Images) > 0 {
		t.Fatalf("live stream must not be treated as image post: mediaType=%d images=%+v", liveInfo.MediaType, liveInfo.Images)
	}

	liveWithMediaType2 := []byte(`{
		"id":"live_2",
		"liveInfo":{"liveId":"1000"},
		"media":[{"url":"https://shmmsns.qpic.cn/mmsns/live_cover2.jpg","mediaType":2}],
		"description":"带liveInfo直播"
	}`)
	liveInfo2, err := ParseVideoPayload(liveWithMediaType2)
	if err != nil {
		t.Fatalf("unexpected live2 parse error: %v", err)
	}
	if liveInfo2.MediaType == 2 || len(liveInfo2.Images) > 0 {
		t.Fatalf("liveInfo payload must not be treated as image post: mediaType=%d images=%+v", liveInfo2.MediaType, liveInfo2.Images)
	}

	// ParseWxProfile picture normalizes to mediaType == 2.
	picProfile := []byte(`{"type":"picture","title":"图集","url":"https://shmmsns.qpic.cn/p1.jpg","images":["https://shmmsns.qpic.cn/p1.jpg","https://shmmsns.qpic.cn/p2.jpg"]}`)
	picInfo, err := ParseWxProfile(picProfile)
	if err != nil {
		t.Fatalf("unexpected ParseWxProfile picture error: %v", err)
	}
	if picInfo.MediaType != 2 || len(picInfo.Images) != 2 {
		t.Fatalf("expected ParseWxProfile picture to normalize mediaType=2, got type=%d images=%+v", picInfo.MediaType, picInfo.Images)
	}
}
