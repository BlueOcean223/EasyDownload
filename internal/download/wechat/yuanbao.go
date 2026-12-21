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
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultYuanbaoBaseURL    = "https://yuanbao.tencent.com"
	defaultChannelsBaseURL   = "https://channels.weixin.qq.com"
	defaultYuanbaoParseDelay = 5 * time.Second
	defaultSizeProbeTimeout  = 2500 * time.Millisecond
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
	MaskedUserID    string `json:"maskedUserId,omitempty"`
	ChromeAvailable bool   `json:"chromeAvailable"`
	ChromePath      string `json:"chromePath"`
}

// MaskYuanbaoUserID extracts hy_user from a cookie header and returns a masked
// identifier such as "***1234" (last 4 characters only). It never exposes the
// full user ID or hy_token.
func MaskYuanbaoUserID(cookieHeader string) string {
	userID := strings.TrimSpace(extractCookieField(cookieHeader, "hy_user"))
	if userID == "" {
		return ""
	}
	runes := []rune(userID)
	if len(runes) <= 4 {
		return "***"
	}
	return "***" + string(runes[len(runes)-4:])
}

func extractCookieField(cookieHeader, key string) string {
	key = strings.TrimSpace(key)
	if key == "" || strings.TrimSpace(cookieHeader) == "" {
		return ""
	}
	for _, part := range strings.Split(cookieHeader, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		eq := strings.IndexByte(part, '=')
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(part[:eq])
		if name != key {
			continue
		}
		val := strings.TrimSpace(part[eq+1:])
		val = strings.Trim(val, `"'`)
		if val != "" {
			return val
		}
	}
	return ""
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
	ShortID         string                   `json:"shortId"`
	ExportID        string                   `json:"exportId"`
	Title           string                   `json:"title"`
	Author          string                   `json:"author"`
	AuthorAvatar    string                   `json:"authorAvatar"`
	CoverURL        string                   `json:"coverUrl"`
	Location        string                   `json:"location,omitempty"`
	PublishTime     int64                    `json:"publishTime"`
	LikeCount       int64                    `json:"likeCount"`
	LikeCountFmt    string                   `json:"likeCountFmt,omitempty"`
	CommentCount    int64                    `json:"commentCount"`
	CommentCountFmt string                   `json:"commentCountFmt,omitempty"`
	FavCount        int64                    `json:"favCount"`
	FavCountFmt     string                   `json:"favCountFmt,omitempty"`
	ForwardCount    int64                    `json:"forwardCount"`
	ForwardCountFmt string                   `json:"forwardCountFmt,omitempty"`
	MediaType       int                      `json:"mediaType"` // 4=video, 2=image
	RequiresLogin   bool                     `json:"requiresLogin"`
	AuthExpired     bool                     `json:"authExpired"`
	Videos          []WechatShareVideoOption `json:"videos"`
	Images          []WechatShareImage       `json:"images"`
	BGM             *WechatShareBGM          `json:"bgm,omitempty"`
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
	httpClient         *http.Client
	yuanbaoBaseURL     string
	channelsBaseURL    string
	minParseInterval   time.Duration
	sizeProbeTimeout   time.Duration
	allowLoopbackProbe bool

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
		sizeProbeTimeout: defaultSizeProbeTimeout,
		parseSem:         make(chan struct{}, 1),
		now:              time.Now,
	}
}

type step1FallbackMeta struct {
	Author     string
	AuthorIcon string
	CoverURL   string
	Desc       string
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

	token, exportID, playableURL, fallbackMeta, err := yc.step1ParseResult(ctx, shortID, cookieHeader)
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
	applyStep1FallbackMeta(info, fallbackMeta)
	yc.probeMissingVideoSizes(ctx, info)
	if len(info.Videos) == 0 && len(info.Images) == 0 {
		info.RequiresLogin = true
	}
	return info, nil
}

