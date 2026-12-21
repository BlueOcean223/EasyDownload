package wechat

import (
	"encoding/json"
	"time"
)

// VideoInfo represents video information extracted from WeChat.
type VideoInfo struct {
	ID             string      `json:"id"`
	URL            string      `json:"url"` // Full URL (url + urlToken)
	CoverURL       string      `json:"coverUrl"`
	Title          string      `json:"title"` // From description field
	FileSize       float64     `json:"fileSize"`
	DecodeKey      string      `json:"decodeKey"`        // Decryption key
	MediaType      int         `json:"mediaType"`        // 2=image, 4=video, 9=live
	Images         []string    `json:"images,omitempty"` // Multi-image carousel URLs for image posts
	BGMURL         string      `json:"bgmUrl,omitempty"` // Optional MITM BGM streaming URL
	FileFormats    []string    `json:"fileFormats"`      // Available quality formats (for backward compatibility)
	Specs          []VideoSpec `json:"specs"`            // Detailed spec info for each quality
	Author         string      `json:"author"`           // Author nickname from contact
	AuthorAvatar   string      `json:"authorAvatar"`     // Author avatar URL from contact
	Duration       int         `json:"duration"`         // Video duration in milliseconds
	Width          int         `json:"width"`            // Video width
	Height         int         `json:"height"`           // Video height
	IsCurrentVideo bool        `json:"isCurrentVideo"`   // Whether this is the current playing video
	// Diagnostics / context from injected JS (optional)
	PageKey string `json:"pageKey,omitempty"`
	Href    string `json:"href,omitempty"`
	TS      int64  `json:"ts,omitempty"`
	Source  string `json:"source,omitempty"`
}

