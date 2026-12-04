package bilibili

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"EasyDownload/internal/download/fetch"
	"EasyDownload/internal/infra/logger"
)

const (
	bilibiliUserAgent                 = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	maxBilibiliAPIResponseBytes       = 16 * 1024 * 1024
	bilibiliDefaultMultipartPartSize  = 4 * 1024 * 1024
	bilibiliDefaultMultipartThreshold = 8 * 1024 * 1024
)

func (bd *BilibiliDownloader) getContentLength(ctx context.Context, fetcher fetch.Fetcher, rawURL string) (int64, error) {
	if fetcher == nil {
		return 0, fmt.Errorf("fetcher is required")
	}
	probe, err := fetcher.Probe(ctx, fetch.ProbeRequest{
		URL:     rawURL,
		Headers: bd.bilibiliMediaHeaders(),
	})
	if err != nil {
		return 0, err
	}
	if probe.ContentSize <= 0 {
		return 0, fmt.Errorf("content length unavailable")
	}
	return probe.ContentSize, nil
}

func (bd *BilibiliDownloader) getContentLengthWithFallback(ctx context.Context, fetcher fetch.Fetcher, primaryURL string, backupURLs []string) int64 {
	urls := collectDownloadURLs(primaryURL, backupURLs)
	for index, rawURL := range urls {
		size, err := bd.getContentLength(ctx, fetcher, rawURL)
		if err == nil && size > 0 {
			return size
		}
		if err != nil {
			logger.Debug("Failed to get content length for URL %d/%d: %v", index+1, len(urls), err)
		}
	}
	return 0
}

// downloadFileWithFallback uses only CDN URLs which Bilibili declares as
// backups for the same DASH resource. Different qualities/media candidates
// are selected by the adapter and never placed in EquivalentMirrorURLs.
func (bd *BilibiliDownloader) downloadFileWithFallback(ctx context.Context, fetcher fetch.Fetcher, primaryURL string, backupURLs []string, temporaryPath string, knownSize int64, onProgress func(float64)) (string, error) {
	return bd.downloadFileWithResourceKey(ctx, fetcher, "", primaryURL, backupURLs, temporaryPath, knownSize, func(downloaded, total int64) {
		if onProgress != nil && total > 0 {
			onProgress(float64(downloaded) / float64(total) * 100)
		}
	}, nil)
}

func (bd *BilibiliDownloader) downloadFileWithResourceKey(
	ctx context.Context,
	fetcher fetch.Fetcher,
	resourceKey string,
	primaryURL string,
	backupURLs []string,
	temporaryPath string,
	knownSize int64,
	onProgress func(downloaded, total int64),
	onReset func(),
) (string, error) {
	urls := collectDownloadURLs(primaryURL, backupURLs)
	if len(urls) == 0 {
		return "", fmt.Errorf("no download URL available")
	}
	if fetcher == nil {
		return "", fmt.Errorf("fetcher is required")
	}
	result, err := fetcher.Download(ctx, fetch.Request{
		URL:                  urls[0],
		EquivalentMirrorURLs: urls[1:],
		Headers:              bd.bilibiliMediaHeaders(),
		Identity: fetch.ResourceIdentity{
			Key:          strings.TrimSpace(resourceKey),
			ExpectedSize: knownSize,
		},
		ResumePolicy: fetch.ResumePolicy{
			Enabled:                 true,
			RestartWhenRangeIgnored: true,
		},
		MultipartPolicy: bd.mediaMultipartPolicy(),
		RetryPolicy: fetch.RetryPolicy{
			MaxAttempts:    3,
			InitialBackoff: 200 * time.Millisecond,
			MaxBackoff:     2 * time.Second,
		},
	}, fetch.Destination{
		TemporaryPath:   temporaryPath,
		ResumeStatePath: temporaryPath + ".resume.json",
	}, func(progress fetch.Progress) {
		if progress.Kind == fetch.ProgressReset {
			if onReset != nil {
				onReset()
			}
			return
		}
		if onProgress != nil {
			onProgress(progress.Downloaded, progress.Total)
		}
	})
	if err != nil {
		return "", fmt.Errorf("all byte-equivalent Bilibili CDN URLs failed: %w", err)
	}
	if onProgress != nil && result.Total > 0 {
		onProgress(result.Downloaded, result.Total)
	}
	return result.TemporaryPath, nil
}

