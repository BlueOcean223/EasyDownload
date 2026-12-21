package wechat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ParseVideoPayload parses the new payload format sent by injected JS and returns a VideoInfo.
// It falls back to ParseWxProfile and then ParseObjectDesc for older/alternative payload shapes.
func ParseVideoPayload(data []byte) (*VideoInfo, error) {
	var payload videoPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		if info, pErr := ParseWxProfile(data); pErr == nil {
			return info, nil
		}
		return ParseObjectDesc(data)
	}

	if len(payload.Media) == 0 {
		if info, pErr := ParseWxProfile(data); pErr == nil {
			return info, nil
		}
		return nil, fmt.Errorf("media array is empty")
	}

	// Use first media item (WeChat typically sends single video per payload)
	media := payload.Media[0]

	// Combine base URL with token parameters to form complete download URL
	fullURL := BuildFullURL(media.URL, media.URLToken)
	if !IsValidVideoURL(fullURL) {
		return nil, fmt.Errorf("invalid video URL: %s", fullURL)
	}
	if IsLiveStreamURL(fullURL) {
		return nil, fmt.Errorf("live/stream url ignored: %s", fullURL)
	}

	fileSize := parseFlexFloat64(firstNonNil(media.FileSize, media.FileSizeSnake))
	specs, formats, specDuration, specWidth, specHeight := parseObjectDescSpecs(media.Spec)

	duration := specDuration
	if duration == 0 {
		duration = parseMediaDurationMs(media)
	}
	width := specWidth
	if width == 0 {
		width = parseFlexInt(media.Width)
	}
	height := specHeight
	if height == 0 {
		height = parseFlexInt(media.Height)
	}

	mediaType, images := resolveMediaTypeAndImages(payload.MediaType, payload.LiveInfo, payload.Media)

	// Title priority: description > flowCardDesc.description > finderNewlifeDesc.richTextTitle > title > domTitle
	title := extractPayloadTitle(payload.Description, payload.FlowCardDesc, payload.FinderNewlifeDesc, payload.Title, payload.DomTitle)

	// Extract author info from contact object
	author := ""
	authorAvatar := ""
	if payload.Contact != nil {
		author = NormalizeSingleLineTitle(payload.Contact.Nickname)
		authorAvatar = payload.Contact.resolvedHeadURL()
	}

	// ID priority: explicit ID > pageKey > generated timestamp
	id := strings.TrimSpace(payload.ID)
	if id == "" {
		id = strings.TrimSpace(payload.PageKey)
	}
	if id == "" {
		id = fmt.Sprintf("%d", time.Now().UnixNano())
	}

	return &VideoInfo{
		ID:           id,
		URL:          fullURL,
		CoverURL:     resolveMediaCoverURL(media),
		Title:        title,
		FileSize:     fileSize,
		DecodeKey:    media.DecodeKey,
		MediaType:    mediaType,
		Images:       images,
		BGMURL:       extractMITMBGMURL(payload.FollowPostInfo),
		FileFormats:  formats,
		Specs:        specs,
		Author:       author,
		AuthorAvatar: authorAvatar,
		Duration:     duration,
		Width:        width,
		Height:       height,
		PageKey:      strings.TrimSpace(payload.PageKey),
		Href:         strings.TrimSpace(payload.Href),
		TS:           payload.TS,
		Source:       strings.TrimSpace(payload.Source),
	}, nil
}

