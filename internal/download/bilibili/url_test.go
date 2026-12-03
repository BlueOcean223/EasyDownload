package bilibili

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/leanovate/gopter/gen"
	"github.com/leanovate/gopter/prop"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseURL(t *testing.T) {
	bd := NewBilibiliDownloader()

	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{
			name:  "bv url",
			input: "https://www.bilibili.com/video/BV1xx411c7mD",
			want:  "BV1xx411c7mD",
		},
		{
			name:  "bv url with query",
			input: "https://www.bilibili.com/video/BV1xx411c7mD?p=1",
			want:  "BV1xx411c7mD",
		},
		{
			name:  "av url",
			input: "https://www.bilibili.com/video/av170001",
			want:  "av170001",
		},
		{
			name:  "av url with query",
			input: "https://www.bilibili.com/video/av170001?p=2",
			want:  "av170001",
		},
		{
			name:  "uppercase av id",
			input: "https://www.bilibili.com/video/AV170001",
			want:  "av170001",
		},
		{
			name:  "bare uppercase av id",
			input: "AV170001",
			want:  "av170001",
		},
		{
			name:  "bare bv id",
			input: "BV1xx411c7mD",
			want:  "BV1xx411c7mD",
		},
		{
			name:    "non-boundary av substring",
			input:   "https://example.com/sav170001",
			wantErr: true,
		},
		{
			name:    "other site",
			input:   "https://www.youtube.com/watch?v=xxx",
			wantErr: true,
		},
		{
			name:    "invalid input",
			input:   "invalid_url",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := bd.ParseURL(tt.input)
			if tt.wantErr {
				require.Error(t, err)
				assert.Empty(t, got)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseBangumiURL(t *testing.T) {
	bd := NewBilibiliDownloader()

	tests := []struct {
		name     string
		input    string
		wantKind string
		wantID   string
		wantErr  bool
	}{
		{
			name:     "episode url",
			input:    "https://www.bilibili.com/bangumi/play/ep3854801",
			wantKind: "ep",
			wantID:   "3854801",
		},
		{
			name:     "season url",
			input:    "https://www.bilibili.com/bangumi/play/ss28747?from=search",
			wantKind: "season",
			wantID:   "28747",
		},
		{
			name:     "media url",
			input:    "https://www.bilibili.com/bangumi/media/md28223043",
			wantKind: "media",
			wantID:   "28223043",
		},
		{
			name:     "bare ep id",
			input:    "ep733316",
			wantKind: "ep",
			wantID:   "733316",
		},
		{
			name:    "ordinary video",
			input:   "https://www.bilibili.com/video/BV1xx411c7mD",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotKind, gotID, err := bd.ParseBangumiURL(tt.input)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantKind, gotKind)
			assert.Equal(t, tt.wantID, gotID)
		})
	}
}

func TestParseURLBVProperty(t *testing.T) {
	properties := newProperties()
	bvGen := gen.RegexMatch(`BV[a-zA-Z0-9]{10}`)

	properties.Property("extracts BV ID from URL", prop.ForAll(
		func(bvid string) bool {
			bd := NewBilibiliDownloader()
			got, err := bd.ParseURL("https://www.bilibili.com/video/" + bvid)
			return err == nil && got == bvid
		},
		bvGen,
	))

	properties.Property("extracts BV ID from URL with query params", prop.ForAll(
		func(bvid string, page int) bool {
			bd := NewBilibiliDownloader()
			url := fmt.Sprintf("https://www.bilibili.com/video/%s?p=%d", bvid, page)
			got, err := bd.ParseURL(url)
			return err == nil && got == bvid
		},
		bvGen,
		gen.IntRange(1, 9),
	))

	properties.TestingRun(t)
}

func TestIsBilibiliURL(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  bool
	}{
		{
			name:  "www bilibili video",
			input: "https://www.bilibili.com/video/BV1xx411c7mD",
			want:  true,
		},
		{
			name:  "apex bilibili video",
			input: "https://bilibili.com/video/BV1xx411c7mD",
			want:  true,
		},
		{
			name:  "short link",
			input: "https://b23.tv/abc123",
			want:  true,
		},
		{
			name:  "bangumi episode",
			input: "https://www.bilibili.com/bangumi/play/ep3854801",
			want:  true,
		},
		{
			name:  "youtube",
			input: "https://www.youtube.com/watch?v=xxx",
			want:  false,
		},
		{
			name:  "example",
			input: "https://example.com",
			want:  false,
		},
		{
			name:  "lookalike domain",
			input: "https://bilibili.com.evil.example/video/BV1xx411c7mD",
			want:  false,
		},
		{
			name:  "schemeless host",
			input: "www.bilibili.com/video/BV1xx411c7mD",
			want:  true,
		},
		{
			name: "empty",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, IsBilibiliURL(tt.input))
		})
	}
}

