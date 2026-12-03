package bilibili

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	bvIDRegex           = regexp.MustCompile(`BV[a-zA-Z0-9]+`)
	avIDRegex           = regexp.MustCompile(`(?:^|[^a-zA-Z0-9])(?i:av)(\d+)`)
	bangumiEPRegex      = regexp.MustCompile(`(?i)(?:^|/bangumi/play/)ep(\d+)(?:[/?#]|$)`)
	bangumiSeasonRegex  = regexp.MustCompile(`(?i)(?:^|/bangumi/play/)ss(\d+)(?:[/?#]|$)`)
	bangumiMediaIDRegex = regexp.MustCompile(`(?i)(?:^|/bangumi/media/)md(\d+)(?:[/?#]|$)`)
	cheeseEPRegex       = regexp.MustCompile(`(?i)(?:^|/cheese/play/)ep(\d+)(?:[/?#]|$)`)
	cheeseSeasonRegex   = regexp.MustCompile(`(?i)(?:^|/cheese/play/)ss(\d+)(?:[/?#]|$)`)
	gongfangRegex       = regexp.MustCompile(`(?i)gf\.bilibili\.com/order/hyg-download/(\d+)`)
	collectionPathRegex = regexp.MustCompile(`(?i)^/(\d+)/channel/collectiondetail/?$`)
	seriesPathRegex     = regexp.MustCompile(`(?i)^/(\d+)/channel/seriesdetail/?$`)
	listsPathRegex      = regexp.MustCompile(`(?i)^/(\d+)/lists(?:/(\d+))?/?$`)
	webListRegex        = regexp.MustCompile(`(?i)^/list/([A-Za-z0-9_]+)/?$`)
	mobileSpaceRegex    = regexp.MustCompile(`(?i)^/space/(\d+)(/.*)?$`)
	b23URLRegex         = regexp.MustCompile("https?://[^\\s<>'\"`，。；、）)】]+")
)

// ParsedInput represents a classified Bilibili input (video, bangumi, playlist,
// cheese course, or gongfang order).
type ParsedInput struct {
	Kind   string // ContentType* constant
	IDKind string // bangumi: "ep"|"season"|"media"; cheese: "ep"|"season"|"paid"
	ID     string // BV/av ID, bangumi/cheese ID, season_id/series_id, up_id, or order_id
	Mid    string // space user mid (for collection/series)
	Page   int    // 1-based page from ?p=N (0 if absent)
	RawURL string // normalized URL (used by medialist HTML redirect fallback)
}

const maxShortLinkRedirects = 5

// ResolveInputURL expands b23.tv short links (including inside share text) into
// their target bilibili.com URL. Inputs without a b23.tv link are returned unchanged.
func (bd *BilibiliDownloader) ResolveInputURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("invalid Bilibili URL")
	}
	shortURL := extractB23ShortURL(trimmed)
	if shortURL == "" {
		return trimmed, nil
	}

	current := shortURL
	for hop := 0; hop < maxShortLinkRedirects; hop++ {
		parsed, err := url.Parse(current)
		if err != nil || parsed.Hostname() == "" {
			return "", fmt.Errorf("invalid b23 short URL: %s", current)
		}
		if !isDomainOrSubdomain(parsed.Hostname(), "b23.tv") {
			break
		}
		next, err := bd.resolveShortLinkOnce(current)
		if err != nil {
			return "", err
		}
		current = next
	}

	finalParsed, err := url.Parse(current)
	if err != nil || finalParsed.Hostname() == "" {
		return "", fmt.Errorf("invalid resolved Bilibili URL")
	}
	if isDomainOrSubdomain(finalParsed.Hostname(), "b23.tv") {
		return "", fmt.Errorf("b23 short link exceeded redirect limit")
	}
	if !isDomainOrSubdomain(finalParsed.Hostname(), "bilibili.com") {
		return "", fmt.Errorf("b23 short link redirected to unsupported host: %s", finalParsed.Hostname())
	}
	return current, nil
}

