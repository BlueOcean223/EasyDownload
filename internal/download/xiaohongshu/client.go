package xiaohongshu

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andybalholm/brotli"
)

var (
	// ErrInitialStateNotFound indicates __INITIAL_STATE__ was not found.
	ErrInitialStateNotFound = errors.New("xhs initial state not found")
	// ErrNoteNotFound indicates the note was not found.
	ErrNoteNotFound = errors.New("xhs note not found")
	// ErrNoteBlocked indicates the note is blocked or requires login.
	ErrNoteBlocked = errors.New("xhs note blocked or login required")
	// ErrRateLimited indicates rate limiting.
	ErrRateLimited = errors.New("xhs request rate limited")
	// ErrResponseTooLarge indicates the response body exceeded the safety limit.
	ErrResponseTooLarge = errors.New("xhs response too large")
)

const (
	defaultUserAgent         = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	defaultBaseURL           = "https://www.xiaohongshu.com"
	defaultReferer           = "https://www.xiaohongshu.com/"
	defaultOriginalImageBase = "https://sns-img-bd.xhscdn.com/"
	defaultOriginVideoBase   = "https://sns-video-bd.xhscdn.com/"
	// maxHTMLBytes is a safety cap for the explore page HTML after decompression.
	maxHTMLBytes              = 10 * 1024 * 1024
	originalImageProbeWorkers = 6
)

// Client fetches XiaoHongShu note info by scraping the explore page HTML.
type Client struct {
	httpClient        *http.Client
	userAgent         string
	baseURL           string
	referer           string
	originalImageBase string
	originVideoBase   string
}

// NewClient creates a new client with defaults.
func NewClient() *Client {
	return NewClientWithClient(nil)
}

// NewClientWithClient creates a new client with a custom HTTP client.
func NewClientWithClient(client *http.Client) *Client {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &Client{
		httpClient:        client,
		userAgent:         defaultUserAgent,
		baseURL:           defaultBaseURL,
		referer:           defaultReferer,
		originalImageBase: defaultOriginalImageBase,
		originVideoBase:   defaultOriginVideoBase,
	}
}

// SetBaseURL sets a custom base URL. When pointing to a non-XiaoHongShu host
// (such as a local test server), automatic external original-image probing is
// disabled unless SetOriginalImageBase is also called.
func (c *Client) SetBaseURL(baseURL string) {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return
	}
	c.baseURL = strings.TrimRight(baseURL, "/")
	if parsed, err := url.Parse(c.baseURL); err == nil {
		host := strings.ToLower(parsed.Hostname())
		if !isDomainOrSubdomain(host, "xiaohongshu.com") && !isDomainOrSubdomain(host, "rednote.com") {
			c.originalImageBase = ""
		}
	}
}

// SetOriginalImageBase overrides the CDN base URL used to probe watermark-free original images.
func (c *Client) SetOriginalImageBase(baseURL string) {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		c.originalImageBase = ""
		return
	}
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}
	c.originalImageBase = baseURL
}

// SetOriginVideoBase overrides the CDN base URL used for consumer.originVideoKey videos.
func (c *Client) SetOriginVideoBase(baseURL string) {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		c.originVideoBase = defaultOriginVideoBase
		return
	}
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}
	c.originVideoBase = baseURL
}

// SetUserAgent sets a custom User-Agent.
func (c *Client) SetUserAgent(ua string) {
	ua = strings.TrimSpace(ua)
	if ua == "" {
		return
	}
	c.userAgent = ua
}

// SetHTTPClient sets a custom HTTP client.
func (c *Client) SetHTTPClient(client *http.Client) {
	if client == nil {
		return
	}
	c.httpClient = client
}

// GetNoteInfo fetches note information by scraping the explore page.
func (c *Client) GetNoteInfo(noteID string) (*XHSItem, error) {
	return c.GetNoteInfoWithToken(noteID, "")
}