// ParseWxProfile parses the wx_channels_download-like profile payload and returns a VideoInfo.
func ParseWxProfile(data []byte) (*VideoInfo, error) {
	var p wxProfilePayload
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("failed to parse profile JSON: %w", err)
	}
	if strings.TrimSpace(p.URL) == "" {
		return nil, fmt.Errorf("profile url is empty")
	}
	if !IsValidVideoURL(p.URL) {
		return nil, fmt.Errorf("invalid profile url: %s", p.URL)
	}
	if IsLiveStreamURL(p.URL) {
		return nil, fmt.Errorf("live/stream url ignored: %s", p.URL)
	}

	title := NormalizeSingleLineTitle(p.Title)

	specs, formats, specDuration, specWidth, specHeight := parseObjectDescSpecs(p.Spec)
	for _, rawFmt := range p.FileFormat {
		ff := strings.TrimSpace(rawFmt)
		if ff != "" && !contains(formats, ff) {
			formats = append(formats, ff)
		}
	}

	duration := parseFlexInt(p.Duration)
	if duration == 0 {
		duration = parseFlexInt(p.DurationMs)
	}
	if duration == 0 {
		duration = specDuration
	}
	width := parseFlexInt(p.Width)
	if width == 0 {
		width = specWidth
	}
	height := parseFlexInt(p.Height)
	if height == 0 {
		height = specHeight
	}

	author := ""
	authorAvatar := ""
	if p.Contact != nil {
		author = NormalizeSingleLineTitle(p.Contact.Nickname)
		authorAvatar = p.Contact.resolvedHeadURL()
	} else if strings.TrimSpace(p.Nickname) != "" {
		author = NormalizeSingleLineTitle(p.Nickname)
	}

	id := strings.TrimSpace(p.ID)
	if id == "" {
		id = strings.TrimSpace(p.NonceID)
	}
	if id == "" {
		id = fmt.Sprintf("%d", time.Now().UnixNano())
	}

	mediaType := 4
	var images []string
	if strings.EqualFold(strings.TrimSpace(p.Type), "picture") {
		mediaType = 2
		seen := make(map[string]struct{})
		for _, imgURL := range p.Images {
			imgURL = strings.TrimSpace(imgURL)
			if imgURL == "" || !IsValidVideoURL(imgURL) || IsLiveStreamURL(imgURL) {
				continue
			}
			if _, ok := seen[imgURL]; !ok {
				seen[imgURL] = struct{}{}
				images = append(images, imgURL)
			}
		}
		if len(images) == 0 {
			images = []string{strings.TrimSpace(p.URL)}
		}
	}

	return &VideoInfo{
		ID:           id,
		URL:          p.URL,
		CoverURL:     p.CoverURL,
		Title:        title,
		FileSize:     p.Size,
		DecodeKey:    strings.TrimSpace(p.Key),
		MediaType:    mediaType,
		Images:       images,
		FileFormats:  formats,
		Specs:        specs,
		Author:       author,
		AuthorAvatar: authorAvatar,
		Duration:     duration,
		Width:        width,
		Height:       height,
	}, nil
}

// ParseObjectDesc parses objectDesc JSON data and extracts a VideoInfo (legacy payload format).
func ParseObjectDesc(data []byte) (*VideoInfo, error) {
	var desc objectDesc
	if err := json.Unmarshal(data, &desc); err != nil {
		return nil, fmt.Errorf("failed to parse objectDesc JSON: %w", err)
	}

	if len(desc.Media) == 0 {
		return nil, fmt.Errorf("media array is empty")
	}

	media := desc.Media[0]

	fullURL := BuildFullURL(media.URL, media.URLToken)
	if !IsValidVideoURL(fullURL) {
		return nil, fmt.Errorf("invalid video URL: %s", fullURL)
	}
	if IsLiveStreamURL(fullURL) {
		return nil, fmt.Errorf("live/stream url ignored: %s", fullURL)
	}

	fileSize := parseFlexFloat64(firstNonNil(media.FileSize, media.FileSizeSnake))
	specs, formats, specDuration, specWidth, specHeight := parseObjectDescSpecs(media.Spec)

	duration := specDuration
	if duration == 0 {
		duration = parseMediaDurationMs(media)
	}
	width := specWidth
	if width == 0 {
		width = parseFlexInt(media.Width)
	}
	height := specHeight
	if height == 0 {
		height = parseFlexInt(media.Height)
	}

	mediaType, images := resolveMediaTypeAndImages(desc.MediaType, desc.LiveInfo, desc.Media)

	title := extractPayloadTitle(desc.Description, desc.FlowCardDesc, desc.FinderNewlifeDesc, "", "")

	author := ""
	authorAvatar := ""
	if desc.Contact != nil {
		author = NormalizeSingleLineTitle(desc.Contact.Nickname)
		authorAvatar = desc.Contact.resolvedHeadURL()
	}

	return &VideoInfo{
		ID:           fmt.Sprintf("%d", time.Now().UnixNano()),
		URL:          fullURL,
		CoverURL:     resolveMediaCoverURL(media),
		Title:        title,
		FileSize:     fileSize,
		DecodeKey:    media.DecodeKey,
		MediaType:    mediaType,
		Images:       images,
		BGMURL:       extractMITMBGMURL(desc.FollowPostInfo),
		FileFormats:  formats,
		Specs:        specs,
		Author:       author,
		AuthorAvatar: authorAvatar,
		Duration:     duration,
		Width:        width,
		Height:       height,
	}, nil
}