func TestIsBilibiliURLProperty(t *testing.T) {
	properties := newProperties()

	properties.Property("detects bilibili.com URLs", prop.ForAll(
		func(path string) bool {
			return IsBilibiliURL("https://www.bilibili.com/" + path)
		},
		gen.AlphaString(),
	))

	properties.Property("detects b23.tv URLs", prop.ForAll(
		func(path string) bool {
			return IsBilibiliURL("https://b23.tv/" + path)
		},
		gen.AlphaString(),
	))

	properties.Property("does not detect unrelated domains", prop.ForAll(
		func(domain string) bool {
			domain = strings.ToLower(domain)
			return !IsBilibiliURL("https://" + domain + ".example/video")
		},
		gen.AlphaString().SuchThat(func(s string) bool {
			s = strings.ToLower(s)
			return s != "" && !strings.Contains(s, "bilibili") && !strings.Contains(s, "b23")
		}),
	))

	properties.TestingRun(t)
}

func TestResolveInputURL(t *testing.T) {
	t.Run("expands b23 short link from share text", func(t *testing.T) {
		var requestedURLs []string
		bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requestedURLs = append(requestedURLs, req.URL.String())
			header := make(http.Header)
			header.Set("Location", "https://www.bilibili.com/video/BV1xx411c7mD?p=1")
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     header,
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    req,
			}, nil
		}))

		resolved, err := bd.ResolveInputURL("【测试视频】 https://b23.tv/abc123，快来看看！")
		require.NoError(t, err)
		assert.Equal(t, "https://www.bilibili.com/video/BV1xx411c7mD?p=1", resolved)
		assert.Equal(t, []string{"https://b23.tv/abc123"}, requestedURLs)
	})

	t.Run("follows multi-hop b23 chain and schemeless input", func(t *testing.T) {
		hops := 0
		bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			hops++
			header := make(http.Header)
			if hops == 1 {
				header.Set("Location", "/hop2")
			} else {
				header.Set("Location", "https://www.bilibili.com/bangumi/play/ep733316")
			}
			return &http.Response{
				StatusCode: http.StatusMovedPermanently,
				Header:     header,
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    req,
			}, nil
		}))

		resolved, err := bd.ResolveInputURL("b23.tv/hop1")
		require.NoError(t, err)
		assert.Equal(t, "https://www.bilibili.com/bangumi/play/ep733316", resolved)
		assert.Equal(t, 2, hops)
	})

	t.Run("returns ordinary bilibili url without HTTP request", func(t *testing.T) {
		called := false
		bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			called = true
			return nil, fmt.Errorf("unexpected request")
		}))

		resolved, err := bd.ResolveInputURL("https://www.bilibili.com/video/BV1xx411c7mD")
		require.NoError(t, err)
		assert.Equal(t, "https://www.bilibili.com/video/BV1xx411c7mD", resolved)
		assert.False(t, called)
	})

	t.Run("rejects redirect loop", func(t *testing.T) {
		bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			header := make(http.Header)
			header.Set("Location", "https://b23.tv/loop")
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     header,
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    req,
			}, nil
		}))

		_, err := bd.ResolveInputURL("https://b23.tv/start")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "redirect limit")
	})

	t.Run("rejects unsupported redirect host", func(t *testing.T) {
		bd := NewBilibiliDownloader(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			header := make(http.Header)
			header.Set("Location", "https://evil.example/video/BV1xx411c7mD")
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     header,
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    req,
			}, nil
		}))

		_, err := bd.ResolveInputURL("https://b23.tv/bad")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported host")
	})
}