func (bd *BilibiliDownloader) mediaMultipartPolicy() fetch.MultipartPolicy {
	partSize := bd.multipartPartSize
	if partSize <= 0 {
		partSize = bilibiliDefaultMultipartPartSize
	}
	threshold := bd.multipartThreshold
	if threshold <= 0 {
		threshold = bilibiliDefaultMultipartThreshold
	}
	return fetch.MultipartPolicy{
		Enabled:   true,
		PartSize:  partSize,
		Threshold: threshold,
	}
}

func bilibiliMediaResourceKey(kind string, quality int, codecID int, primaryURL string, backupURLs []string) string {
	urls := collectDownloadURLs(primaryURL, backupURLs)
	for _, raw := range urls {
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		base := path.Base(strings.TrimSpace(parsed.Path))
		if base == "" || base == "." || base == "/" {
			continue
		}
		return fmt.Sprintf("bilibili:%s:q%d:c%d:%s", kind, quality, codecID, base)
	}
	return ""
}

func collectDownloadURLs(primaryURL string, backupURLs []string) []string {
	urls := make([]string, 0, 1+len(backupURLs))
	seen := make(map[string]struct{}, 1+len(backupURLs))
	add := func(rawURL string) {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" {
			return
		}
		if _, ok := seen[rawURL]; ok {
			return
		}
		seen[rawURL] = struct{}{}
		urls = append(urls, rawURL)
	}
	add(primaryURL)
	for _, rawURL := range backupURLs {
		add(rawURL)
	}
	if anyBilibiliMediaCDNURL(urls) {
		sort.SliceStable(urls, func(i, j int) bool {
			return bilibiliCDNPriority(urls[i]) < bilibiliCDNPriority(urls[j])
		})
	}
	return urls
}

func anyBilibiliMediaCDNURL(urls []string) bool {
	for _, raw := range urls {
		if isBilibiliMediaCDNURL(raw) {
			return true
		}
	}
	return false
}

func isBilibiliMediaCDNURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return false
	}
	return strings.HasPrefix(host, "upos-") ||
		isDomainOrSubdomain(host, "bilivideo.com") ||
		isDomainOrSubdomain(host, "bilivideo.cn") ||
		isDomainOrSubdomain(host, "acgvideo.com")
}

func bilibiliCDNPriority(raw string) int {
	u, err := url.Parse(raw)
	if err != nil {
		return 2
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return 2
	}
	if strings.Contains(host, "mcdn.") || isDomainOrSubdomain(host, "szbdyd.com") {
		return 3
	}
	if port := u.Port(); port != "" && port != "80" && port != "443" {
		return 3
	}
	if strings.HasPrefix(host, "upos-") {
		return 0
	}
	if isDomainOrSubdomain(host, "bilivideo.com") || isDomainOrSubdomain(host, "bilivideo.cn") || isDomainOrSubdomain(host, "acgvideo.com") {
		return 1
	}
	return 2
}

func (bd *BilibiliDownloader) bilibiliHeaders() map[string]string {
	bd.sessDataMu.RLock()
	sessData := bd.sessData
	bd.sessDataMu.RUnlock()
	return bilibiliHeadersWithCookies(sessData, bd.getBuvidCookie())
}