// EffectiveSpecBitrateMbps estimates the video bitrate in Mbps from a WeChat
// VideoSpec. WeChat's API emits videoBitrate in kbps (or bps >= 100000 in some
// shapes) and bitRate in KB/s ((bitRate*8)/1024 Mbps, or bps >= 100000 in some
// shapes).
func EffectiveSpecBitrateMbps(spec VideoSpec) float64 {
	if spec.VideoBitrate > 0 {
		if spec.VideoBitrate >= 100_000 {
			return float64(spec.VideoBitrate) / 1_000_000.0
		}
		return float64(spec.VideoBitrate) / 1000.0
	}
	if spec.BitRate > 0 {
		if spec.BitRate >= 100_000 {
			return float64(spec.BitRate) / 1_000_000.0
		}
		return (float64(spec.BitRate) * 8.0) / 1024.0
	}
	return 0
}

// NormalizeWechatSpecs deduplicates specs by FileFormat (merging richer fields
// when duplicates exist) and sorts them best-first: positive LevelOrder
// ascending, then effective bitrate descending, then pixel area descending,
// then file size descending.
func NormalizeWechatSpecs(specs []VideoSpec) []VideoSpec {
	if len(specs) == 0 {
		return nil
	}
	deduped := make([]VideoSpec, 0, len(specs))
	indexByFormat := make(map[string]int, len(specs))
	for _, raw := range specs {
		ff := strings.TrimSpace(raw.FileFormat)
		if ff == "" {
			continue
		}
		spec := raw
		spec.FileFormat = ff
		spec.CodingFormat = strings.TrimSpace(spec.CodingFormat)
		if idx, exists := indexByFormat[ff]; exists {
			deduped[idx] = mergeVideoSpecs(deduped[idx], spec)
			continue
		}
		indexByFormat[ff] = len(deduped)
		deduped = append(deduped, spec)
	}
	sort.SliceStable(deduped, func(i, j int) bool {
		return isBetterWechatSpec(deduped[i], deduped[j])
	})
	return deduped
}

// PickBestWechatSpec returns the highest-ranked valid VideoSpec (or nil when no
// valid FileFormat spec is present).
func PickBestWechatSpec(specs []VideoSpec) *VideoSpec {
	normalized := NormalizeWechatSpecs(specs)
	if len(normalized) == 0 {
		return nil
	}
	best := normalized[0]
	return &best
}