// VideoSpec represents video specification for a specific quality.
type VideoSpec struct {
	FileFormat       string `json:"fileFormat"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	DurationMs       int    `json:"durationMs"`
	FileSize         int64  `json:"fileSize,omitempty"`
	BitRate          int64  `json:"bitRate,omitempty"`
	VideoBitrate     int64  `json:"videoBitrate,omitempty"`
	AudioBitrate     int64  `json:"audioBitrate,omitempty"`
	LevelOrder       int    `json:"levelOrder,omitempty"`
	VFPS             int    `json:"vfps,omitempty"`
	DynamicRangeType int    `json:"dynamicRangeType,omitempty"`
	CodingFormat     string `json:"codingFormat,omitempty"`
}

// objectDescMedia represents a single media item in objectDesc.
type objectDescMedia struct {
	URL             string           `json:"url"`
	URLToken        string           `json:"urlToken"`
	CoverURL        string           `json:"coverUrl"`
	CoverURLSnake   string           `json:"cover_url"`
	ThumbURL        string           `json:"thumbUrl"`
	ThumbURLSnake   string           `json:"thumb_url"`
	FileSize        any              `json:"fileSize"` // Can be string or number
	FileSizeSnake   any              `json:"file_size"`
	DecodeKey       string           `json:"decodeKey"`
	MediaType       int              `json:"mediaType"`
	Width           any              `json:"width"`
	Height          any              `json:"height"`
	VideoPlayLen    any              `json:"videoPlayLen"`
	VideoPlayLenSnk any              `json:"video_play_len"`
	DurationMs      any              `json:"durationMs"`
	DurationMsSnake any              `json:"duration_ms"`
	Spec            []objectDescSpec `json:"spec"`
}

// objectDescSpec represents video specification in objectDesc.
// Numeric fields use flexible JSON decoding so float dimensions (e.g. 1080.0)
// and stringified numbers never fail unmarshaling.
type objectDescSpec struct {
	FileFormat        string `json:"fileFormat"`
	FileFormatSnake   string `json:"file_format"`
	DurationMs        any    `json:"durationMs"`
	DurationMsSnake   any    `json:"duration_ms"`
	Width             any    `json:"width"`
	Height            any    `json:"height"`
	FileSize          any    `json:"fileSize"`     // Can be string or number
	FileSizeSnake     any    `json:"file_size"`    // snake_case alias
	BitRate           any    `json:"bitRate"`      // Can be string or number
	BitRateSnake      any    `json:"bit_rate"`     // snake_case alias
	VideoBitrate      any    `json:"videoBitrate"` // kbps or bps
	VideoBitrateSnake any    `json:"video_bitrate"`
	AudioBitrate      any    `json:"audioBitrate"`
	AudioBitrateSnake any    `json:"audio_bitrate"`
	LevelOrder        any    `json:"levelOrder"`
	LevelOrderSnake   any    `json:"level_order"`
	VFPS              any    `json:"vfps"`
	DynamicRangeType  any    `json:"dynamicRangeType"`
	DynamicRangeSnake any    `json:"dynamic_range_type"`
	CodingFormat      string `json:"codingFormat"` // e.g. "h264", "h265"
	CodingFormatSnake string `json:"coding_format"`
}

// objectDescContact represents author contact information in objectDesc.
type objectDescContact struct {
	Username     string `json:"username"`
	Nickname     string `json:"nickname"`
	HeadURL      string `json:"head_url"`
	HeadURLCamel string `json:"headUrl"`
}

func (c *objectDescContact) resolvedHeadURL() string {
	if c == nil {
		return ""
	}
	return firstNonEmpty(c.HeadURL, c.HeadURLCamel)
}

type objectDescFlowCardDesc struct {
	Description string `json:"description"`
}

type objectDescFinderNewlifeDesc struct {
	RichTextTitle string `json:"richTextTitle"`
}

type objectDescMusicInfo struct {
	MediaStreamingURL string `json:"mediaStreamingUrl"`
	MusicURL          string `json:"musicUrl"`
	AudioURL          string `json:"audioUrl"`
}

type objectDescFollowPostInfo struct {
	MusicInfo *objectDescMusicInfo `json:"musicInfo"`
}

// videoPayload represents the new payload format from injected JS.
// This format includes contact at the top level (not nested in objectDesc).
type videoPayload struct {
	ID                string                       `json:"id"`
	Media             []objectDescMedia            `json:"media"`
	MediaType         int                          `json:"mediaType"`
	LiveInfo          json.RawMessage              `json:"liveInfo,omitempty"`
	Description       string                       `json:"description"`
	Title             string                       `json:"title,omitempty"`
	DomTitle          string                       `json:"domTitle,omitempty"`
	FlowCardDesc      *objectDescFlowCardDesc      `json:"flowCardDesc,omitempty"`
	FinderNewlifeDesc *objectDescFinderNewlifeDesc `json:"finderNewlifeDesc,omitempty"`
	FollowPostInfo    *objectDescFollowPostInfo    `json:"followPostInfo,omitempty"`
	Contact           *objectDescContact           `json:"contact"`
	PageKey           string                       `json:"pageKey"`
	Href              string                       `json:"href"`
	TS                int64                        `json:"ts"`
	Source            string                       `json:"source"`
}

// wxProfilePayload represents an alternative payload shape used by wx_channels_download style injectors.
// It typically contains the already-concatenated URL and decode key at the top level.
type wxProfilePayload struct {
	Type       string             `json:"type"` // "media" or "picture"
	Title      string             `json:"title"`
	CoverURL   string             `json:"coverUrl"`
	URL        string             `json:"url"`
	Size       float64            `json:"size"`
	Key        string             `json:"key"`
	ID         string             `json:"id"`
	NonceID    string             `json:"nonce_id"`
	Nickname   string             `json:"nickname"`
	Duration   any                `json:"duration"`   // ms (wx_channels_download)
	DurationMs any                `json:"durationMs"` // ms (some variants)
	Width      any                `json:"width"`
	Height     any                `json:"height"`
	Spec       []objectDescSpec   `json:"spec"`
	FileFormat []string           `json:"fileFormat"`
	Images     []string           `json:"images,omitempty"`
	Contact    *objectDescContact `json:"contact"`
}

// objectDesc represents the WeChat video objectDesc structure (legacy format).
type objectDesc struct {
	Media             []objectDescMedia            `json:"media"`
	MediaType         int                          `json:"mediaType"`
	LiveInfo          json.RawMessage              `json:"liveInfo,omitempty"`
	Description       string                       `json:"description"`
	FlowCardDesc      *objectDescFlowCardDesc      `json:"flowCardDesc,omitempty"`
	FinderNewlifeDesc *objectDescFinderNewlifeDesc `json:"finderNewlifeDesc,omitempty"`
	FollowPostInfo    *objectDescFollowPostInfo    `json:"followPostInfo,omitempty"`
	Contact           *objectDescContact           `json:"contact"`
}

// recentVideoCache stores a recently seen video with its timestamp.
// Used for deduplication to avoid processing the same video multiple times.
type recentVideoCache struct {
	Video VideoInfo // The cached video information
	Ts    time.Time // When this video was last seen
}