func applyStep1FallbackMeta(info *WechatShareInfo, fb step1FallbackMeta) {
	if info == nil {
		return
	}
	if info.Title == "" && fb.Desc != "" {
		info.Title = NormalizeSingleLineTitle(fb.Desc)
	}
	if info.Author == "" && fb.Author != "" {
		info.Author = NormalizeSingleLineTitle(fb.Author)
	}
	if info.AuthorAvatar == "" && fb.AuthorIcon != "" {
		info.AuthorAvatar = strings.TrimSpace(fb.AuthorIcon)
	}
	if info.CoverURL == "" && fb.CoverURL != "" {
		info.CoverURL = strings.TrimSpace(fb.CoverURL)
	}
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

	respBytes, statusCode, err := yc.doJSONRequest(req, true)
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

func (yc *YuanbaoClient) step1ParseResult(ctx context.Context, shortID, cookieHeader string) (token, exportID, playableURL string, fallback step1FallbackMeta, err error) {
	if err := yc.acquireParseSlot(ctx); err != nil {
		return "", "", "", step1FallbackMeta{}, err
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
		return "", "", "", step1FallbackMeta{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", "", "", step1FallbackMeta{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://yuanbao.tencent.com")
	req.Header.Set("Referer", "https://yuanbao.tencent.com/")
	req.Header.Set("x-source", "web")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("User-Agent", yuanbaoUserAgent)
	req.Header.Set("Cookie", cookieHeader)
	if hyUser := extractCookieField(cookieHeader, "hy_user"); hyUser != "" {
		req.Header.Set("X-Id", hyUser)
		req.Header.Set("T-Userid", hyUser)
	}

	respBytes, statusCode, err := yc.doJSONRequest(req, false)
	if err != nil {
		return "", "", "", step1FallbackMeta{}, fmt.Errorf("请求腾讯元宝解析接口失败: %w", err)
	}
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		return "", "", "", step1FallbackMeta{}, fmt.Errorf("%w: HTTP %d", ErrYuanbaoAuthExpired, statusCode)
	}
	if statusCode < 200 || statusCode >= 300 {
		return "", "", "", step1FallbackMeta{}, fmt.Errorf("腾讯元宝解析接口返回异常状态: HTTP %d", statusCode)
	}

	var envelope struct {
		Code    any    `json:"code"`
		Ret     any    `json:"ret"`
		ErrCode any    `json:"errCode"`
		ErrCd   any    `json:"errcode"`
		Msg     string `json:"msg"`
		Message string `json:"message"`
		ErrMsg  string `json:"errMsg"`
		Error   *struct {
			Code    any    `json:"code"`
			Msg     string `json:"msg"`
			Message string `json:"message"`
		} `json:"error"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &envelope); err != nil {
		return "", "", "", step1FallbackMeta{}, fmt.Errorf("解析腾讯元宝响应失败: %w", err)
	}

	codes := []any{envelope.Code, envelope.Ret, envelope.ErrCode, envelope.ErrCd}
	nestedErrMsg := ""
	if envelope.Error != nil {
		codes = append(codes, envelope.Error.Code)
		nestedErrMsg = firstNonEmpty(envelope.Error.Message, envelope.Error.Msg)
	}
	for _, rawCode := range codes {
		code, ok := parseOptionalInt64(rawCode)
		if !ok {
			continue
		}
		if isYuanbaoAuthExpiredCode(code) {
			return "", "", "", step1FallbackMeta{}, fmt.Errorf("%w: code=%d", ErrYuanbaoAuthExpired, code)
		}
		if code != 0 && code != 200 {
			msg := firstNonEmpty(envelope.Msg, envelope.Message, envelope.ErrMsg, nestedErrMsg)
			if msg != "" {
				return "", "", "", step1FallbackMeta{}, fmt.Errorf("腾讯元宝解析失败 (code=%d): %s", code, msg)
			}
			return "", "", "", step1FallbackMeta{}, fmt.Errorf("腾讯元宝解析失败 (code=%d)", code)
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
		Author       string `json:"author"`
		Nickname     string `json:"nickname"`
		AuthorIcon   string `json:"author_icon"`
		AuthorIcon2  string `json:"authorIcon"`
		HeadImgURL   string `json:"head_img_url"`
		CoverURL     string `json:"cover_url"`
		CoverURL2    string `json:"coverUrl"`
		Desc         string `json:"desc"`
		Description  string `json:"description"`
		Title        string `json:"title"`
	}
	if len(envelope.Data) > 0 && string(bytes.TrimSpace(envelope.Data)) != "null" {
		_ = json.Unmarshal(envelope.Data, &data)
	}

	fallback = step1FallbackMeta{
		Author:     firstNonEmpty(data.Author, data.Nickname),
		AuthorIcon: firstNonEmpty(data.AuthorIcon, data.AuthorIcon2, data.HeadImgURL),
		CoverURL:   firstNonEmpty(data.CoverURL, data.CoverURL2),
		Desc:       firstNonEmpty(data.Desc, data.Description, data.Title),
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
		return "", "", "", step1FallbackMeta{}, errors.New("腾讯元宝未返回有效的视频解析凭证，该内容可能为私密/已删除或接口暂不可用")
	}
	return token, exportID, playableURL, fallback, nil
}

func (yc *YuanbaoClient) step2FetchFeedInfo(ctx context.Context, shortID, generalToken, exportID, playableURL string) (*WechatShareInfo, error) {
	rid := fmt.Sprintf("%x-%s", yc.now().Unix(), randomHex(4))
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
	referer := "https://channels.weixin.qq.com/finder-preview/pages/feed"
	if isChannelsWeixinReferer(playableURL) {
		referer = strings.TrimSpace(playableURL)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://channels.weixin.qq.com")
	req.Header.Set("Referer", referer)
	req.Header.Set("User-Agent", yuanbaoUserAgent)
	// Strictly never forward Yuanbao cookies or Yuanbao user headers to channels.weixin.qq.com.
	req.Header.Del("Cookie")
	req.Header.Del("X-Id")
	req.Header.Del("T-Userid")

	respBytes, statusCode, err := yc.doJSONRequest(req, true)
	if err != nil {
		return nil, fmt.Errorf("获取视频号详情失败: %w", err)
	}
	if statusCode < 200 || statusCode >= 300 {
		return nil, fmt.Errorf("获取视频号详情失败: HTTP %d", statusCode)
	}

	return parseFinderPreviewResponse(respBytes, shortID)
}

func isChannelsWeixinReferer(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil {
		return false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "https" && scheme != "http" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	return host == "channels.weixin.qq.com"
}

func (yc *YuanbaoClient) probeMissingVideoSizes(ctx context.Context, info *WechatShareInfo) {
	if info == nil || len(info.Videos) == 0 {
		return
	}
	var targets []int
	for i, opt := range info.Videos {
		if opt.SizeBytes > 0 {
			continue
		}
		if opt.Codec != "h264" && opt.Codec != "h265" {
			continue
		}
		if yc.allowLoopbackProbe {
			if !IsValidVideoURL(opt.URL) {
				continue
			}
		} else if ok, _ := IsValidDirectMediaURL(opt.URL); !ok {
			continue
		}
		targets = append(targets, i)
	}
	if len(targets) == 0 {
		return
	}

	timeout := yc.sizeProbeTimeout
	if timeout <= 0 {
		timeout = defaultSizeProbeTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	sizes := make([]int64, len(info.Videos))
	var wg sync.WaitGroup
	for _, idx := range targets {
		idx := idx
		targetURL := info.Videos[idx].URL
		wg.Add(1)
		go func() {
			defer wg.Done()
			if size := yc.probeMediaContentLength(probeCtx, targetURL); size > 0 {
				sizes[idx] = size
			}
		}()
	}
	wg.Wait()

	for _, idx := range targets {
		if sizes[idx] > 0 {
			info.Videos[idx].SizeBytes = sizes[idx]
		}
	}
}

func (yc *YuanbaoClient) probeMediaContentLength(ctx context.Context, rawURL string) int64 {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0
	}
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Referer", "https://channels.weixin.qq.com/")
	req.Header.Set("User-Agent", yuanbaoUserAgent)
	req.Header.Del("Cookie")

	client := yc.cookieFreeClient()
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return 0
	}
	if isRejectedMediaContentType(resp.Header.Get("Content-Type")) {
		return 0
	}
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		if slash := strings.LastIndex(cr, "/"); slash >= 0 && slash+1 < len(cr) {
			totalStr := strings.TrimSpace(cr[slash+1:])
			if totalStr != "*" && totalStr != "" {
				if n, err := strconv.ParseInt(totalStr, 10, 64); err == nil && n > 0 {
					return n
				}
			}
		}
	}
	if resp.StatusCode == http.StatusOK {
		if cl := strings.TrimSpace(resp.Header.Get("Content-Length")); cl != "" {
			if n, err := strconv.ParseInt(cl, 10, 64); err == nil && n > 1 {
				return n
			}
		}
	}
	return 0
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

func (yc *YuanbaoClient) cookieFreeClient() *http.Client {
	if yc.httpClient == nil {
		return &http.Client{Timeout: 25 * time.Second}
	}
	if yc.httpClient.Jar == nil {
		return yc.httpClient
	}
	cp := *yc.httpClient
	cp.Jar = nil
	return &cp
}

func (yc *YuanbaoClient) doJSONRequest(req *http.Request, cookieFree bool) ([]byte, int, error) {
	client := yc.httpClient
	if cookieFree {
		client = yc.cookieFreeClient()
	}
	resp, err := client.Do(req)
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
	Title             string `json:"title"`
	SongName          string `json:"songName"`
	MusicName         string `json:"musicName"`
	Name              string `json:"name"`
	Author            string `json:"author"`
	Singer            string `json:"singer"`
	Artist            string `json:"artist"`
	ArtistName        string `json:"artistName"`
	BGMURL            string `json:"bgmUrl"`
	MediaStreamingURL string `json:"mediaStreamingUrl"`
	MusicURL          string `json:"musicUrl"`
	URL               string `json:"url"`
	AudioURL          string `json:"audioUrl"`
}

type finderPreviewAuthor struct {
	Nickname    string `json:"nickname"`
	Name        string `json:"name"`
	AuthorName  string `json:"authorName"`
	HeadImgURL  string `json:"headImgUrl"`
	AvatarURL   string `json:"avatarUrl"`
	Avatar      string `json:"avatar"`
	HeadURL     string `json:"headUrl"`
	HeadURL2    string `json:"head_url"`
	AuthIconURL string `json:"authIconUrl"`
}

type finderPreviewJumpInfo struct {
	Wording  string `json:"wording"`
	Location string `json:"location"`
}

type finderPreviewSceneInfo struct {
	DynamicExportID string `json:"dynamicExportId"`
	ExportID        string `json:"exportId"`
}

type finderPreviewFeedInfo struct {
	ExportID        string                    `json:"exportId"`
	ID              string                    `json:"id"`
	ObjectID        string                    `json:"objectId"`
	Title           string                    `json:"title"`
	Description     string                    `json:"description"`
	Desc            string                    `json:"desc"`
	CoverURL        string                    `json:"coverUrl"`
	ThumbURL        string                    `json:"thumbUrl"`
	FullThumbURL    string                    `json:"fullThumbUrl"`
	CreateTime      any                       `json:"createTime"`
	PublishTime     any                       `json:"publishTime"`
	LikeCount       any                       `json:"likeCount"`
	LikeCountFmt    string                    `json:"likeCountFmt"`
	CommentCount    any                       `json:"commentCount"`
	CommentCountFmt string                    `json:"commentCountFmt"`
	FavCount        any                       `json:"favCount"`
	FavCountFmt     string                    `json:"favCountFmt"`
	ForwardCount    any                       `json:"forwardCount"`
	ForwardCountFmt string                    `json:"forwardCountFmt"`
	MediaType       any                       `json:"mediaType"`
	VideoURL        string                    `json:"videoUrl"`
	Width           any                       `json:"width"`
	Height          any                       `json:"height"`
	VideoWidth      any                       `json:"videoWidth"`
	VideoHeight     any                       `json:"videoHeight"`
	DurationMs      any                       `json:"durationMs"`
	Duration        any                       `json:"duration"`
	VideoPlayLen    any                       `json:"videoPlayLen"`
	FileSize        any                       `json:"fileSize"`
	Size            any                       `json:"size"`
	H264VideoInfo   *finderPreviewVideoDetail `json:"h264VideoInfo"`
	H265VideoInfo   *finderPreviewVideoDetail `json:"h265VideoInfo"`
	PicInfo         []finderPreviewPicItem    `json:"picInfo"`
	ImgList         []finderPreviewPicItem    `json:"imgList"`
	Images          []finderPreviewPicItem    `json:"images"`
	BGMInfo         *finderPreviewBGM         `json:"bgmInfo"`
	MusicInfo       *finderPreviewBGM         `json:"musicInfo"`
	JumpInfo        *finderPreviewJumpInfo    `json:"jumpInfo"`
	SceneInfo       *finderPreviewSceneInfo   `json:"sceneInfo"`
	AuthorInfo      *finderPreviewAuthor      `json:"authorInfo"`
}

func parseFinderDataErrMsg(raw json.RawMessage) (int64, string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, ""
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			cleaned := NormalizeSingleLineTitle(s)
			if cleaned != "" {
				return 1, cleaned
			}
		}
		return 0, ""
	}
	if trimmed[0] == '{' {
		var obj struct {
			Type    any    `json:"type"`
			Title   string `json:"title"`
			Content string `json:"content"`
			Msg     string `json:"msg"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return 0, ""
		}
		errType := parseFlexInt64(obj.Type)
		title := NormalizeSingleLineTitle(obj.Title)
		content := NormalizeSingleLineTitle(firstNonEmpty(obj.Content, obj.Msg, obj.Message))
		reason := ""
		switch {
		case title != "" && content != "" && title != content:
			reason = title + ": " + content
		case content != "":
			reason = content
		default:
			reason = title
		}
		return errType, reason
	}
	return 0, ""
}