func mergeVideoSpecs(existing, incoming VideoSpec) VideoSpec {
	out := existing
	if incoming.Width > 0 && (out.Width <= 0 || int64(incoming.Width)*int64(incoming.Height) > int64(out.Width)*int64(out.Height)) {
		out.Width = incoming.Width
		out.Height = incoming.Height
	} else if out.Height <= 0 && incoming.Height > 0 {
		out.Height = incoming.Height
	}
	if out.DurationMs <= 0 && incoming.DurationMs > 0 {
		out.DurationMs = incoming.DurationMs
	}
	if incoming.FileSize > out.FileSize {
		out.FileSize = incoming.FileSize
	}
	if incoming.BitRate > out.BitRate {
		out.BitRate = incoming.BitRate
	}
	if incoming.VideoBitrate > out.VideoBitrate {
		out.VideoBitrate = incoming.VideoBitrate
	}
	if incoming.AudioBitrate > out.AudioBitrate {
		out.AudioBitrate = incoming.AudioBitrate
	}
	if incoming.LevelOrder > 0 && (out.LevelOrder <= 0 || incoming.LevelOrder < out.LevelOrder) {
		out.LevelOrder = incoming.LevelOrder
	}
	if out.VFPS <= 0 && incoming.VFPS > 0 {
		out.VFPS = incoming.VFPS
	}
	if out.DynamicRangeType <= 0 && incoming.DynamicRangeType > 0 {
		out.DynamicRangeType = incoming.DynamicRangeType
	}
	if out.CodingFormat == "" && incoming.CodingFormat != "" {
		out.CodingFormat = incoming.CodingFormat
	}
	return out
}

func isBetterWechatSpec(a, b VideoSpec) bool {
	if a.LevelOrder > 0 && b.LevelOrder > 0 && a.LevelOrder != b.LevelOrder {
		return a.LevelOrder < b.LevelOrder
	}
	aRate := EffectiveSpecBitrateMbps(a)
	bRate := EffectiveSpecBitrateMbps(b)
	if math.Abs(aRate-bRate) > 1e-6 {
		return aRate > bRate
	}
	aPixels := int64(a.Width) * int64(a.Height)
	bPixels := int64(b.Width) * int64(b.Height)
	if aPixels != bPixels {
		return aPixels > bPixels
	}
	if a.FileSize != b.FileSize {
		return a.FileSize > b.FileSize
	}
	if a.LevelOrder > 0 && b.LevelOrder <= 0 {
		return true
	}
	return false
}

func parseObjectDescSpecs(rawSpecs []objectDescSpec) (specs []VideoSpec, formats []string, duration, width, height int) {
	converted := make([]VideoSpec, 0, len(rawSpecs))
	for _, raw := range rawSpecs {
		ff := firstNonEmpty(raw.FileFormat, raw.FileFormatSnake)
		w := parseFlexInt(raw.Width)
		h := parseFlexInt(raw.Height)
		dur := parseFlexInt(firstNonNil(raw.DurationMs, raw.DurationMsSnake))
		if duration == 0 && dur > 0 {
			duration = dur
		}
		if width == 0 && w > 0 {
			width = w
		}
		if height == 0 && h > 0 {
			height = h
		}
		if ff == "" {
			continue
		}
		converted = append(converted, VideoSpec{
			FileFormat:       ff,
			Width:            w,
			Height:           h,
			DurationMs:       dur,
			FileSize:         parseFlexInt64(firstNonNil(raw.FileSize, raw.FileSizeSnake)),
			BitRate:          parseFlexInt64(firstNonNil(raw.BitRate, raw.BitRateSnake)),
			VideoBitrate:     parseFlexInt64(firstNonNil(raw.VideoBitrate, raw.VideoBitrateSnake)),
			AudioBitrate:     parseFlexInt64(firstNonNil(raw.AudioBitrate, raw.AudioBitrateSnake)),
			LevelOrder:       parseFlexInt(firstNonNil(raw.LevelOrder, raw.LevelOrderSnake)),
			VFPS:             parseFlexInt(raw.VFPS),
			DynamicRangeType: parseFlexInt(firstNonNil(raw.DynamicRangeType, raw.DynamicRangeSnake)),
			CodingFormat:     firstNonEmpty(raw.CodingFormat, raw.CodingFormatSnake),
		})
	}
	specs = NormalizeWechatSpecs(converted)
	if len(specs) > 0 {
		formats = make([]string, 0, len(specs))
		for _, sp := range specs {
			formats = append(formats, sp.FileFormat)
		}
		// Prefer best-ranked spec dimensions/duration when available.
		if specs[0].DurationMs > 0 {
			duration = specs[0].DurationMs
		}
		if specs[0].Width > 0 {
			width = specs[0].Width
		}
		if specs[0].Height > 0 {
			height = specs[0].Height
		}
	}
	return specs, formats, duration, width, height
}