// GetNoteInfoWithToken fetches note information with an optional xsec_token.
// The xsec_token is required by XiaoHongShu for most shared links.
func (c *Client) GetNoteInfoWithToken(noteID, xsecToken string) (*XHSItem, error) {
	noteID = strings.ToLower(strings.TrimSpace(noteID))
	if noteID == "" || !noteIDExact.MatchString(noteID) {
		return nil, ErrInvalidNoteID
	}

	noteURL, err := c.buildExploreURL(noteID, xsecToken)
	if err != nil {
		return nil, err
	}

	req, err := c.newExploreRequest(noteURL)
	if err != nil {
		return nil, err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if err := mapNoteStatus(resp.StatusCode); err != nil {
		return nil, err
	}

	body, err := readResponseBody(resp, maxHTMLBytes)
	if err != nil {
		return nil, err
	}

	// Detect typical error pages embedded in HTML.
	if bytes.Contains(body, []byte("error_code")) || bytes.Contains(body, []byte("当前笔记暂时无法浏览")) {
		return nil, ErrNoteBlocked
	}

	stateJSON, err := extractJSONObjectAfterMarker(body, []byte("window.__INITIAL_STATE__"))
	if err != nil {
		return nil, err
	}

	// Convert JavaScript object notation to valid JSON.
	// Only a small subset is handled (undefined/void 0 and trailing commas).
	stateJSON = jsToJSON(stateJSON)

	var state map[string]any
	if err := json.Unmarshal(stateJSON, &state); err != nil {
		return nil, err
	}

	noteObj, ok := lookupNote(state, noteID)
	if !ok {
		return nil, ErrNoteNotFound
	}

	// Validate required fields exist in parsed data
	if err := validateNoteData(noteObj); err != nil {
		return nil, fmt.Errorf("invalid note data: %w", err)
	}

	item := buildItemFromNoteWithBase(noteID, noteObj, c.originVideoBase)
	if item.IsAlbum() {
		c.upgradeOriginalImages(item, noteURL)
	}
	return item, nil
}

func (c *Client) buildExploreURL(noteID, xsecToken string) (string, error) {
	// Use /explore/ path for fetching note details.
	noteURL, err := url.JoinPath(strings.TrimRight(c.baseURL, "/"), "/explore", noteID)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(xsecToken) != "" {
		noteURL = noteURL + "?xsec_token=" + url.QueryEscape(strings.TrimSpace(xsecToken))
	}
	return noteURL, nil
}

func (c *Client) newExploreRequest(noteURL string) (*http.Request, error) {
	req, err := http.NewRequest(http.MethodGet, noteURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Referer", c.referer)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	req.Header.Set("Connection", "keep-alive")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Site", "none")
	req.Header.Set("Sec-Fetch-User", "?1")
	req.Header.Set("Cache-Control", "max-age=0")
	return req, nil
}

func mapNoteStatus(statusCode int) error {
	switch statusCode {
	case http.StatusOK:
		return nil
	case http.StatusNotFound:
		return ErrNoteNotFound
	case http.StatusTooManyRequests:
		return ErrRateLimited
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrNoteBlocked
	default:
		if statusCode >= 200 && statusCode < 300 {
			return nil
		}
		return fmt.Errorf("unexpected status %d", statusCode)
	}
}

func readResponseBody(resp *http.Response, maxBytes int64) ([]byte, error) {
	// Handle Content-Encoding for compressed responses.
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if i := strings.Index(enc, ","); i >= 0 {
		enc = strings.TrimSpace(enc[:i])
	}
	switch enc {
	case "gzip":
		gz, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		return readLimited(gz, maxBytes)
	case "br":
		return readLimited(brotli.NewReader(resp.Body), maxBytes)
	case "deflate":
		// Servers vary between raw deflate (RFC 1951) and zlib-wrapped (RFC 1950).
		// We read the compressed payload first, then try zlib and fall back to raw.
		compressed, err := readLimited(resp.Body, maxBytes)
		if err != nil {
			return nil, err
		}
		return inflateDeflate(compressed, maxBytes)
	default:
		return readLimited(resp.Body, maxBytes)
	}
}

func readLimited(r io.Reader, maxBytes int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("%w: limit %d bytes", ErrResponseTooLarge, maxBytes)
	}
	return b, nil
}

func inflateDeflate(compressed []byte, maxOutputBytes int64) ([]byte, error) {
	if len(compressed) == 0 {
		return nil, nil
	}

	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err == nil {
		defer zr.Close()
		return readLimited(zr, maxOutputBytes)
	}

	fr := flate.NewReader(bytes.NewReader(compressed))
	defer fr.Close()
	return readLimited(fr, maxOutputBytes)
}

func buildItemFromNote(noteID string, noteObj map[string]any) *XHSItem {
	return buildItemFromNoteWithBase(noteID, noteObj, defaultOriginVideoBase)
}

