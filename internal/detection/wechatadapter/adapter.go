// Package wechatadapter owns the single WeChat callback-to-detection mapping.
// Both the in-process proxy callback and the authenticated HTTP callback use it
// so identity and candidate rules cannot drift between ingress paths.
package wechatadapter

import (
	"fmt"
	"math"
	"net/url"
	"path"
	"strings"
	"time"

	"EasyDownload/internal/detection"
	"EasyDownload/internal/download/wechat"
)

const maxFutureSkew = 5 * time.Minute

// FromVideoInfo converts a WeChat boundary DTO into the private detection
// domain model. Media URLs, request headers and decode keys remain private.
func FromVideoInfo(video wechat.VideoInfo, observedAt time.Time) detection.Video {
	now := observedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	seenAt := now
	if video.TS > 0 {
		var parsed time.Time
		if video.TS > 1_000_000_000_000 {
			parsed = time.UnixMilli(video.TS).UTC()
		} else {
			parsed = time.Unix(video.TS, 0).UTC()
		}
		// Prevent untrusted client timestamps from pinning records ahead of eviction.
		if !parsed.After(now.Add(maxFutureSkew)) {
			seenAt = parsed
		}
	}
	contentID := strings.TrimSpace(video.ID)
	if contentID == "" {
		contentID = strings.TrimSpace(video.PageKey)
	}
	if contentID == "" {
		// A page URL outranks media identity in the domain policy. Only fall back
		// to WeChat's reviewed volatile-parameter rule when no page identity is
		// available.
		if strings.TrimSpace(video.Href) == "" {
			contentID = wechat.CanonicalKeyForVideo(video)
		}
	}
	detected := detection.Video{
		Source:       detection.SourceWeChatProxy,
		Platform:     "wechat",
		Title:        video.Title,
		Author:       video.Author,
		PageURL:      video.Href,
		CoverURL:     video.CoverURL,
		DetectedAt:   seenAt,
		LastSeenAt:   seenAt,
		AuthorAvatar: video.AuthorAvatar,
		DurationMS:   video.Duration,
		Width:        video.Width,
		Height:       video.Height,
		IsCurrent:    video.IsCurrentVideo,
	}
	detected.ID = detection.StableID(detection.Identity{
		Source: detection.SourceWeChatProxy, Platform: "wechat",
		PlatformContentID: contentID, PageURL: video.Href, PrimaryURL: video.URL,
	})
	if strings.TrimSpace(video.URL) == "" {
		return detected
	}

	headers := map[string]string{"Referer": "https://channels.weixin.qq.com/"}
	fileSize := int64(0)
	if !math.IsNaN(video.FileSize) && !math.IsInf(video.FileSize, 0) && video.FileSize > 0 && video.FileSize <= float64(math.MaxInt64) {
		fileSize = int64(video.FileSize)
	}
	isImagePost := video.MediaType == 9 || video.MediaType == 2
	defaultMimeType := "video/mp4"
	if isImagePost {
		defaultMimeType = detectImageMimeFromURL(video.URL)
		detected.Metadata = map[string]string{
			"mediaType":  "image",
			"imageCount": fmt.Sprintf("%d", max(1, len(video.Images))),
		}
	}
	detected.Candidates = append(detected.Candidates, detection.Resource{
		ID: "original", URL: video.URL, Headers: headers, DecodeKey: video.DecodeKey,
		MimeType: defaultMimeType,
		Width:    video.Width, Height: video.Height, DurationMS: video.Duration,
		SizeBytes: fileSize, Default: true,
	})
	if isImagePost && len(video.Images) > 1 {
		for idx, imgURL := range video.Images {
			imgURL = strings.TrimSpace(imgURL)
			if imgURL == "" {
				continue
			}
			detected.Candidates = append(detected.Candidates, detection.Resource{
				ID:       fmt.Sprintf("image:%d", idx+1),
				URL:      imgURL,
				Headers:  headers,
				MimeType: detectImageMimeFromURL(imgURL),
				Quality:  fmt.Sprintf("图片 %d/%d", idx+1, len(video.Images)),
			})
		}
	}
	seenFormats := make(map[string]struct{}, len(video.Specs)+len(video.FileFormats))
	for _, spec := range video.Specs {
		format := strings.TrimSpace(spec.FileFormat)
		if format == "" {
			continue
		}
		seenFormats[format] = struct{}{}
		detected.Candidates = append(detected.Candidates, detection.Resource{
			ID: "format:" + format, URL: video.URL, Headers: headers, DecodeKey: video.DecodeKey,
			FileFormat: format, MimeType: defaultMimeType,
			Quality: formatSpecQualityLabel(spec),
			Width:   spec.Width, Height: spec.Height,
			DurationMS: spec.DurationMs, SizeBytes: spec.FileSize,
		})
	}
	for _, rawFormat := range video.FileFormats {
		format := strings.TrimSpace(rawFormat)
		if format == "" {
			continue
		}
		if _, exists := seenFormats[format]; exists {
			continue
		}
		seenFormats[format] = struct{}{}
		detected.Candidates = append(detected.Candidates, detection.Resource{
			ID: "format:" + format, URL: video.URL, Headers: headers,
			DecodeKey: video.DecodeKey, FileFormat: format, MimeType: defaultMimeType,
		})
	}
	return detected
}

func formatSpecQualityLabel(spec wechat.VideoSpec) string {
	parts := make([]string, 0, 3)

	res := specResolutionEdge(spec.Width, spec.Height)
	if res > 0 {
		parts = append(parts, fmt.Sprintf("%dP", res))
	}
	if codec := normalizeCodecLabel(spec.CodingFormat); codec != "" {
		parts = append(parts, codec)
	}
	if spec.FileSize > 0 {
		parts = append(parts, formatHumanSize(spec.FileSize))
	}
	return strings.Join(parts, " · ")
}

func specResolutionEdge(width, height int) int {
	if width > 0 && height > 0 {
		if width < height {
			return width
		}
		return height
	}
	if height > 0 {
		return height
	}
	if width > 0 {
		return width
	}
	return 0
}

func normalizeCodecLabel(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "":
		return ""
	case "h265", "h.265", "hevc", "hev1", "hvc1":
		return "H.265"
	case "h264", "h.264", "avc", "avc1":
		return "H.264"
	case "av1", "av01":
		return "AV1"
	case "vp9":
		return "VP9"
	default:
		return strings.ToUpper(strings.TrimSpace(raw))
	}
}

func formatHumanSize(bytes int64) string {
	const (
		kb = 1024.0
		mb = 1024.0 * 1024.0
		gb = 1024.0 * 1024.0 * 1024.0
	)
	f := float64(bytes)
	switch {
	case f >= gb:
		return fmt.Sprintf("%.2f GB", f/gb)
	case f >= mb:
		return fmt.Sprintf("%.1f MB", f/mb)
	case f >= kb:
		return fmt.Sprintf("%.1f KB", f/kb)
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func detectImageMimeFromURL(rawURL string) string {
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		switch strings.ToLower(path.Ext(u.Path)) {
		case ".png":
			return "image/png"
		case ".webp":
			return "image/webp"
		case ".gif":
			return "image/gif"
		case ".avif":
			return "image/avif"
		}
	}
	return "image/jpeg"
}
