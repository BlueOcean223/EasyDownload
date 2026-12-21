package wechat

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHandler_DedupSkipsSameVideo(t *testing.T) {
	h := NewHandler()

	detected := 0
	h.SetVideoCallback(func(VideoInfo) {
		detected++
	})

	payload := []byte(`{
		"id":"vid1",
		"media":[{"url":"https://example.com/video.mp4","urlToken":"","coverUrl":"https://example.com/cover.jpg","fileSize":123,"decodeKey":"","mediaType":4,"spec":[{"fileFormat":"mp4","durationMs":1000,"width":720,"height":1280}]}],
		"description":"hello"
	}`)

	if err := h.HandleRequestWithType(payload, "1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := h.HandleRequestWithType(payload, "1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if detected != 1 {
		t.Fatalf("expected 1 detection callback, got %d", detected)
	}

	cur := h.GetCurrentVideo()
	if cur == nil || cur.ID != "vid1" || !cur.IsCurrentVideo {
		t.Fatalf("expected current video to be set, got %+v", cur)
	}
}

func TestHandler_DownloadFallsBackToCurrentVideoOnParseError(t *testing.T) {
	h := NewHandler()

	h.SetVideoCallback(func(VideoInfo) {})

	gotID := ""
	h.SetDownloadCallback(func(v VideoInfo) {
		gotID = v.ID
	})

	payload := []byte(`{
		"id":"vid1",
		"media":[{"url":"https://example.com/video.mp4","urlToken":"","coverUrl":"https://example.com/cover.jpg","fileSize":123,"decodeKey":"","mediaType":4,"spec":[{"fileFormat":"mp4","durationMs":1000,"width":720,"height":1280}]}],
		"description":"hello"
	}`)
	if err := h.HandleRequestWithType(payload, "1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if err := h.HandleRequestWithType([]byte("not json"), "download"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotID != "vid1" {
		t.Fatalf("expected download callback to receive current video id vid1, got %q", gotID)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestNewHandlerWithHTTPClient_UsesInjectedClientForProbe(t *testing.T) {
	var called atomic.Int32
	var hadDeadline atomic.Bool

	customClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			called.Add(1)
			if _, ok := req.Context().Deadline(); ok {
				hadDeadline.Store(true)
			}
			return &http.Response{
				StatusCode: http.StatusPartialContent,
				Header: http.Header{
					"Content-Range": []string{"bytes 0-0/9876543"},
				},
				Body: io.NopCloser(strings.NewReader("x")),
			}, nil
		}),
	}

	h := NewHandlerWithHTTPClient(customClient)
	size, err := h.probeContentLengthByRange("https://finder.video.qq.com/251/stodownload?encfilekey=k&m=m")
	if err != nil {
		t.Fatalf("unexpected probe error: %v", err)
	}
	if size != 9876543 {
		t.Fatalf("expected size 9876543, got %d", size)
	}
	if called.Load() != 1 {
		t.Fatalf("expected injected HTTP client to be called once, got %d", called.Load())
	}
	if !hadDeadline.Load() {
		t.Fatal("expected probe request context to carry a timeout deadline")
	}
}

func TestHandler_RichSpecsFollowUpNotDroppedAsDuplicate(t *testing.T) {
	h := NewHandler()

	var events []VideoInfo
	h.SetVideoCallback(func(v VideoInfo) {
		events = append(events, v)
	})

	// Earlier worker capture with empty fileFormat dummy spec (title/dims already filled by DOM).
	workerPayload := []byte(`{
		"id":"vid_spec_upgrade",
		"media":[{
			"url":"https://example.com/video.mp4",
			"coverUrl":"https://example.com/cover.jpg",
			"fileSize":10485760,
			"mediaType":4,
			"spec":[{"fileFormat":"","durationMs":30000,"width":1080,"height":1920}]
		}],
		"description":"精彩视频",
		"contact":{"nickname":"作者"}
	}`)
	if err := h.HandleRequestWithType(workerPayload, "1"); err != nil {
		t.Fatalf("worker capture failed: %v", err)
	}

	// Follow-up API payload within 12s window carries real xWT specs.
	apiPayload := []byte(`{
		"id":"vid_spec_upgrade",
		"media":[{
			"url":"https://example.com/video.mp4",
			"coverUrl":"https://example.com/cover.jpg",
			"fileSize":10485760,
			"mediaType":4,
			"spec":[
				{"fileFormat":"xWT111","durationMs":30000,"width":1080,"height":1920,"codingFormat":"h265","videoBitrate":4200,"levelOrder":100},
				{"fileFormat":"xWT112","durationMs":30000,"width":720,"height":1280,"codingFormat":"h264","videoBitrate":2000,"levelOrder":200}
			]
		}],
		"description":"精彩视频",
		"contact":{"nickname":"作者"}
	}`)
	if err := h.HandleRequestWithType(apiPayload, "1"); err != nil {
		t.Fatalf("api payload failed: %v", err)
	}

	if len(events) != 2 {
		t.Fatalf("expected rich spec follow-up to bypass duplicate skip, got %d callbacks", len(events))
	}
	if len(events[1].Specs) != 2 || events[1].Specs[0].FileFormat != "xWT111" {
		t.Fatalf("expected updated rich specs on second callback, got %+v", events[1].Specs)
	}
}