func buildItemFromNoteWithBase(noteID string, noteObj map[string]any, originVideoBase string) *XHSItem {
	item := &XHSItem{ID: noteID}
	item.Title = firstNonEmpty(getString(noteObj, "title"), getString(noteObj, "desc"))
	item.Desc = strings.TrimSpace(getString(noteObj, "desc"))
	item.Timestamp = firstNonZeroInt64(getInt64(noteObj, "time"), getInt64(noteObj, "lastUpdateTime"))
	item.IPLocation = getString(noteObj, "ipLocation")
	item.Tags = parseTags(noteObj["tagList"])
	item.InteractInfo = parseInteractInfo(getMap(noteObj, "interactInfo"))

	if user := getMap(noteObj, "user"); user != nil {
		item.Author = firstNonEmpty(getString(user, "nickname"), getString(user, "name"))
		item.AuthorID = getString(user, "userId")
		item.AuthorAvatar = firstNonEmpty(getString(user, "avatar"), getString(user, "avatarUrl"))
	}

	images := parseImages(noteObj)
	streams := parseVideoStreamsWithBase(noteObj, originVideoBase)
	noteType := strings.ToLower(getString(noteObj, "type"))
	isVideo := noteType == "video" || len(streams) > 0

	if isVideo {
		item.Type = "video"
		item.Streams = streams
		if len(images) > 0 {
			item.Cover = images[0].URL
		} else {
			item.Cover = getString(noteObj, "cover")
		}
		return item
	}

	if len(images) > 0 {
		item.Type = "image"
		item.Images = images
		item.Cover = images[0].URL
		return item
	}

	item.Type = "unknown"
	item.Cover = getString(noteObj, "cover")
	return item
}

func lookupNote(state map[string]any, noteID string) (map[string]any, bool) {
	note := getMap(state, "note")
	if note == nil {
		return nil, false
	}
	detailMap := getMap(note, "noteDetailMap")
	if detailMap == nil {
		return nil, false
	}
	if entryAny, ok := detailMap[noteID]; ok {
		if entry, ok := entryAny.(map[string]any); ok {
			if noteObj := getMap(entry, "note"); noteObj != nil {
				return noteObj, true
			}
		}
	}
	keys := make([]string, 0, len(detailMap))
	for k := range detailMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		entry, ok := detailMap[k].(map[string]any)
		if !ok {
			continue
		}
		noteObj := getMap(entry, "note")
		if noteObj == nil {
			continue
		}
		candidateID := firstNonEmpty(getString(noteObj, "noteId"), getString(noteObj, "id"))
		if candidateID != "" && strings.EqualFold(candidateID, noteID) {
			return noteObj, true
		}
	}
	return nil, false
}

// validateNoteData checks that required fields exist and have valid types.
// Returns an error if the note data appears malformed or incomplete.
func validateNoteData(noteObj map[string]any) error {
	if noteObj == nil {
		return errors.New("note object is nil")
	}
	// At minimum, we need either title/desc or some content indicator
	title := getString(noteObj, "title")
	desc := getString(noteObj, "desc")
	noteType := getString(noteObj, "type")
	if title == "" && desc == "" && noteType == "" {
		return errors.New("note missing title, desc, and type")
	}
	// Validate user field if present
	if userAny, ok := noteObj["user"]; ok && userAny != nil {
		if _, ok := userAny.(map[string]any); !ok {
			return errors.New("user field has invalid type")
		}
	}
	// Validate imageList if present
	if imgListAny, ok := noteObj["imageList"]; ok && imgListAny != nil {
		if _, ok := imgListAny.([]any); !ok {
			return errors.New("imageList field has invalid type")
		}
	}
	// Validate video if present
	if videoAny, ok := noteObj["video"]; ok && videoAny != nil {
		if _, ok := videoAny.(map[string]any); !ok {
			return errors.New("video field has invalid type")
		}
	}
	return nil
}

