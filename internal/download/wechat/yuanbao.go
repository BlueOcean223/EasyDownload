package wechat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultYuanbaoBaseURL    = "https://yuanbao.tencent.com"
	defaultChannelsBaseURL   = "https://channels.weixin.qq.com"
	defaultYuanbaoParseDelay = 5 * time.Second
	yuanbaoUserAgent         = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	maxYuanbaoBodyBytes      = 4 * 1024 * 1024
)

// ErrYuanbaoAuthExpired signals that the user's Tencent Yuanbao session cookie
// has expired or been rejected and requires re-login.
var ErrYuanbaoAuthExpired = errors.New("wechat.yuanbao_auth_expired")

// IsAuthExpiredError reports whether err represents an expired Yuanbao session.
func IsAuthExpiredError(err error) bool {
	return errors.Is(err, ErrYuanbaoAuthExpired)
}

// YuanbaoAccountStatus describes local Yuanbao auth and CDP QR login readiness.
type YuanbaoAccountStatus struct {
	LoggedIn        bool   `json:"loggedIn"`
	HasCookie       bool   `json:"hasCookie"`
	ChromeAvailable bool   `json:"chromeAvailable"`
	ChromePath      string `json:"chromePath"`
}

// WechatShareVideoOption represents one downloadable unencrypted MP4 variant
// returned by the Channels finder-preview API.
type WechatShareVideoOption struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Codec      string `json:"codec"` // "h264", "h265", "default"
	URL        string `json:"url"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	DurationMs int64  `json:"durationMs"`
	SizeBytes  int64  `json:"sizeBytes"`
}

// WechatShareImage represents one image in a WeChat Channels image/carousel post.
type WechatShareImage struct {
	Index  int    `json:"index"`
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// WechatShareBGM represents optional background music attached to a post.
type WechatShareBGM struct {
	Title  string `json:"title"`
	Author string `json:"author"`
	URL    string `json:"url"`
}

// WechatShareInfo is the Wails-friendly parsed representation of a WeChat
// Channels share link (either anonymous preview or full authenticated parse).
type WechatShareInfo struct {
	ShortID       string                   `json:"shortId"`
	ExportID      string                   `json:"exportId"`
	Title         string                   `json:"title"`
	Author        string                   `json:"author"`
	AuthorAvatar  string                   `json:"authorAvatar"`
	CoverURL      string                   `json:"coverUrl"`
	PublishTime   int64                    `json:"publishTime"`
	LikeCount     int64                    `json:"likeCount"`
	CommentCount  int64                    `json:"commentCount"`
	FavCount      int64                    `json:"favCount"`
	ForwardCount  int64                    `json:"forwardCount"`
	MediaType     int                      `json:"mediaType"` // 4=video, 2/9=image
	RequiresLogin bool                     `json:"requiresLogin"`
	AuthExpired   bool                     `json:"authExpired"`
	Videos        []WechatShareVideoOption `json:"videos"`
	Images        []WechatShareImage       `json:"images"`
	BGM           *WechatShareBGM          `json:"bgm,omitempty"`
}

var (
	wechatShareURLPattern = regexp.MustCompile(`https?://[^\s<>"]+`)
	validShortIDPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{4,128}$`)
)

const trailingSharePunctuation = "，。！？；：、）】》」』”’)]},.!?;:'\"`>~"

// ExtractWechatShareShortID extracts the WeChat Channels share short ID from:
//   - https://weixin.qq.com/sph/<id>
//   - https://channels.weixin.qq.com/finder-preview/pages/sph?id=<id>
//   - Chinese share text containing either URL form (stripping trailing punctuation)
func ExtractWechatShareShortID(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}

	candidates := wechatShareURLPattern.FindAllString(trimmed, -1)
	if len(candidates) == 0 {
		// Also support bare host/path without explicit scheme.
		if strings.Contains(strings.ToLower(trimmed), "weixin.qq.com/sph/") ||
			strings.Contains(strings.ToLower(trimmed), "channels.weixin.qq.com/finder-preview/pages/sph") {
			candidates = []string{"https://" + strings.TrimLeft(trimmed, "/")}
		}
	}

	for _, candidate := range candidates {
		cleaned := cleanExtractedURL(candidate)
		if id, ok := parseWechatShareURLShortID(cleaned); ok {
			return id, true
		}
	}
	return "", false
}