func parseChineseCountFmt(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	s = strings.ReplaceAll(s, ",", "")
	s = strings.ReplaceAll(s, " ", "")
	s = strings.TrimRight(s, "+")
	if s == "" {
		return 0
	}

	multiplier := 1.0
	switch {
	case strings.HasSuffix(s, "亿"):
		multiplier = 100_000_000.0
		s = strings.TrimSuffix(s, "亿")
	case strings.HasSuffix(s, "万"):
		multiplier = 10_000.0
		s = strings.TrimSuffix(s, "万")
	case strings.HasSuffix(s, "w") || strings.HasSuffix(s, "W"):
		multiplier = 10_000.0
		s = s[:len(s)-1]
	case strings.HasSuffix(s, "千"):
		multiplier = 1_000.0
		s = strings.TrimSuffix(s, "千")
	case strings.HasSuffix(s, "k") || strings.HasSuffix(s, "K"):
		multiplier = 1_000.0
		s = s[:len(s)-1]
	}

	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0
	}
	return int64(math.Round(f * multiplier))
}

func resolveEngagementCount(rawCount any, rawFmt string) (int64, string) {
	fmtStr := strings.TrimSpace(rawFmt)
	count := parseFlexInt64(rawCount)
	if count == 0 && fmtStr != "" {
		count = parseChineseCountFmt(fmtStr)
	}
	return count, fmtStr
}

