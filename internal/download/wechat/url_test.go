package wechat

import "testing"

func TestBuildFullURL(t *testing.T) {
	cases := []struct {
		base  string
		token string
		want  string
	}{
		{"https://example.com/v", "", "https://example.com/v"},
		{"https://example.com/v", "&a=1", "https://example.com/v?a=1"},
		{"https://example.com/v", "?a=1", "https://example.com/v?a=1"},
		{"https://example.com/v?x=1", "&a=1", "https://example.com/v?x=1&a=1"},
		{"https://example.com/v?x=1", "?a=1", "https://example.com/v?x=1&a=1"},
		{"https://example.com/v", "a=1", "https://example.com/v?a=1"},
		{"https://example.com/v?x=1", "a=1", "https://example.com/v?x=1&a=1"},
	}

	for _, tc := range cases {
		got := BuildFullURL(tc.base, tc.token)
		if got != tc.want {
			t.Fatalf("BuildFullURL(%q,%q) = %q, expected %q", tc.base, tc.token, got, tc.want)
		}
	}
}

func TestExtractStableURLParams(t *testing.T) {
	u := "https://finder.video.qq.com/123/stodownload?token=aaa&encfilekey=key123&m=mmm&svrbypass=bbb&svrnonce=ccc"
	got := ExtractStableURLParams(u)
	want := "encfilekey:key123:m:mmm"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}

	evil := "https://finder.video.qq.com.evil.example/123/stodownload?encfilekey=key123&m=mmm"
	if got := ExtractStableURLParams(evil); got != evil {
		t.Fatalf("lookalike host should be left unchanged, got %q", got)
	}
}

func TestCanonicalKeyForVideo(t *testing.T) {
	if got := CanonicalKeyForVideo(VideoInfo{ID: "id1", URL: "https://example.com/v"}); got != "id1" {
		t.Fatalf("expected id to win, got %q", got)
	}

	u := "https://finder.video.qq.com/123/stodownload?encfilekey=key123&m=mmm"
	if got := CanonicalKeyForVideo(VideoInfo{URL: u}); got != "encfilekey:key123:m:mmm" {
		t.Fatalf("unexpected canonical key: %q", got)
	}
}

func TestIsValidVODURL(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"", false},
		{"https://example.com/live.m3u8", false},
		{"https://finder.video.qq.com/123/stodownload?encfilekey=key123&m=mmm&startIdx=0", false},
		{"https://finder.video.qq.com/123/other?encfilekey=key123&m=mmm", false},
		{"https://finder.video.qq.com/123/stodownload?m=mmm", false},
		{"https://finder.video.qq.com/123/stodownload?encfilekey=key123&m=mmm", true},
		{"https://finder.video.qq.com.evil.example/123/stodownload?m=mmm", true},
		{"https://user:pass@finder.video.qq.com/123/stodownload?encfilekey=key123&m=mmm", false},
		{"http://localhost:8080/stodownload?encfilekey=key123", false},
		{"http://127.0.0.1:8899/stodownload?encfilekey=key123", false},
		{"http://192.168.1.10/stodownload?encfilekey=key123", false},
		{"http://169.254.169.254/stodownload?encfilekey=key123", false},
		{"http://100.64.0.1/stodownload?encfilekey=key123", false},
		{"https://finder.video.qq.com/123/stodownload?encfilekey=key123\nfoo=bar", false},
	}

	for _, tc := range cases {
		got, _ := IsValidVODURL(tc.in)
		if got != tc.valid {
			t.Fatalf("IsValidVODURL(%q) = %v, expected %v", tc.in, got, tc.valid)
		}
	}
}

func TestIsValidDirectMediaURL(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		valid bool
	}{
		{"finder preview direct mp4 without encfilekey", "https://finder.video.qq.com/251/20302/direct_video.mp4?token=abc", true},
		{"findermp direct mp4", "https://findermp.video.qq.com/251/video.mp4", true},
		{"wechat image cdn", "https://shmmsns.qpic.cn/mmsns/abcdef/0", true},
		{"wechat bgm audio", "https://finder.video.qq.com/audio/bgm.m4a", true},
		{"rejects empty", "", false},
		{"rejects hls m3u8", "https://finder.video.qq.com/live/stream.m3u8", false},
		{"rejects flv live", "https://finder.video.qq.com/live/stream.flv", false},
		{"rejects dash mpd", "https://finder.video.qq.com/live/stream.mpd", false},
		{"rejects chunked startIdx", "https://finder.video.qq.com/video.mp4?startIdx=0", false},
		{"rejects non-http scheme", "file:///etc/passwd", false},
		{"rejects userinfo", "https://user:pass@finder.video.qq.com/a.mp4", false},
		{"rejects localhost", "http://localhost:8080/video.mp4", false},
		{"rejects loopback ip", "http://127.0.0.1:8899/video.mp4", false},
		{"rejects private rfc1918", "http://192.168.1.1/video.mp4", false},
		{"rejects link-local metadata", "http://169.254.169.254/latest/meta-data/", false},
		{"rejects cgnat", "http://100.64.0.1/video.mp4", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := IsValidDirectMediaURL(tc.in)
			if got != tc.valid {
				t.Fatalf("IsValidDirectMediaURL(%q) = (%v, %q), expected %v", tc.in, got, reason, tc.valid)
			}
		})
	}
}