func parseImages(noteObj map[string]any) []XHSImage {
	listAny, ok := noteObj["imageList"]
	if !ok {
		return nil
	}
	list, ok := listAny.([]any)
	if !ok {
		return nil
	}
	out := make([]XHSImage, 0, len(list))
	for _, el := range list {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		urls := collectDownloadURLs(
			getString(m, "urlDefault"),
			append([]string{getString(m, "urlPre"), getString(m, "url")}, urlsFromInfoList(m["infoList"])...),
		)
		if len(urls) == 0 {
			continue
		}
		livePhoto := getBool(m, "livePhoto")
		livePhotoURL := ""
		if livePhoto {
			livePhotoURL = firstMediaURL(m["stream"])
		}
		img := XHSImage{
			URL:          urls[0],
			BackupURLs:   urls[1:],
			TraceId:      getString(m, "traceId"),
			FileID:       firstNonEmpty(getString(m, "fileId"), getString(m, "fileID")),
			LivePhoto:    livePhoto,
			LivePhotoURL: livePhotoURL,
		}
		if w, ok := m["width"].(float64); ok {
			img.Width = int(w)
		}
		if h, ok := m["height"].(float64); ok {
			img.Height = int(h)
		}
		out = append(out, img)
	}
	return out
}

type rawStreamCandidate struct {
	data      map[string]any
	codecHint string
}

func parseVideoStreams(noteObj map[string]any) []XHSStream {
	return parseVideoStreamsWithBase(noteObj, defaultOriginVideoBase)
}

func parseVideoStreamsWithBase(noteObj map[string]any, originVideoBase string) []XHSStream {
	video := getMap(noteObj, "video")
	if video == nil {
		return nil
	}

	var out []XHSStream
	if media := getMap(video, "media"); media != nil {
		if streamAny, ok := media["stream"]; ok {
			candidates := make([]rawStreamCandidate, 0, 8)

			// Old schema: stream is an array.
			if streamList, ok := streamAny.([]any); ok {
				for _, el := range streamList {
					m, ok := el.(map[string]any)
					if ok {
						candidates = append(candidates, rawStreamCandidate{data: m})
					}
				}
			}

			// New schema: stream is an object keyed by codec (e.g. h264/h265/av1).
			if streamMap, ok := streamAny.(map[string]any); ok {
				for codecKey, codecAny := range streamMap {
					list, ok := codecAny.([]any)
					if !ok {
						continue
					}
					for _, el := range list {
						m, ok := el.(map[string]any)
						if ok {
							candidates = append(candidates, rawStreamCandidate{data: m, codecHint: codecKey})
						}
					}
				}
			}

			bestByKey := make(map[string]XHSStream)
			for _, candidate := range candidates {
				stream, ok := parseStreamCandidate(candidate.data, candidate.codecHint)
				if !ok {
					continue
				}
				key := strings.ToLower(strings.TrimSpace(stream.QualityKey))
				if key == "" {
					key = "default"
					stream.QualityKey = key
				}
				if existing, ok := bestByKey[key]; !ok || streamBetterThan(stream, existing) {
					bestByKey[key] = stream
				}
			}

			out = make([]XHSStream, 0, len(bestByKey)+1)
			for _, s := range bestByKey {
				out = append(out, s)
			}
			sortStreams(out)
		}
	}

	if consumer := getMap(video, "consumer"); consumer != nil {
		if originURL := buildOriginVideoURL(getString(consumer, "originVideoKey"), originVideoBase); originURL != "" {
			var fallbackURLs []string
			var width, height int
			if len(out) > 0 {
				width = out[0].Width
				height = out[0].Height
				fallbackURLs = collectDownloadURLs(out[0].URL, out[0].BackupURLs)
			}
			urls := collectDownloadURLs(originURL, fallbackURLs)
			origin := XHSStream{
				QualityKey:  "origin",
				QualityName: "原画",
				Width:       width,
				Height:      height,
				URL:         urls[0],
				BackupURLs:  urls[1:],
				Format:      "mp4",
			}
			out = append([]XHSStream{origin}, out...)
		}
	}

	if len(out) == 0 {
		return nil
	}
	return out
}

func (c *Client) upgradeOriginalImages(item *XHSItem, referer string) {
	if c == nil || item == nil || len(item.Images) == 0 || strings.TrimSpace(c.originalImageBase) == "" {
		return
	}
	base, err := url.Parse(c.originalImageBase)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" {
		return
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, originalImageProbeWorkers)
	for i := range item.Images {
		token := extractImageToken(item.Images[i])
		if token == "" {
			continue
		}
		candidate, err := base.Parse(token)
		if err != nil {
			continue
		}
		idx := i
		candidateURL := candidate.String()
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if !c.probeOriginalImage(candidateURL, referer) {
				return
			}
			existing := collectDownloadURLs(item.Images[idx].URL, item.Images[idx].BackupURLs)
			merged := collectDownloadURLs(candidateURL, existing)
			if len(merged) > 0 {
				item.Images[idx].URL = merged[0]
				item.Images[idx].BackupURLs = merged[1:]
			}
		}()
	}
	wg.Wait()
	if len(item.Images) > 0 && strings.TrimSpace(item.Images[0].URL) != "" {
		item.Cover = item.Images[0].URL
	}
}