func cleanExtractedURL(raw string) string {
	// Trim any Chinese/ASCII trailing punctuation or text stuck to the URL.
	s := strings.TrimSpace(raw)
	for len(s) > 0 {
		// Stop before non-ASCII characters (e.g. Chinese text immediately after URL without space).
		if idx := strings.IndexFunc(s, func(r rune) bool { return r > 0x7e }); idx >= 0 {
			s = s[:idx]
		}
		trimmed := strings.TrimRight(s, trailingSharePunctuation)
		if trimmed == s {
			break
		}
		s = trimmed
	}
	return s
}

func parseWechatShareURLShortID(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	switch host {
	case "weixin.qq.com":
		path := strings.Trim(u.Path, "/")
		parts := strings.Split(path, "/")
		if len(parts) >= 2 && strings.EqualFold(parts[0], "sph") {
			id := strings.TrimRight(strings.TrimSpace(parts[1]), trailingSharePunctuation)
			if validShortIDPattern.MatchString(id) {
				return id, true
			}
		}
	case "channels.weixin.qq.com":
		path := strings.TrimSuffix(strings.ToLower(u.Path), "/")
		if path == "/finder-preview/pages/sph" {
			id := strings.TrimRight(strings.TrimSpace(u.Query().Get("id")), trailingSharePunctuation)
			if validShortIDPattern.MatchString(id) {
				return id, true
			}
		}
	}
	return "", false
}

// YuanbaoClient resolves WeChat Channels share links via the two-step Tencent
// Yuanbao + Channels finder-preview flow with built-in serial rate limiting.
type YuanbaoClient struct {
	httpClient       *http.Client
	yuanbaoBaseURL   string
	channelsBaseURL  string
	minParseInterval time.Duration

	parseSem    chan struct{}
	lastParseAt time.Time
	now         func() time.Time
}

// NewYuanbaoClient creates a YuanbaoClient using httpClient (or a default
// timeout-bounded client when nil).
func NewYuanbaoClient(httpClient *http.Client) *YuanbaoClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 25 * time.Second}
	}
	return &YuanbaoClient{
		httpClient:       httpClient,
		yuanbaoBaseURL:   defaultYuanbaoBaseURL,
		channelsBaseURL:  defaultChannelsBaseURL,
		minParseInterval: defaultYuanbaoParseDelay,
		parseSem:         make(chan struct{}, 1),
		now:              time.Now,
	}
}

// ParseShareLink parses a WeChat Channels share link or share text.
//
// When cookieHeader is empty, it performs an anonymous preview request against
// channels.weixin.qq.com and sets RequiresLogin=true if no direct media URLs
// are available.
//
// When cookieHeader is non-empty, it executes:
//   - Step 1 (serialized & rate-limited): POST yuanbao /api/weixin/get_parse_result
//   - Step 2 (strictly without Yuanbao cookies): POST channels /finder-preview/api/feed/get_feed_info
//
// If Step 1 reports an expired/rejected Yuanbao session, ParseShareLink falls
// back to the anonymous preview and returns it with RequiresLogin=true and
// AuthExpired=true so the UI can show the preview card with a re-login banner;
// if the anonymous preview also fails, it returns a wrapped ErrYuanbaoAuthExpired.
func (yc *YuanbaoClient) ParseShareLink(ctx context.Context, rawInput string, cookieHeader string) (*WechatShareInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	shortID, ok := ExtractWechatShareShortID(rawInput)
	if !ok {
		return nil, errors.New("未识别到有效的微信视频号分享链接（支持 weixin.qq.com/sph/... 或 finder-preview/pages/sph?id=...）")
	}

	cookieHeader = strings.TrimSpace(cookieHeader)
	if cookieHeader == "" {
		info, err := yc.fetchAnonymousPreview(ctx, shortID)
		if err != nil {
			return nil, err
		}
		if len(info.Videos) == 0 && len(info.Images) == 0 {
			info.RequiresLogin = true
		}
		return info, nil
	}

	token, exportID, playableURL, err := yc.step1ParseResult(ctx, shortID, cookieHeader)
	if err != nil {
		if IsAuthExpiredError(err) {
			if preview, previewErr := yc.fetchAnonymousPreview(ctx, shortID); previewErr == nil && preview != nil {
				preview.RequiresLogin = true
				preview.AuthExpired = true
				return preview, nil
			}
			return nil, fmt.Errorf("%w: 腾讯元宝登录已过期，请重新登录", ErrYuanbaoAuthExpired)
		}
		return nil, err
	}

	info, err := yc.step2FetchFeedInfo(ctx, shortID, token, exportID, playableURL)
	if err != nil {
		return nil, err
	}
	if info.ShortID == "" {
		info.ShortID = shortID
	}
	if info.ExportID == "" {
		info.ExportID = exportID
	}
	if len(info.Videos) == 0 && len(info.Images) == 0 {
		info.RequiresLogin = true
	}
	return info, nil
}