func parseFinderPreviewResponse(respBytes []byte, shortID string) (*WechatShareInfo, error) {
	var envelope struct {
		ErrCode any    `json:"errCode"`
		ErrCd   any    `json:"errcode"`
		Ret     any    `json:"ret"`
		ErrMsg  string `json:"errMsg"`
		Msg     string `json:"msg"`
		Data    *struct {
			ErrMsg     json.RawMessage         `json:"errMsg"`
			FeedInfo   *finderPreviewFeedInfo  `json:"feedInfo"`
			AuthorInfo *finderPreviewAuthor    `json:"authorInfo"`
			SceneInfo  *finderPreviewSceneInfo `json:"sceneInfo"`
			BGMInfo    *finderPreviewBGM       `json:"bgmInfo"`
			MusicInfo  *finderPreviewBGM       `json:"musicInfo"`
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
			msg := NormalizeSingleLineTitle(firstNonEmpty(envelope.ErrMsg, envelope.Msg))
			if msg != "" {
				return nil, fmt.Errorf("视频号详情接口返回错误 (errCode=%d): %s", code, msg)
			}
			return nil, fmt.Errorf("视频号详情接口返回错误 (errCode=%d)", code)
		}
	}

	var dataErrType int64
	var dataErrReason string
	var feed *finderPreviewFeedInfo
	var author *finderPreviewAuthor
	var dataScene *finderPreviewSceneInfo
	var dataBGM *finderPreviewBGM
	if envelope.Data != nil {
		dataErrType, dataErrReason = parseFinderDataErrMsg(envelope.Data.ErrMsg)
		feed = envelope.Data.FeedInfo
		author = envelope.Data.AuthorInfo
		dataScene = envelope.Data.SceneInfo
		dataBGM = envelope.Data.BGMInfo
		if dataBGM == nil {
			dataBGM = envelope.Data.MusicInfo
		}
	}
	if feed == nil {
		feed = envelope.FeedInfo
	}
	if author == nil {
		author = envelope.AuthorInfo
	}
	if feed == nil {
		if dataErrType != 0 {
			if dataErrReason != "" {
				return nil, fmt.Errorf("该视频号内容暂不可用: %s", dataErrReason)
			}
			return nil, fmt.Errorf("该视频号内容暂不可用 (type=%d)", dataErrType)
		}
		return nil, errors.New("未获取到视频号作品信息，该链接可能已失效或为私密内容")
	}
	if author == nil {
		author = feed.AuthorInfo
	}

	dynamicExportID := ""
	if feed.SceneInfo != nil {
		dynamicExportID = firstNonEmpty(feed.SceneInfo.DynamicExportID, feed.SceneInfo.ExportID)
	}
	if dynamicExportID == "" && dataScene != nil {
		dynamicExportID = firstNonEmpty(dataScene.DynamicExportID, dataScene.ExportID)
	}

	location := ""
	if feed.JumpInfo != nil {
		location = NormalizeSingleLineTitle(firstNonEmpty(feed.JumpInfo.Wording, feed.JumpInfo.Location))
	}

	likeCount, likeFmt := resolveEngagementCount(feed.LikeCount, feed.LikeCountFmt)
	commentCount, commentFmt := resolveEngagementCount(feed.CommentCount, feed.CommentCountFmt)
	favCount, favFmt := resolveEngagementCount(feed.FavCount, feed.FavCountFmt)
	forwardCount, forwardFmt := resolveEngagementCount(feed.ForwardCount, feed.ForwardCountFmt)

	info := &WechatShareInfo{
		ShortID:         shortID,
		ExportID:        strings.TrimSpace(firstNonEmpty(feed.ExportID, feed.ID, feed.ObjectID, dynamicExportID)),
		Title:           NormalizeSingleLineTitle(firstNonEmpty(feed.Description, feed.Desc, feed.Title)),
		CoverURL:        strings.TrimSpace(firstNonEmpty(feed.CoverURL, feed.FullThumbURL, feed.ThumbURL)),
		Location:        location,
		PublishTime:     parseFlexInt64(firstNonNil(feed.PublishTime, feed.CreateTime)),
		LikeCount:       likeCount,
		LikeCountFmt:    likeFmt,
		CommentCount:    commentCount,
		CommentCountFmt: commentFmt,
		FavCount:        favCount,
		FavCountFmt:     favFmt,
		ForwardCount:    forwardCount,
		ForwardCountFmt: forwardFmt,
		MediaType:       int(parseFlexInt64(feed.MediaType)),
		Videos:          make([]WechatShareVideoOption, 0),
		Images:          make([]WechatShareImage, 0),
	}

	if author != nil {
		info.Author = NormalizeSingleLineTitle(firstNonEmpty(author.Nickname, author.Name, author.AuthorName))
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

	bgmSrc := feed.BGMInfo
	if bgmSrc == nil {
		bgmSrc = feed.MusicInfo
	}
	if bgmSrc == nil {
		bgmSrc = dataBGM
	}
	if bgmSrc != nil {
		bgmURL := strings.TrimSpace(firstNonEmpty(bgmSrc.BGMURL, bgmSrc.MediaStreamingURL, bgmSrc.MusicURL, bgmSrc.URL, bgmSrc.AudioURL))
		if bgmURL != "" {
			info.BGM = &WechatShareBGM{
				Title:  NormalizeSingleLineTitle(firstNonEmpty(bgmSrc.Title, bgmSrc.SongName, bgmSrc.MusicName, bgmSrc.Name)),
				Author: NormalizeSingleLineTitle(firstNonEmpty(bgmSrc.Author, bgmSrc.Singer, bgmSrc.Artist, bgmSrc.ArtistName)),
				URL:    bgmURL,
			}
		}
	}

	if dataErrType != 0 && len(info.Videos) == 0 && len(info.Images) == 0 {
		if dataErrReason != "" {
			return nil, fmt.Errorf("该视频号内容暂不可用: %s", dataErrReason)
		}
		return nil, fmt.Errorf("该视频号内容暂不可用 (type=%d)", dataErrType)
	}

	if len(info.Images) > 0 && len(info.Videos) == 0 {
		info.MediaType = 2
	} else if info.MediaType == 0 && len(info.Videos) > 0 {
		info.MediaType = 4
	}

	return info, nil
}

func parseDurationMs(durationMs, duration, playLenSec any) int64 {
	if ms := parseFlexInt64(durationMs); ms > 0 {
		return ms
	}
	if sec, ok := parseOptionalFloat64(playLenSec); ok && sec > 0 {
		return int64(math.Round(sec * 1000))
	}
	if d, ok := parseOptionalFloat64(duration); ok && d > 0 {
		// Small second-scale durations (1..86400s, up to 24h) convert to ms;
		// larger integer values are already millisecond-scale.
		if d <= 86400 {
			return int64(math.Round(d * 1000))
		}
		return int64(math.Round(d))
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