func (c *Client) probeOriginalImage(candidateURL, referer string) bool {
	client := c.httpClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequest(http.MethodHead, candidateURL, nil)
	if err != nil {
		return false
	}
	ua := strings.TrimSpace(c.userAgent)
	if ua == "" {
		ua = defaultUserAgent
	}
	ref := strings.TrimSpace(referer)
	if ref == "" {
		ref = c.referer
	}
	req.Header.Set("User-Agent", ua)
	if ref != "" {
		req.Header.Set("Referer", ref)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return false
	}
	return imageExtFromContentType(resp.Header.Get("Content-Type")) != ""
}

func extractImageToken(img XHSImage) string {
	if token := sanitizeXHSMediaToken(img.FileID); token != "" {
		return token
	}
	for _, raw := range collectDownloadURLs(img.URL, img.BackupURLs) {
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		host := strings.ToLower(u.Hostname())
		if !isDomainOrSubdomain(host, "xhscdn.com") && !isDomainOrSubdomain(host, "xiaohongshu.com") {
			continue
		}
		rawSegments := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
		segments := make([]string, 0, len(rawSegments))
		for _, seg := range rawSegments {
			if seg != "" {
				segments = append(segments, seg)
			}
		}
		if len(segments) >= 3 {
			joined := strings.Join(segments[2:], "/")
			if bang := strings.IndexByte(joined, '!'); bang >= 0 {
				joined = joined[:bang]
			}
			if token := sanitizeXHSMediaToken(joined); token != "" {
				return token
			}
		}
	}
	return ""
}

func sanitizeXHSMediaToken(raw string) string {
	token := strings.TrimLeft(strings.TrimSpace(raw), "/")
	if token == "" ||
		strings.Contains(token, "://") ||
		strings.Contains(token, "..") ||
		strings.ContainsAny(token, "?#! \t\r\n") {
		return ""
	}
	return token
}

func buildOriginVideoURL(rawKey, originVideoBase string) string {
	trimmed := strings.TrimSpace(rawKey)
	if trimmed == "" {
		return ""
	}
	if u, err := url.Parse(trimmed); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" {
		return u.String()
	}
	token := sanitizeXHSMediaToken(trimmed)
	if token == "" {
		return ""
	}
	if strings.TrimSpace(originVideoBase) == "" {
		originVideoBase = defaultOriginVideoBase
	}
	base, err := url.Parse(originVideoBase)
	if err != nil {
		return ""
	}
	resolved, err := base.Parse(token)
	if err != nil {
		return ""
	}
	return resolved.String()
}

func imageExtFromContentType(contentType string) string {
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch mediaType {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/heic":
		return ".heic"
	case "image/heif":
		return ".heif"
	case "image/avif":
		return ".avif"
	case "image/gif":
		return ".gif"
	case "image/bmp":
		return ".bmp"
	default:
		return ""
	}
}

func extractJSONObjectAfterMarker(html []byte, marker []byte) ([]byte, error) {
	idx := bytes.Index(html, marker)
	if idx < 0 {
		return nil, ErrInitialStateNotFound
	}
	start := bytes.IndexByte(html[idx:], '{')
	if start < 0 {
		return nil, ErrInitialStateNotFound
	}
	start += idx

	depth := 0
	inString := false
	escape := false
	for i := start; i < len(html); i++ {
		b := html[i]
		if inString {
			if escape {
				escape = false
				continue
			}
			if b == '\\' {
				escape = true
				continue
			}
			if b == '"' {
				inString = false
			}
			continue
		}

		switch b {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return html[start : i+1], nil
			}
		}
	}
	return nil, ErrInitialStateNotFound
}

func getMap(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, ok := m[key]
	if !ok {
		return nil
	}
	out, _ := v.(map[string]any)
	return out
}