func (bd *BilibiliDownloader) resolveShortLinkOnce(shortURL string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, shortURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", bilibiliUserAgent)
	req.Header.Set("Referer", "https://www.bilibili.com/")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := bd.doNoRedirect(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusMultipleChoices || resp.StatusCode >= http.StatusBadRequest {
		return "", fmt.Errorf("unexpected b23 HTTP status %d", resp.StatusCode)
	}
	loc, err := resp.Location()
	if err != nil {
		return "", fmt.Errorf("b23 redirect missing Location header: %w", err)
	}
	if !loc.IsAbs() {
		loc = req.URL.ResolveReference(loc)
	}
	return loc.String(), nil
}

func extractB23ShortURL(input string) string {
	for _, candidate := range b23URLRegex.FindAllString(input, -1) {
		cleaned := strings.Trim(candidate, " \t\r\n\"'<>[]{}()（）,，.。!！?？;；:：】")
		u, err := url.Parse(cleaned)
		if err != nil {
			continue
		}
		if (u.Scheme == "http" || u.Scheme == "https") && isDomainOrSubdomain(u.Hostname(), "b23.tv") {
			return u.String()
		}
	}
	trimmed := strings.Trim(strings.TrimSpace(input), " \t\r\n\"'<>[]{}()（）,，.。!！?？;；:：】")
	if trimmed != "" && !strings.Contains(trimmed, "://") && !strings.ContainsAny(trimmed, " \t\r\n") {
		if u, err := url.Parse("https://" + trimmed); err == nil && isDomainOrSubdomain(u.Hostname(), "b23.tv") {
			return u.String()
		}
	}
	return ""
}

// ParseURL extracts the video ID from a Bilibili URL.
// Supports both BV format (e.g., "https://www.bilibili.com/video/BV1xx411c7mD")
// and legacy AV format (e.g., "https://www.bilibili.com/video/av170001").
// Returns the video ID (e.g., "BV1xx411c7mD" or "av170001") or an error if invalid.
func (bd *BilibiliDownloader) ParseURL(url string) (string, error) {
	// BV format
	if matches := bvIDRegex.FindString(url); matches != "" {
		return matches, nil
	}

	// AV format
	if matches := avIDRegex.FindStringSubmatch(url); len(matches) > 1 {
		return "av" + matches[1], nil
	}

	return "", fmt.Errorf("invalid Bilibili URL")
}

// ParseURLMust extracts the video ID from a Bilibili URL without returning an error.
// Returns an empty string if the URL is invalid instead of panicking.
// For production code, prefer ParseURL to handle errors explicitly.
func (bd *BilibiliDownloader) ParseURLMust(url string) string {
	bvid, err := bd.ParseURL(url)
	if err != nil {
		return ""
	}
	return bvid
}

// ParseBangumiURL extracts a Bilibili PGC/bangumi identifier from a URL.
// It supports episode URLs (/bangumi/play/ep{id}), season URLs
// (/bangumi/play/ss{id}), media URLs (/bangumi/media/md{id}), and bare
// identifiers (ep{id}, ss{id}, md{id}). The returned kind is one of:
// "ep", "season", or "media".
func (bd *BilibiliDownloader) ParseBangumiURL(raw string) (kind string, id string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", fmt.Errorf("invalid Bilibili bangumi URL")
	}

	if matches := bangumiEPRegex.FindStringSubmatch(raw); len(matches) > 1 {
		return "ep", matches[1], nil
	}
	if matches := bangumiSeasonRegex.FindStringSubmatch(raw); len(matches) > 1 {
		return "season", matches[1], nil
	}
	if matches := bangumiMediaIDRegex.FindStringSubmatch(raw); len(matches) > 1 {
		return "media", matches[1], nil
	}

	return "", "", fmt.Errorf("invalid Bilibili bangumi URL")
}

// ParseInput classifies a resolved Bilibili URL, share text containing a
// Bilibili URL, or bare identifier into one of the supported content kinds:
// ordinary video (BV/av/festival + ?p=N), bangumi (ep/ss/md), collection,
// series, medialist, cheese (ep/ss/paid), or gongfang order.
func (bd *BilibiliDownloader) ParseInput(raw string) (*ParsedInput, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("invalid Bilibili URL")
	}

	if u := extractBilibiliURL(trimmed); u != nil {
		if parsed := parseBilibiliURL(u); parsed != nil {
			return parsed, nil
		}
		return nil, fmt.Errorf("unsupported Bilibili URL: %s", u.String())
	}

	if parsed := parseBareIdentifier(trimmed); parsed != nil {
		return parsed, nil
	}

	return nil, fmt.Errorf("invalid Bilibili URL")
}