func bilibiliHeadersWithCookies(sessData, buvidCookie string) map[string]string {
	headers := map[string]string{
		"User-Agent":      bilibiliUserAgent,
		"Referer":         "https://www.bilibili.com/",
		"Origin":          "https://www.bilibili.com",
		"Accept":          "application/json, text/plain, */*",
		"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
	}
	var cookies []string
	if sessData != "" {
		cookies = append(cookies, fmt.Sprintf("SESSDATA=%s", sessData))
	}
	if buvidCookie != "" {
		cookies = append(cookies, buvidCookie)
	}
	if len(cookies) > 0 {
		headers["Cookie"] = strings.Join(cookies, "; ")
	}
	return headers
}

// bilibiliMediaHeaders deliberately excludes the Bilibili session cookie.
// DASH URLs and their byte-equivalent mirrors are hosted by media CDNs; a
// browser would not send a .bilibili.com cookie to those hosts either. The
// signed media URL is the authorization capability for the byte transfer.
func (bd *BilibiliDownloader) bilibiliMediaHeaders() map[string]string {
	return map[string]string{
		"User-Agent":      bilibiliUserAgent,
		"Referer":         "https://www.bilibili.com/",
		"Origin":          "https://www.bilibili.com",
		"Accept":          "*/*",
		"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
	}
}

func (bd *BilibiliDownloader) setHeaders(req *http.Request) {
	for key, value := range bd.bilibiliHeaders() {
		req.Header.Set(key, value)
	}
}

func (bd *BilibiliDownloader) setHeadersWithSessData(req *http.Request, sessData string) {
	for key, value := range bilibiliHeadersWithCookies(sessData, bd.getBuvidCookie()) {
		req.Header.Set(key, value)
	}
}

func (bd *BilibiliDownloader) ensureEphemeralBuvid(ctx context.Context) string {
	if ctx == nil {
		ctx = context.Background()
	}
	bd.buvidMu.Lock()
	if bd.buvidCookie != "" {
		cookie := bd.buvidCookie
		bd.buvidMu.Unlock()
		return cookie
	}
	if bd.buvidFetchCh != nil {
		ch := bd.buvidFetchCh
		bd.buvidMu.Unlock()
		select {
		case <-ch:
			return bd.getBuvidCookie()
		case <-ctx.Done():
			return ""
		}
	}
	if bd.buvidAttempted {
		bd.buvidMu.Unlock()
		return ""
	}
	ch := make(chan struct{})
	bd.buvidFetchCh = ch
	bd.buvidMu.Unlock()

	cookie := bd.fetchEphemeralBuvid(ctx)

	bd.buvidMu.Lock()
	if cookie != "" {
		bd.buvidCookie = cookie
		bd.buvidAttempted = true
	}
	bd.buvidFetchCh = nil
	close(ch)
	bd.buvidMu.Unlock()
	return cookie
}