func (yc *YuanbaoClient) fetchAnonymousPreview(ctx context.Context, shortID string) (*WechatShareInfo, error) {
	endpoint := strings.TrimRight(yc.channelsBaseURL, "/") + "/finder-preview/api/feed/get_feed_info"
	reqBody := map[string]any{
		"baseReq":  map[string]string{"generalToken": ""},
		"shortUri": shortID,
	}
	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://channels.weixin.qq.com")
	req.Header.Set("Referer", fmt.Sprintf("https://channels.weixin.qq.com/finder-preview/pages/sph?id=%s", url.QueryEscape(shortID)))
	req.Header.Set("User-Agent", yuanbaoUserAgent)
	req.Header.Del("Cookie")

	respBytes, statusCode, err := yc.doJSONRequest(req)
	if err != nil {
		return nil, fmt.Errorf("获取视频号预览信息失败: %w", err)
	}
	if statusCode < 200 || statusCode >= 300 {
		return nil, fmt.Errorf("获取视频号预览信息失败: HTTP %d", statusCode)
	}

	info, err := parseFinderPreviewResponse(respBytes, shortID)
	if err != nil {
		return nil, err
	}
	return info, nil
}

func (yc *YuanbaoClient) step1ParseResult(ctx context.Context, shortID, cookieHeader string) (token, exportID, playableURL string, err error) {
	if err := yc.acquireParseSlot(ctx); err != nil {
		return "", "", "", err
	}
	defer yc.releaseParseSlot()

	endpoint := strings.TrimRight(yc.yuanbaoBaseURL, "/") + "/api/weixin/get_parse_result"
	reqBody := map[string]any{
		"type":  "video_channel_url",
		"url":   fmt.Sprintf("https://weixin.qq.com/sph/%s", shortID),
		"scene": 1,
	}
	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", "", "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://yuanbao.tencent.com")
	req.Header.Set("Referer", "https://yuanbao.tencent.com/")
	req.Header.Set("x-source", "web")
	req.Header.Set("User-Agent", yuanbaoUserAgent)
	req.Header.Set("Cookie", cookieHeader)

	respBytes, statusCode, err := yc.doJSONRequest(req)
	if err != nil {
		return "", "", "", fmt.Errorf("请求腾讯元宝解析接口失败: %w", err)
	}
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		return "", "", "", fmt.Errorf("%w: HTTP %d", ErrYuanbaoAuthExpired, statusCode)
	}
	if statusCode < 200 || statusCode >= 300 {
		return "", "", "", fmt.Errorf("腾讯元宝解析接口返回异常状态: HTTP %d", statusCode)
	}

	var envelope struct {
		Code    any             `json:"code"`
		Ret     any             `json:"ret"`
		ErrCode any             `json:"errCode"`
		ErrCd   any             `json:"errcode"`
		Msg     string          `json:"msg"`
		Message string          `json:"message"`
		ErrMsg  string          `json:"errMsg"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &envelope); err != nil {
		return "", "", "", fmt.Errorf("解析腾讯元宝响应失败: %w", err)
	}

	for _, rawCode := range []any{envelope.Code, envelope.Ret, envelope.ErrCode, envelope.ErrCd} {
		code, ok := parseOptionalInt64(rawCode)
		if !ok {
			continue
		}
		if isYuanbaoAuthExpiredCode(code) {
			return "", "", "", fmt.Errorf("%w: code=%d", ErrYuanbaoAuthExpired, code)
		}
		if code != 0 && code != 200 {
			msg := firstNonEmpty(envelope.Msg, envelope.Message, envelope.ErrMsg)
			if msg != "" {
				return "", "", "", fmt.Errorf("腾讯元宝解析失败 (code=%d): %s", code, msg)
			}
			return "", "", "", fmt.Errorf("腾讯元宝解析失败 (code=%d)", code)
		}
	}

	var data struct {
		PlayableURL  string `json:"playable_url"`
		PlayableURL2 string `json:"playableUrl"`
		WxExportID   string `json:"wx_export_id"`
		ExportID     string `json:"export_id"`
		ExportID2    string `json:"exportId"`
		GeneralToken string `json:"general_token"`
		GeneralTok2  string `json:"generalToken"`
		Token        string `json:"token"`
	}
	if len(envelope.Data) > 0 && string(bytes.TrimSpace(envelope.Data)) != "null" {
		_ = json.Unmarshal(envelope.Data, &data)
	}

	playableURL = strings.TrimSpace(firstNonEmpty(data.PlayableURL, data.PlayableURL2))
	if playableURL != "" {
		if parsedPlayable, parseErr := url.Parse(playableURL); parseErr == nil {
			q := parsedPlayable.Query()
			token = strings.TrimSpace(firstNonEmpty(q.Get("token"), q.Get("generalToken")))
			exportID = strings.TrimSpace(firstNonEmpty(q.Get("eid"), q.Get("exportId")))
		}
	}
	if token == "" {
		token = strings.TrimSpace(firstNonEmpty(data.GeneralToken, data.GeneralTok2, data.Token))
	}
	if exportID == "" {
		exportID = strings.TrimSpace(firstNonEmpty(data.WxExportID, data.ExportID, data.ExportID2))
	}

	if token == "" || exportID == "" {
		return "", "", "", errors.New("腾讯元宝未返回有效的视频解析凭证，该内容可能为私密/已删除或接口暂不可用")
	}
	return token, exportID, playableURL, nil
}

func (yc *YuanbaoClient) step2FetchFeedInfo(ctx context.Context, shortID, generalToken, exportID, playableURL string) (*WechatShareInfo, error) {
	rid := randomHex(8)
	endpoint := strings.TrimRight(yc.channelsBaseURL, "/") +
		"/finder-preview/api/feed/get_feed_info?_rid=" + url.QueryEscape(rid) +
		"&_pageUrl=" + url.QueryEscape("https://channels.weixin.qq.com/finder-preview/pages/feed")

	reqBody := map[string]any{
		"baseReq":  map[string]string{"generalToken": generalToken},
		"exportId": exportID,
	}
	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	referer := strings.TrimSpace(playableURL)
	if referer == "" {
		referer = "https://channels.weixin.qq.com/finder-preview/pages/feed"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://channels.weixin.qq.com")
	req.Header.Set("Referer", referer)
	req.Header.Set("User-Agent", yuanbaoUserAgent)
	// Strictly never forward Yuanbao cookies to channels.weixin.qq.com.
	req.Header.Del("Cookie")

	respBytes, statusCode, err := yc.doJSONRequest(req)
	if err != nil {
		return nil, fmt.Errorf("获取视频号详情失败: %w", err)
	}
	if statusCode < 200 || statusCode >= 300 {
		return nil, fmt.Errorf("获取视频号详情失败: HTTP %d", statusCode)
	}

	return parseFinderPreviewResponse(respBytes, shortID)
}

func (yc *YuanbaoClient) acquireParseSlot(ctx context.Context) error {
	select {
	case yc.parseSem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}

	if yc.minParseInterval > 0 && !yc.lastParseAt.IsZero() {
		now := yc.now()
		wait := yc.minParseInterval - now.Sub(yc.lastParseAt)
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				<-yc.parseSem
				return ctx.Err()
			}
		}
	}
	yc.lastParseAt = yc.now()
	return nil
}

func (yc *YuanbaoClient) releaseParseSlot() {
	<-yc.parseSem
}

func (yc *YuanbaoClient) doJSONRequest(req *http.Request) ([]byte, int, error) {
	resp, err := yc.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxYuanbaoBodyBytes))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

func isYuanbaoAuthExpiredCode(code int64) bool {
	switch code {
	case 20000, 401, 1001, 20036:
		return true
	default:
		return false
	}
}

type finderPreviewVideoDetail struct {
	VideoURL     string `json:"videoUrl"`
	URL          string `json:"url"`
	Width        any    `json:"width"`
	Height       any    `json:"height"`
	DurationMs   any    `json:"durationMs"`
	Duration     any    `json:"duration"`
	VideoPlayLen any    `json:"videoPlayLen"`
	FileSize     any    `json:"fileSize"`
	Size         any    `json:"size"`
}

type finderPreviewPicItem struct {
	URL     string `json:"url"`
	ImgURL  string `json:"imgUrl"`
	FullURL string `json:"fullUrl"`
	Width   any    `json:"width"`
	Height  any    `json:"height"`
}

type finderPreviewBGM struct {
	Title    string `json:"title"`
	SongName string `json:"songName"`
	Name     string `json:"name"`
	Author   string `json:"author"`
	Singer   string `json:"singer"`
	Artist   string `json:"artist"`
	BGMURL   string `json:"bgmUrl"`
	URL      string `json:"url"`
	AudioURL string `json:"audioUrl"`
}

type finderPreviewAuthor struct {
	Nickname   string `json:"nickname"`
	Name       string `json:"name"`
	AuthorName string `json:"authorName"`
	HeadImgURL string `json:"headImgUrl"`
	AvatarURL  string `json:"avatarUrl"`
	Avatar     string `json:"avatar"`
	HeadURL    string `json:"headUrl"`
	HeadURL2   string `json:"head_url"`
}

type finderPreviewFeedInfo struct {
	ExportID      string                    `json:"exportId"`
	ID            string                    `json:"id"`
	ObjectID      string                    `json:"objectId"`
	Title         string                    `json:"title"`
	Description   string                    `json:"description"`
	Desc          string                    `json:"desc"`
	CoverURL      string                    `json:"coverUrl"`
	ThumbURL      string                    `json:"thumbUrl"`
	FullThumbURL  string                    `json:"fullThumbUrl"`
	CreateTime    any                       `json:"createTime"`
	PublishTime   any                       `json:"publishTime"`
	LikeCount     any                       `json:"likeCount"`
	CommentCount  any                       `json:"commentCount"`
	FavCount      any                       `json:"favCount"`
	ForwardCount  any                       `json:"forwardCount"`
	MediaType     any                       `json:"mediaType"`
	VideoURL      string                    `json:"videoUrl"`
	Width         any                       `json:"width"`
	Height        any                       `json:"height"`
	VideoWidth    any                       `json:"videoWidth"`
	VideoHeight   any                       `json:"videoHeight"`
	DurationMs    any                       `json:"durationMs"`
	Duration      any                       `json:"duration"`
	VideoPlayLen  any                       `json:"videoPlayLen"`
	FileSize      any                       `json:"fileSize"`
	Size          any                       `json:"size"`
	H264VideoInfo *finderPreviewVideoDetail `json:"h264VideoInfo"`
	H265VideoInfo *finderPreviewVideoDetail `json:"h265VideoInfo"`
	PicInfo       []finderPreviewPicItem    `json:"picInfo"`
	ImgList       []finderPreviewPicItem    `json:"imgList"`
	Images        []finderPreviewPicItem    `json:"images"`
	BGMInfo       *finderPreviewBGM         `json:"bgmInfo"`
	AuthorInfo    *finderPreviewAuthor      `json:"authorInfo"`
}

func parseFinderPreviewResponse(respBytes []byte, shortID string) (*WechatShareInfo, error) {
	var envelope struct {
		ErrCode any    `json:"errCode"`
		ErrCd   any    `json:"errcode"`
		Ret     any    `json:"ret"`
		ErrMsg  string `json:"errMsg"`
		Msg     string `json:"msg"`
		Data    *struct {
			FeedInfo   *finderPreviewFeedInfo `json:"feedInfo"`
			AuthorInfo *finderPreviewAuthor   `json:"authorInfo"`
		} `json:"data"`
		FeedInfo   *finderPreviewFeedInfo `json:"feedInfo"`
		AuthorInfo *finderPreviewAuthor   `json:"authorInfo"`
	}
	if err := json.Unmarshal(respBytes, &envelope); err != nil {
		return nil, fmt.Errorf("解析视频号详情响应失败: %w", err)
	}

	for _, rawCode := range []any{envelope.ErrCode, envelope.ErrCd, envelope.Ret} {
		code, ok := parseOptionalInt64(rawCode)
		if ok && code != 0 {
			msg := firstNonEmpty(envelope.ErrMsg, envelope.Msg)
			if msg != "" {
				return nil, fmt.Errorf("视频号详情接口返回错误 (errCode=%d): %s", code, msg)
			}
			return nil, fmt.Errorf("视频号详情接口返回错误 (errCode=%d)", code)
		}
	}

	var feed *finderPreviewFeedInfo
	var author *finderPreviewAuthor
	if envelope.Data != nil {
		feed = envelope.Data.FeedInfo
		author = envelope.Data.AuthorInfo
	}
	if feed == nil {
		feed = envelope.FeedInfo
	}
	if author == nil {
		author = envelope.AuthorInfo
	}
	if feed == nil {
		return nil, errors.New("未获取到视频号作品信息，该链接可能已失效或为私密内容")
	}
	if author == nil {
		author = feed.AuthorInfo
	}

	info := &WechatShareInfo{
		ShortID:      shortID,
		ExportID:     strings.TrimSpace(firstNonEmpty(feed.ExportID, feed.ID, feed.ObjectID)),
		Title:        strings.TrimSpace(firstNonEmpty(feed.Description, feed.Desc, feed.Title)),
		CoverURL:     strings.TrimSpace(firstNonEmpty(feed.CoverURL, feed.FullThumbURL, feed.ThumbURL)),
		PublishTime:  parseFlexInt64(firstNonNil(feed.PublishTime, feed.CreateTime)),
		LikeCount:    parseFlexInt64(feed.LikeCount),
		CommentCount: parseFlexInt64(feed.CommentCount),
		FavCount:     parseFlexInt64(feed.FavCount),
		ForwardCount: parseFlexInt64(feed.ForwardCount),
		MediaType:    int(parseFlexInt64(feed.MediaType)),
		Videos:       make([]WechatShareVideoOption, 0),
		Images:       make([]WechatShareImage, 0),
	}

	if author != nil {
		info.Author = strings.TrimSpace(firstNonEmpty(author.Nickname, author.Name, author.AuthorName))
		info.AuthorAvatar = strings.TrimSpace(firstNonEmpty(author.HeadImgURL, author.AvatarURL, author.Avatar, author.HeadURL, author.HeadURL2))
	}

	defaultWidth := int(parseFlexInt64(firstNonNil(feed.VideoWidth, feed.Width)))
	defaultHeight := int(parseFlexInt64(firstNonNil(feed.VideoHeight, feed.Height)))
	defaultDuration := parseDurationMs(feed.DurationMs, feed.Duration, feed.VideoPlayLen)
	defaultSize := parseFlexInt64(firstNonNil(feed.FileSize, feed.Size))

	seenVideoURLs := make(map[string]struct{}, 3)
	addVideoOption := func(id, label, codec, rawURL string, w, h int, durMs, sizeBytes int64) {
		u := strings.TrimSpace(rawURL)
		if u == "" {
			return
		}
		if _, exists := seenVideoURLs[u]; exists {
			return
		}
		seenVideoURLs[u] = struct{}{}
		if w <= 0 {
			w = defaultWidth
		}
		if h <= 0 {
			h = defaultHeight
		}
		if durMs <= 0 {
			durMs = defaultDuration
		}
		if sizeBytes <= 0 {
			sizeBytes = defaultSize
		}
		info.Videos = append(info.Videos, WechatShareVideoOption{
			ID:         id,
			Label:      label,
			Codec:      codec,
			URL:        u,
			Width:      w,
			Height:     h,
			DurationMs: durMs,
			SizeBytes:  sizeBytes,
		})
	}

	if feed.H264VideoInfo != nil {
		v := feed.H264VideoInfo
		addVideoOption(
			"h264",
			"H.264 高清 (兼容优先)",
			"h264",
			firstNonEmpty(v.VideoURL, v.URL),
			int(parseFlexInt64(v.Width)),
			int(parseFlexInt64(v.Height)),
			parseDurationMs(v.DurationMs, v.Duration, v.VideoPlayLen),
			parseFlexInt64(firstNonNil(v.FileSize, v.Size)),
		)
	}
	if feed.H265VideoInfo != nil {
		v := feed.H265VideoInfo
		addVideoOption(
			"h265",
			"H.265 高清 (体积更小)",
			"h265",
			firstNonEmpty(v.VideoURL, v.URL),
			int(parseFlexInt64(v.Width)),
			int(parseFlexInt64(v.Height)),
			parseDurationMs(v.DurationMs, v.Duration, v.VideoPlayLen),
			parseFlexInt64(firstNonNil(v.FileSize, v.Size)),
		)
	}
	if strings.TrimSpace(feed.VideoURL) != "" {
		addVideoOption("default", "默认高清", "default", feed.VideoURL, defaultWidth, defaultHeight, defaultDuration, defaultSize)
	}

	rawPics := feed.PicInfo
	if len(rawPics) == 0 {
		rawPics = feed.ImgList
	}
	if len(rawPics) == 0 {
		rawPics = feed.Images
	}
	seenPics := make(map[string]struct{}, len(rawPics))
	for _, pic := range rawPics {
		u := strings.TrimSpace(firstNonEmpty(pic.FullURL, pic.URL, pic.ImgURL))
		if u == "" {
			continue
		}
		if _, exists := seenPics[u]; exists {
			continue
		}
		seenPics[u] = struct{}{}
		info.Images = append(info.Images, WechatShareImage{
			Index:  len(info.Images),
			URL:    u,
			Width:  int(parseFlexInt64(pic.Width)),
			Height: int(parseFlexInt64(pic.Height)),
		})
	}
	if info.CoverURL == "" && len(info.Images) > 0 {
		info.CoverURL = info.Images[0].URL
	}

	if feed.BGMInfo != nil {
		bgmURL := strings.TrimSpace(firstNonEmpty(feed.BGMInfo.BGMURL, feed.BGMInfo.URL, feed.BGMInfo.AudioURL))
		if bgmURL != "" {
			info.BGM = &WechatShareBGM{
				Title:  strings.TrimSpace(firstNonEmpty(feed.BGMInfo.Title, feed.BGMInfo.SongName, feed.BGMInfo.Name)),
				Author: strings.TrimSpace(firstNonEmpty(feed.BGMInfo.Author, feed.BGMInfo.Singer, feed.BGMInfo.Artist)),
				URL:    bgmURL,
			}
		}
	}

	if info.MediaType == 0 {
		if len(info.Images) > 0 && len(info.Videos) == 0 {
			info.MediaType = 2
		} else if len(info.Videos) > 0 {
			info.MediaType = 4
		}
	}

	return info, nil
}

func parseDurationMs(durationMs, duration, playLenSec any) int64 {
	if ms := parseFlexInt64(durationMs); ms > 0 {
		return ms
	}
	if d := parseFlexInt64(duration); d > 0 {
		return d
	}
	if sec := parseFlexInt64(playLenSec); sec > 0 {
		return sec * 1000
	}
	return 0
}

func parseOptionalInt64(v any) (int64, bool) {
	switch val := v.(type) {
	case nil:
		return 0, false
	case float64:
		return int64(val), true
	case int64:
		return val, true
	case int:
		return int64(val), true
	case json.Number:
		n, err := val.Int64()
		if err == nil {
			return n, true
		}
		f, err := val.Float64()
		if err == nil {
			return int64(f), true
		}
		return 0, false
	case string:
		s := strings.TrimSpace(val)
		if s == "" {
			return 0, false
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func parseFlexInt64(v any) int64 {
	n, _ := parseOptionalInt64(v)
	return n
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func firstNonNil(values ...any) any {
	for _, v := range values {
		if v != nil {
			return v
		}
	}
	return nil
}

func randomHex(numBytes int) string {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf)
}