func extractBilibiliURL(input string) *url.URL {
	for _, candidate := range b23URLRegex.FindAllString(input, -1) {
		cleaned := strings.Trim(candidate, " \t\r\n\"'<>[]{}()（）,，.。!！?？;；:：】")
		u, err := url.Parse(cleaned)
		if err != nil {
			continue
		}
		if (u.Scheme == "http" || u.Scheme == "https") && isDomainOrSubdomain(u.Hostname(), "bilibili.com") {
			return u
		}
	}
	cleaned := strings.Trim(strings.TrimSpace(input), " \t\r\n\"'<>[]{}()（）,，.。!！?？;；:：】")
	if cleaned != "" && !strings.Contains(cleaned, "://") && !strings.ContainsAny(cleaned, " \t\r\n") {
		if u, err := url.Parse("https://" + cleaned); err == nil && isDomainOrSubdomain(u.Hostname(), "bilibili.com") {
			return u
		}
	}
	return nil
}

func parseBareIdentifier(input string) *ParsedInput {
	lower := strings.ToLower(input)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return nil
	}
	if matches := cheeseEPRegex.FindStringSubmatch(input); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeCheese, IDKind: "ep", ID: matches[1]}
	}
	if matches := cheeseSeasonRegex.FindStringSubmatch(input); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeCheese, IDKind: "season", ID: matches[1]}
	}
	if matches := bangumiEPRegex.FindStringSubmatch(input); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeBangumi, IDKind: "ep", ID: matches[1]}
	}
	if matches := bangumiSeasonRegex.FindStringSubmatch(input); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeBangumi, IDKind: "season", ID: matches[1]}
	}
	if matches := bangumiMediaIDRegex.FindStringSubmatch(input); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeBangumi, IDKind: "media", ID: matches[1]}
	}
	if bv := bvIDRegex.FindString(input); bv != "" {
		return &ParsedInput{Kind: ContentTypeVideo, ID: bv}
	}
	if matches := avIDRegex.FindStringSubmatch(input); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeVideo, ID: "av" + matches[1]}
	}
	return nil
}