func getString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func getStringValue(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch n := v.(type) {
	case string:
		return strings.TrimSpace(n)
	case int:
		return fmt.Sprintf("%d", n)
	case int64:
		return fmt.Sprintf("%d", n)
	case float64:
		if n == float64(int64(n)) {
			return fmt.Sprintf("%d", int64(n))
		}
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%f", n), "0"), ".")
	case json.Number:
		return n.String()
	}
	return ""
}

func getBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return strings.EqualFold(strings.TrimSpace(b), "true") || strings.TrimSpace(b) == "1"
	case float64:
		return b != 0
	case int:
		return b != 0
	case int64:
		return b != 0
	}
	return false
}

func getInt64(m map[string]any, key string) int64 {
	if m == nil {
		return 0
	}
	v, ok := m[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case string:
		n = strings.TrimSpace(n)
		if n == "" {
			return 0
		}
		if i, err := strconv.ParseInt(n, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(n, 64); err == nil {
			return int64(f)
		}
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
		if f, err := n.Float64(); err == nil {
			return int64(f)
		}
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func firstNonZeroInt64(values ...int64) int64 {
	for _, v := range values {
		if v != 0 {
			return v
		}
	}
	return 0
}

func parseTags(v any) []XHSTag {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]XHSTag, 0, len(list))
	for _, el := range list {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		tag := XHSTag{
			ID:   firstNonEmpty(getStringValue(m, "id"), getStringValue(m, "tagId"), getStringValue(m, "tagID")),
			Name: firstNonEmpty(getStringValue(m, "name"), getStringValue(m, "tagName")),
			Type: firstNonEmpty(getStringValue(m, "type"), getStringValue(m, "tagType")),
		}
		if tag.ID == "" && tag.Name == "" && tag.Type == "" {
			continue
		}
		out = append(out, tag)
	}
	return out
}

func parseInteractInfo(m map[string]any) XHSInteractInfo {
	if m == nil {
		return XHSInteractInfo{}
	}
	return XHSInteractInfo{
		LikedCount:     firstNonEmpty(getStringValue(m, "likedCount"), getStringValue(m, "likeCount")),
		CollectedCount: firstNonEmpty(getStringValue(m, "collectedCount"), getStringValue(m, "collectCount")),
		CommentCount:   getStringValue(m, "commentCount"),
		ShareCount:     getStringValue(m, "shareCount"),
	}
}

func urlsFromInfoList(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, el := range list {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		if u := strings.TrimSpace(getString(m, "url")); u != "" {
			out = append(out, u)
		}
	}
	return out
}

func firstMediaURL(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case []any:
		for _, el := range x {
			if u := firstMediaURL(el); u != "" {
				return u
			}
		}
	case map[string]any:
		urls := collectDownloadURLs(firstNonEmpty(getString(x, "masterUrl"), getString(x, "url")), collectStringSlice(x["backupUrls"]))
		if len(urls) > 0 {
			return urls[0]
		}

		// Prefer known codec keys in a deterministic order; Go map iteration is random.
		for _, key := range []string{"h265", "h264", "av1", "h266", "hevc", "avc"} {
			if el, ok := x[key]; ok {
				if u := firstMediaURL(el); u != "" {
					return u
				}
			}
		}

		keys := make([]string, 0, len(x))
		for key := range x {
			switch key {
			case "masterUrl", "url", "backupUrls", "h265", "h264", "av1", "h266", "hevc", "avc":
				continue
			}
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if u := firstMediaURL(x[key]); u != "" {
				return u
			}
		}
	}
	return ""
}