func resolveMediaCoverURL(media objectDescMedia) string {
	return firstNonEmpty(media.CoverURL, media.CoverURLSnake, media.ThumbURL, media.ThumbURLSnake)
}

func parseMediaDurationMs(media objectDescMedia) int {
	if ms := parseFlexInt(firstNonNil(media.DurationMs, media.DurationMsSnake)); ms > 0 {
		return ms
	}
	if playSec := parseFlexFloat64(firstNonNil(media.VideoPlayLen, media.VideoPlayLenSnk)); playSec > 0 {
		return int(math.Round(playSec * 1000))
	}
	return 0
}

func extractPayloadTitle(description string, flowCard *objectDescFlowCardDesc, newlife *objectDescFinderNewlifeDesc, title, domTitle string) string {
	flowDesc := ""
	if flowCard != nil {
		flowDesc = flowCard.Description
	}
	newlifeTitle := ""
	if newlife != nil {
		newlifeTitle = newlife.RichTextTitle
	}
	for _, candidate := range []string{description, flowDesc, newlifeTitle, title, domTitle} {
		if cleaned := NormalizeSingleLineTitle(candidate); cleaned != "" {
			return cleaned
		}
	}
	return ""
}

func extractMITMBGMURL(follow *objectDescFollowPostInfo) string {
	if follow == nil || follow.MusicInfo == nil {
		return ""
	}
	return firstNonEmpty(
		follow.MusicInfo.MediaStreamingURL,
		follow.MusicInfo.MusicURL,
		follow.MusicInfo.AudioURL,
	)
}

func hasNonNullLiveInfo(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

// resolveMediaTypeAndImages normalizes WeChat mediaType and collects carousel
// images strictly for image posts (mediaType == 2).
// WeChat objectDesc.mediaType == 9 and entries carrying liveInfo represent
// LIVE STREAMS and must NEVER be misclassified as image posts.
func resolveMediaTypeAndImages(objectMediaType int, liveInfo json.RawMessage, items []objectDescMedia) (int, []string) {
	primaryMediaType := 0
	if len(items) > 0 {
		primaryMediaType = items[0].MediaType
	}
	if objectMediaType == 9 || primaryMediaType == 9 || hasNonNullLiveInfo(liveInfo) {
		return 9, nil
	}
	effectiveType := objectMediaType
	if effectiveType == 0 {
		effectiveType = primaryMediaType
	}
	if effectiveType == 2 {
		return 2, collectCarouselImages(items, 2)
	}
	return effectiveType, nil
}

// collectCarouselImages preserves all valid image URLs across media[0..] for
// WeChat Channels image/carousel posts (mediaType == 2).
func collectCarouselImages(items []objectDescMedia, primaryMediaType int) []string {
	if primaryMediaType != 2 {
		return nil
	}
	images := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		full := strings.TrimSpace(BuildFullURL(item.URL, item.URLToken))
		if full == "" {
			full = resolveMediaCoverURL(item)
		}
		if full == "" || !IsValidVideoURL(full) || IsLiveStreamURL(full) {
			continue
		}
		if _, exists := seen[full]; exists {
			continue
		}
		seen[full] = struct{}{}
		images = append(images, full)
	}
	return images
}

func parseFlexFloat64(v any) float64 {
	f, _ := parseOptionalFloat64(v)
	return f
}

func parseOptionalFloat64(v any) (float64, bool) {
	switch val := v.(type) {
	case nil:
		return 0, false
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return 0, false
		}
		return val, true
	case float32:
		f := float64(val)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int64:
		return float64(val), true
	case int:
		return float64(val), true
	case json.Number:
		f, err := val.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.TrimSpace(val)
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func parseFlexInt(v any) int {
	if f, ok := parseOptionalFloat64(v); ok {
		return int(math.Round(f))
	}
	return 0
}

// contains checks if a string slice contains the given item.
func contains(slice []string, item string) bool {
	return slices.Contains(slice, item)
}