func parseBilibiliURL(u *url.URL) *ParsedInput {
	if u == nil {
		return nil
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !isDomainOrSubdomain(host, "bilibili.com") {
		return nil
	}

	// Normalize mobile space links (m.bilibili.com/space/{mid}/...) to space.bilibili.com/{mid}/...
	if host == "m.bilibili.com" {
		if matches := mobileSpaceRegex.FindStringSubmatch(u.Path); len(matches) > 1 {
			cloned := *u
			cloned.Host = "space.bilibili.com"
			cloned.Path = "/" + matches[1] + matches[2]
			return parseBilibiliURL(&cloned)
		}
	}

	query := u.Query()
	page := parsePageQuery(query)

	// Festival / activity pages carry the target bvid in the query string.
	if strings.Contains(strings.ToLower(u.Path), "/festival/") {
		if bvid := strings.TrimSpace(query.Get("bvid")); bvIDRegex.MatchString(bvid) {
			return &ParsedInput{Kind: ContentTypeVideo, ID: bvIDRegex.FindString(bvid), Page: page, RawURL: u.String()}
		}
	}

	pathWithQuery := u.Path
	if u.RawQuery != "" {
		pathWithQuery += "?" + u.RawQuery
	}

	// Cheese / PUGV courses.
	if matches := cheeseEPRegex.FindStringSubmatch(pathWithQuery); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeCheese, IDKind: "ep", ID: matches[1], RawURL: u.String()}
	}
	if matches := cheeseSeasonRegex.FindStringSubmatch(pathWithQuery); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeCheese, IDKind: "season", ID: matches[1], RawURL: u.String()}
	}
	if strings.EqualFold(strings.TrimRight(u.Path, "/"), "/cheese") {
		return &ParsedInput{Kind: ContentTypeCheese, IDKind: "paid", RawURL: u.String()}
	}

	// Gongfang digital orders (gf.bilibili.com/order/hyg-download/{order_id}).
	if matches := gongfangRegex.FindStringSubmatch(host + u.Path); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeGongfang, ID: matches[1], RawURL: u.String()}
	}

	// Space collections, series, and lists.
	if host == "space.bilibili.com" {
		if matches := collectionPathRegex.FindStringSubmatch(u.Path); len(matches) > 1 {
			if sid := strings.TrimSpace(query.Get("sid")); sid != "" {
				return &ParsedInput{Kind: ContentTypeCollection, Mid: matches[1], ID: sid, RawURL: u.String()}
			}
		}
		if matches := seriesPathRegex.FindStringSubmatch(u.Path); len(matches) > 1 {
			if sid := strings.TrimSpace(query.Get("sid")); sid != "" {
				return &ParsedInput{Kind: ContentTypeSeries, Mid: matches[1], ID: sid, RawURL: u.String()}
			}
		}
		if matches := listsPathRegex.FindStringSubmatch(u.Path); len(matches) > 1 {
			sid := strings.TrimSpace(matches[2])
			if sid == "" {
				sid = strings.TrimSpace(query.Get("sid"))
			}
			if sid != "" {
				kind := ContentTypeCollection
				if strings.EqualFold(strings.TrimSpace(query.Get("type")), "series") {
					kind = ContentTypeSeries
				}
				return &ParsedInput{Kind: kind, Mid: matches[1], ID: sid, RawURL: u.String()}
			}
		}
	}

	// Web playlist /list/{up_id}[?sid=...].
	if host == "www.bilibili.com" || host == "bilibili.com" {
		if matches := webListRegex.FindStringSubmatch(u.Path); len(matches) > 1 {
			upID := matches[1]
			if sid := strings.TrimSpace(query.Get("sid")); sid != "" {
				kind := ContentTypeCollection
				if strings.EqualFold(strings.TrimSpace(query.Get("type")), "series") {
					kind = ContentTypeSeries
				}
				return &ParsedInput{Kind: kind, Mid: upID, ID: sid, RawURL: u.String()}
			}
			return &ParsedInput{Kind: ContentTypeMediaList, ID: upID, RawURL: u.String()}
		}
	}

	// PGC / Bangumi.
	if matches := bangumiEPRegex.FindStringSubmatch(pathWithQuery); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeBangumi, IDKind: "ep", ID: matches[1], RawURL: u.String()}
	}
	if matches := bangumiSeasonRegex.FindStringSubmatch(pathWithQuery); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeBangumi, IDKind: "season", ID: matches[1], RawURL: u.String()}
	}
	if matches := bangumiMediaIDRegex.FindStringSubmatch(pathWithQuery); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeBangumi, IDKind: "media", ID: matches[1], RawURL: u.String()}
	}

	// Ordinary BV / AV video.
	if bv := bvIDRegex.FindString(pathWithQuery); bv != "" {
		return &ParsedInput{Kind: ContentTypeVideo, ID: bv, Page: page, RawURL: u.String()}
	}
	if matches := avIDRegex.FindStringSubmatch(pathWithQuery); len(matches) > 1 {
		return &ParsedInput{Kind: ContentTypeVideo, ID: "av" + matches[1], Page: page, RawURL: u.String()}
	}

	return nil
}

func parsePageQuery(q url.Values) int {
	raw := strings.TrimSpace(q.Get("p"))
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// IsBilibiliURL checks if a URL belongs to a Bilibili or b23 short-link domain.
func IsBilibiliURL(raw string) bool {
	host := parsedHostname(raw)
	return isDomainOrSubdomain(host, "bilibili.com") || isDomainOrSubdomain(host, "b23.tv")
}

func parsedHostname(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Hostname() == "" && !strings.Contains(raw, "://") {
		u, err = url.Parse("//" + raw)
		if err != nil {
			return ""
		}
	}
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
}

func isDomainOrSubdomain(host, domain string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	return host == domain || strings.HasSuffix(host, "."+domain)
}