func collectStringSlice(v any) []string {
	switch list := v.(type) {
	case string:
		if strings.TrimSpace(list) == "" {
			return nil
		}
		return []string{strings.TrimSpace(list)}
	case []string:
		out := make([]string, 0, len(list))
		for _, s := range list {
			if strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(list))
		for _, el := range list {
			if s, ok := el.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}

func collectDownloadURLs(primaryURL string, backupURLs []string) []string {
	urls := make([]string, 0, 1+len(backupURLs))
	seen := make(map[string]struct{}, 1+len(backupURLs))
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if _, ok := seen[raw]; ok {
			return
		}
		seen[raw] = struct{}{}
		urls = append(urls, raw)
	}

	add(primaryURL)
	for _, raw := range backupURLs {
		add(raw)
	}
	return urls
}

func parseStreamCandidate(m map[string]any, codecHint string) (XHSStream, bool) {
	streamType := int(getInt64(m, "streamType"))
	qualityName := firstNonEmpty(getString(m, "qualityType"), getString(m, "quality"))
	if qualityName == "" && streamType > 0 {
		qualityName = fmt.Sprintf("Stream %d", streamType)
	}
	qualityKey := buildStreamQualityKey(qualityName, streamType)

	urls := collectDownloadURLs(getString(m, "masterUrl"), collectStringSlice(m["backupUrls"]))
	if len(urls) == 0 {
		return XHSStream{}, false
	}

	return XHSStream{
		QualityKey:    qualityKey,
		QualityName:   qualityName,
		Width:         int(getInt64(m, "width")),
		Height:        int(getInt64(m, "height")),
		URL:           urls[0],
		BackupURLs:    urls[1:],
		Size:          getInt64(m, "size"),
		Format:        getString(m, "format"),
		FPS:           int(getInt64(m, "fps")),
		VideoCodec:    firstNonEmpty(getString(m, "videoCodec"), codecHint),
		VideoBitrate:  getInt64(m, "videoBitrate"),
		AudioCodec:    getString(m, "audioCodec"),
		AudioBitrate:  getInt64(m, "audioBitrate"),
		StreamDesc:    getString(m, "streamDesc"),
		StreamType:    streamType,
		Weight:        int(getInt64(m, "weight")),
		Duration:      getInt64(m, "duration"),
		DefaultStream: int(getInt64(m, "defaultStream")),
		HDRType:       int(getInt64(m, "hdrType")),
		Rotate:        int(getInt64(m, "rotate")),
	}, true
}

func buildStreamQualityKey(qualityName string, streamType int) string {
	base := strings.ToLower(strings.TrimSpace(qualityName))
	if streamType > 0 {
		if base == "" || strings.HasPrefix(base, "stream ") {
			return fmt.Sprintf("stream_%d", streamType)
		}
		base = strings.NewReplacer(" ", "_", "/", "_", "\\", "_", ":", "_").Replace(base)
		return fmt.Sprintf("%s_%d", base, streamType)
	}
	return firstNonEmpty(base, qualityName)
}

func streamBetterThan(a, b XHSStream) bool {
	if (strings.TrimSpace(a.URL) != "") != (strings.TrimSpace(b.URL) != "") {
		return strings.TrimSpace(a.URL) != ""
	}
	if ar, br := streamCodecRank(a), streamCodecRank(b); ar != br {
		return ar > br
	}
	if a.Weight != b.Weight {
		return a.Weight > b.Weight
	}
	if ar, br := streamTypeRank(a.StreamType), streamTypeRank(b.StreamType); ar != br {
		return ar > br
	}
	if a.DefaultStream != b.DefaultStream {
		return a.DefaultStream > b.DefaultStream
	}
	aPixels := int64(a.Width) * int64(a.Height)
	bPixels := int64(b.Width) * int64(b.Height)
	if aPixels != bPixels {
		return aPixels > bPixels
	}
	if a.VideoBitrate != b.VideoBitrate {
		return a.VideoBitrate > b.VideoBitrate
	}
	if a.Size != b.Size {
		return a.Size > b.Size
	}
	if len(a.BackupURLs) != len(b.BackupURLs) {
		return len(a.BackupURLs) > len(b.BackupURLs)
	}
	return false
}

func streamCodecRank(stream XHSStream) int {
	if rank := codecRank(stream.VideoCodec); rank > 1 {
		return rank
	}
	switch stream.StreamType {
	case 114, 115:
		return codecRank("h265")
	case 259:
		return codecRank("h264")
	}
	return 1
}

func codecRank(codec string) int {
	switch normalizeCodec(codec) {
	case "h265", "hevc":
		return 4
	case "h264", "avc":
		return 3
	case "av1", "h266", "vvc":
		return 2
	}
	return 1
}

func normalizeCodec(codec string) string {
	codec = strings.ToLower(strings.TrimSpace(codec))
	codec = strings.ReplaceAll(codec, ".", "")
	codec = strings.ReplaceAll(codec, "-", "")
	codec = strings.ReplaceAll(codec, "_", "")
	return codec
}

func streamTypeRank(streamType int) int {
	switch streamType {
	case 115:
		return 300
	case 114:
		return 200
	case 259:
		return 100
	}
	return 0
}

func sortStreams(streams []XHSStream) {
	if len(streams) < 2 {
		return
	}
	// Keep the default stream first: efficient codec, official weight, then resolution.
	for i := 0; i < len(streams)-1; i++ {
		for j := i + 1; j < len(streams); j++ {
			if streamBetterThan(streams[j], streams[i]) {
				streams[i], streams[j] = streams[j], streams[i]
			}
		}
	}
}

// jsToJSON converts JavaScript object notation to valid JSON using a
// string-aware lexical scanner:
//   - Escapes unescaped control characters inside double-quoted strings
//   - Drops trailing commas before } or ]
//   - Replaces undefined, void 0 with null
//   - Replaces new Set(...) / new Map(...) with []
func jsToJSON(js []byte) []byte {
	output := make([]byte, 0, len(js))
	index := 0
	inString := false
	var prevSig byte

	for index < len(js) {
		b := js[index]
		if inString {
			if b == '\\' {
				output = append(output, b)
				index++
				if index < len(js) {
					output = append(output, js[index])
					index++
				}
				continue
			}
			if b == '"' {
				output = append(output, b)
				inString = false
				prevSig = '"'
				index++
				continue
			}
			if b < 0x20 {
				switch b {
				case '\n':
					output = append(output, '\\', 'n')
				case '\r':
					output = append(output, '\\', 'r')
				case '\t':
					output = append(output, '\\', 't')
				default:
					output = append(output, fmt.Sprintf("\\u%04x", b)...)
				}
				index++
				continue
			}
			output = append(output, b)
			index++
			continue
		}

		if b == '"' {
			output = append(output, b)
			inString = true
			index++
			continue
		}

		if b == ',' {
			lookahead := index + 1
			for lookahead < len(js) && isASCIIWhitespace(js[lookahead]) {
				lookahead++
			}
			if lookahead < len(js) && (js[lookahead] == '}' || js[lookahead] == ']') {
				index++
				continue
			}
			output = append(output, b)
			prevSig = ','
			index++
			continue
		}

		if prevSig == ':' || prevSig == ',' || prevSig == '[' {
			if end, ok := skipJSCollectionCtor(js, index); ok {
				output = append(output, '[', ']')
				prevSig = ']'
				index = end
				continue
			}
			if bytes.HasPrefix(js[index:], []byte("undefined")) &&
				(index+9 >= len(js) || !isJSIdentByte(js[index+9])) {
				output = append(output, "null"...)
				prevSig = 'l'
				index += 9
				continue
			}
			if end, ok := skipVoidZero(js, index); ok {
				output = append(output, "null"...)
				prevSig = 'l'
				index = end
				continue
			}
		}

		output = append(output, b)
		if !isASCIIWhitespace(b) {
			prevSig = b
		}
		index++
	}

	return output
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' || b == '\v'
}

func isJSIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '$'
}