func (bd *BilibiliDownloader) fetchEphemeralBuvid(ctx context.Context) string {
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.bilibili.com/x/frontend/finger/spi", nil)
	if err != nil {
		return ""
	}
	for key, value := range bilibiliHeadersWithCookies("", "") {
		req.Header.Set(key, value)
	}
	resp, err := bd.do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return ""
	}
	var result struct {
		Code int `json:"code"`
		Data struct {
			B3 string `json:"b_3"`
			B4 string `json:"b_4"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil || result.Code != 0 {
		return ""
	}
	var pairs []string
	if b3 := strings.TrimSpace(result.Data.B3); b3 != "" {
		pairs = append(pairs, "buvid3="+b3)
	}
	if b4 := strings.TrimSpace(result.Data.B4); b4 != "" {
		pairs = append(pairs, "buvid4="+b4)
	}
	return strings.Join(pairs, "; ")
}

// doAPIJSON performs a Bilibili JSON GET request. If the request hits HTTP 412
// or business risk-control codes (-412 / -352) without an anonymous buvid3 cookie,
// it lazily fetches buvid3/buvid4 via x/frontend/finger/spi and retries once.
func (bd *BilibiliDownloader) doAPIJSON(ctx context.Context, apiURL, sessData string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	hadBuvid := strings.Contains(strings.ToLower(bd.getBuvidCookie()), "buvid3=")

	send := func() (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
		if err != nil {
			return 0, nil, err
		}
		bd.setHeadersWithSessData(req, sessData)
		resp, err := bd.do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
			return resp.StatusCode, nil, &bilibiliAPIError{StatusCode: resp.StatusCode}
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBilibiliAPIResponseBytes))
		if err != nil {
			return resp.StatusCode, nil, err
		}
		return resp.StatusCode, body, nil
	}

	status, body, err := send()
	if err != nil {
		if status == http.StatusPreconditionFailed && !hadBuvid && bd.ensureEphemeralBuvid(ctx) != "" {
			_, retryBody, retryErr := send()
			return retryBody, retryErr
		}
		return nil, err
	}

	if !hadBuvid {
		var envelope struct {
			Code int `json:"code"`
		}
		if json.Unmarshal(body, &envelope) == nil && (envelope.Code == -412 || envelope.Code == -352) {
			if bd.ensureEphemeralBuvid(ctx) != "" {
				_, retryBody, retryErr := send()
				if retryErr == nil {
					return retryBody, nil
				}
				return nil, retryErr
			}
		}
	}
	return body, nil
}

// doText performs a Bilibili text/HTML GET request with lazy 412 buvid retry.
func (bd *BilibiliDownloader) doText(ctx context.Context, rawURL, sessData string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	hadBuvid := strings.Contains(strings.ToLower(bd.getBuvidCookie()), "buvid3=")

	send := func() (int, string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return 0, "", err
		}
		bd.setHeadersWithSessData(req, sessData)
		resp, err := bd.do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
			return resp.StatusCode, "", &bilibiliAPIError{StatusCode: resp.StatusCode}
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBilibiliAPIResponseBytes))
		if err != nil {
			return resp.StatusCode, "", err
		}
		return resp.StatusCode, string(body), nil
	}

	status, text, err := send()
	if err != nil {
		if status == http.StatusPreconditionFailed && !hadBuvid && bd.ensureEphemeralBuvid(ctx) != "" {
			_, retryText, retryErr := send()
			return retryText, retryErr
		}
		return "", err
	}
	return text, nil
}

// doAPIJSONPost performs a Bilibili JSON POST request (used by Gongfang mall APIs)
// with lazy buvid retry on HTTP 412 or business codes -412 / -352.
func (bd *BilibiliDownloader) doAPIJSONPost(ctx context.Context, apiURL string, payload any, sessData string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	hadBuvid := strings.Contains(strings.ToLower(bd.getBuvidCookie()), "buvid3=")

	send := func() (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(rawPayload))
		if err != nil {
			return 0, nil, err
		}
		bd.setHeadersWithSessData(req, sessData)
		req.Header.Set("Content-Type", "application/json;charset=utf-8")
		resp, err := bd.do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
			return resp.StatusCode, nil, &bilibiliAPIError{StatusCode: resp.StatusCode}
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBilibiliAPIResponseBytes))
		if err != nil {
			return resp.StatusCode, nil, err
		}
		return resp.StatusCode, body, nil
	}

	status, body, err := send()
	if err != nil {
		if status == http.StatusPreconditionFailed && !hadBuvid && bd.ensureEphemeralBuvid(ctx) != "" {
			_, retryBody, retryErr := send()
			return retryBody, retryErr
		}
		return nil, err
	}

	if !hadBuvid {
		var envelope struct {
			Code int `json:"code"`
		}
		if json.Unmarshal(body, &envelope) == nil && (envelope.Code == -412 || envelope.Code == -352) {
			if bd.ensureEphemeralBuvid(ctx) != "" {
				_, retryBody, retryErr := send()
				if retryErr == nil {
					return retryBody, nil
				}
				return nil, retryErr
			}
		}
	}
	return body, nil
}