func skipVoidZero(src []byte, start int) (int, bool) {
	if !bytes.HasPrefix(src[start:], []byte("void")) {
		return 0, false
	}
	index := start + 4
	wsStart := index
	for index < len(src) && isASCIIWhitespace(src[index]) {
		index++
	}
	if index == wsStart || index >= len(src) || src[index] != '0' {
		return 0, false
	}
	index++
	if index < len(src) && isJSIdentByte(src[index]) {
		return 0, false
	}
	return index, true
}

func skipJSCollectionCtor(src []byte, start int) (int, bool) {
	if !bytes.HasPrefix(src[start:], []byte("new")) {
		return 0, false
	}
	index := start + 3
	wsStart := index
	for index < len(src) && isASCIIWhitespace(src[index]) {
		index++
	}
	if index == wsStart {
		return 0, false
	}
	if bytes.HasPrefix(src[index:], []byte("Map")) || bytes.HasPrefix(src[index:], []byte("Set")) {
		index += 3
	} else {
		return 0, false
	}
	for index < len(src) && isASCIIWhitespace(src[index]) {
		index++
	}
	if index >= len(src) || src[index] != '(' {
		return 0, false
	}
	depth := 0
	var quote byte
	for index < len(src) {
		b := src[index]
		if quote != 0 {
			if b == '\\' {
				index += 2
				continue
			}
			if b == quote {
				quote = 0
			}
			index++
			continue
		}
		switch b {
		case '"', '\'':
			quote = b
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return index + 1, true
			}
		}
		index++
	}
	return 0, false
}
