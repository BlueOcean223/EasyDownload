package proxy

import (
	"EasyDownload/internal/download/wechat"
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/elazarl/goproxy"
	"github.com/leanovate/gopter"
	"github.com/leanovate/gopter/gen"
	"github.com/leanovate/gopter/prop"
)

func TestProxyServerSetPortOnlyChangesStoppedListener(t *testing.T) {
	server := NewProxyServer(nil, 8899)
	if err := server.SetPort(9999); err != nil {
		t.Fatalf("SetPort while stopped returned error: %v", err)
	}
	if got := server.GetPort(); got != 9999 {
		t.Fatalf("GetPort = %d, want 9999", got)
	}
	if err := server.SetPort(0); err == nil {
		t.Fatal("SetPort accepted an invalid port")
	}

	server.mu.Lock()
	server.running = true
	server.mu.Unlock()
	if err := server.SetPort(10000); err == nil {
		t.Fatal("SetPort changed a running listener")
	}
	if got := server.GetPort(); got != 9999 {
		t.Fatalf("running server port changed to %d", got)
	}
	if err := server.SetPort(9999); err != nil {
		t.Fatalf("idempotent SetPort on running listener returned error: %v", err)
	}
}

func TestProxyVideoCallbackCanBeReplacedConcurrently(t *testing.T) {
	server := NewProxyServer(nil, 8899)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			server.SetVideoCallback(func(wechat.VideoInfo) {})
		}()
		go func() {
			defer wg.Done()
			if callback := server.videoCallback(); callback != nil {
				callback(wechat.VideoInfo{})
			}
		}()
	}
	wg.Wait()
}

// For any video streaming domain (finder.video.qq.com, findermp.video.qq.com, szextshort.weixin.qq.com),
// that domain should NOT appear in the MITM configuration list.
// This ensures video streaming domains pass through directly without MITM to avoid slow video loading.
func TestHostMatchesDomain(t *testing.T) {
	cases := []struct {
		name   string
		host   string
		domain string
		want   bool
	}{
		{"exact", "finder.video.qq.com", "finder.video.qq.com", true},
		{"subdomain", "a.finder.video.qq.com", "finder.video.qq.com", true},
		{"with port", "finder.video.qq.com:443", "finder.video.qq.com", true},
		{"lookalike", "finder.video.qq.com.evil.example", "finder.video.qq.com", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hostMatchesDomain(tc.host, tc.domain); got != tc.want {
				t.Fatalf("hostMatchesDomain(%q, %q) = %v, want %v", tc.host, tc.domain, got, tc.want)
			}
		})
	}
}

func TestStrictMITMAllowlist(t *testing.T) {
	if !shouldMITMHost("channels.weixin.qq.com:443") {
		t.Fatal("expected WeChat page domain to be MITM'ed")
	}
	if shouldMITMHost("example.com:443") {
		t.Fatal("non-allowlisted domain must pass through")
	}
	if shouldMITMHost("finder.video.qq.com:443") {
		t.Fatal("video streaming domain must pass through")
	}
}

func TestHTMLUnsupportedEncodingPreservesBody(t *testing.T) {
	ps := NewProxyServer(nil, 0)
	original := []byte("<html><body>unchanged</body></html>")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":     []string{"text/html; charset=utf-8"},
			"Content-Encoding": []string{"zstd"},
		},
		Body:          io.NopCloser(bytes.NewReader(original)),
		ContentLength: int64(len(original)),
	}

	gotResp := ps.handleWeChatHTMLResponse(resp, nil)
	got, err := io.ReadAll(gotResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("body=%q, want %q", got, original)
	}
	if enc := gotResp.Header.Get("Content-Encoding"); enc != "zstd" {
		t.Fatalf("Content-Encoding=%q, want zstd", enc)
	}
}

func TestPrepareWeChatAssetRequestStripsCacheAndZstd(t *testing.T) {
	ps := NewProxyServer(nil, 0)
	req, _ := http.NewRequest(http.MethodGet, "https://channels.weixin.qq.com/web/pages/home", nil)
	req.Header.Set("If-None-Match", `"etag-1"`)
	req.Header.Set("If-Modified-Since", "Mon, 01 Jan 2026 00:00:00 GMT")
	req.Header.Set("Accept-Encoding", "gzip, deflate, br, zstd")

	gotReq, gotResp := ps.prepareWeChatAssetRequest(req, nil)
	if gotResp != nil {
		t.Fatalf("expected nil short-circuit response, got %v", gotResp)
	}
	if gotReq.Header.Get("If-None-Match") != "" {
		t.Fatalf("If-None-Match should be stripped")
	}
	if gotReq.Header.Get("If-Modified-Since") != "" {
		t.Fatalf("If-Modified-Since should be stripped")
	}
	if ae := gotReq.Header.Get("Accept-Encoding"); ae != "gzip, br" {
		t.Fatalf("Accept-Encoding = %q, want %q", ae, "gzip, br")
	}
}

func TestHandleWeChatHTMLStripsAltSvcAndSetsNoStore(t *testing.T) {
	ps := NewProxyServer(nil, 0)
	ps.jsInjector.SetVersion("vtest")
	original := []byte(`<html><head></head><body><script src="/app.js"></script></body></html>`)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":  []string{"text/html; charset=utf-8"},
			"Alt-Svc":       []string{`h3=":443"; ma=86400`},
			"ETag":          []string{`"abc"`},
			"Last-Modified": []string{"Mon, 01 Jan 2026 00:00:00 GMT"},
		},
		Body:          io.NopCloser(bytes.NewReader(original)),
		ContentLength: int64(len(original)),
	}

	gotResp := ps.handleWeChatHTMLResponse(resp, nil)
	body, err := io.ReadAll(gotResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if gotResp.Header.Get("Alt-Svc") != "" {
		t.Fatalf("Alt-Svc must be stripped to prevent QUIC bypass")
	}
	if gotResp.Header.Get("ETag") != "" || gotResp.Header.Get("Last-Modified") != "" {
		t.Fatalf("cache validators must be stripped on rewritten HTML")
	}
	if !strings.Contains(gotResp.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("Cache-Control = %q, want no-store", gotResp.Header.Get("Cache-Control"))
	}
	if !strings.Contains(string(body), "/app.js?v=vtest") {
		t.Fatalf("expected versioned JS link in rewritten HTML")
	}
}

func TestHandleWeChatJSRewritesVersionedImportsAndDeduplicatesBudget(t *testing.T) {
	ps := NewProxyServer(nil, 0)
	ps.jsInjector.SetVersion("vtest")

	makeCtx := func(rawURL string) *goproxy.ProxyCtx {
		u, _ := url.Parse(rawURL)
		return &goproxy.ProxyCtx{
			Req: &http.Request{Method: http.MethodGet, URL: u},
		}
	}

	// 1. Versioned JS without capture hooks should still rewrite dynamic imports.
	verURL := "https://res.wx.qq.com/t/wx_fed/finder/web/web-finder/res/js/entry.publish.js?v=vtest"
	verBody := []byte(`import("./chunk.js"); import x from "./dep.js";`)
	verResp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"application/javascript"},
			"Alt-Svc":      []string{`h3=":443"`},
		},
		Body:          io.NopCloser(bytes.NewReader(verBody)),
		ContentLength: int64(len(verBody)),
	}
	gotVer := ps.handleWeChatJSResponse(verResp, makeCtx(verURL))
	gotVerBytes, _ := io.ReadAll(gotVer.Body)
	if gotVer.Header.Get("Alt-Svc") != "" {
		t.Fatalf("Alt-Svc must be stripped on JS responses")
	}
	if !strings.Contains(string(gotVerBytes), `import("./chunk.js?v=vtest")`) ||
		!strings.Contains(string(gotVerBytes), `from "./dep.js?v=vtest"`) {
		t.Fatalf("expected dynamic imports to be versioned, got: %s", gotVerBytes)
	}

	// 2. Repeated fetches of the same candidate bundle URL should not exhaust budget.
	bundleURL := "https://res.wx.qq.com/t/wx_fed/finder/web/web-finder/res/js/feed.publish.abc.js?v=vtest"
	bundleBody := []byte(`class F { async finderGetCommentDetail(e) { return e; } nextSync(){} }`)
	for i := 0; i < 12; i++ {
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/javascript"},
			},
			Body:          io.NopCloser(bytes.NewReader(bundleBody)),
			ContentLength: int64(len(bundleBody)),
		}
		got := ps.handleWeChatJSResponse(resp, makeCtx(bundleURL))
		b, _ := io.ReadAll(got.Body)
		if !strings.Contains(string(b), "__easydownload_tryUpdateFromAny__") {
			t.Fatalf("iteration %d: expected repeated bundle URL to remain injectable", i)
		}
	}

	// 3. Session reset clears tracked distinct paths.
	ps.resetInjectionSession()
	ps.injectedJSMu.Lock()
	count := len(ps.injectedJSPaths)
	ps.injectedJSMu.Unlock()
	if count != 0 {
		t.Fatalf("expected injectedJSPaths to be empty after reset, got %d", count)
	}
}

func TestJSUnsupportedEncodingPreservesBody(t *testing.T) {
	ps := NewProxyServer(nil, 0)
	u, _ := url.Parse("https://res.wx.qq.com/t/wx_fed/finder/web/web-finder/res/js/virtual_svg-icons-register.publish.js")
	original := []byte("fake-zstd-payload-get media(){}")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":     []string{"application/javascript"},
			"Content-Encoding": []string{"zstd"},
		},
		Body:          io.NopCloser(bytes.NewReader(original)),
		ContentLength: int64(len(original)),
	}

	gotResp := ps.handleWeChatJSResponse(resp, &goproxy.ProxyCtx{
		Req: &http.Request{Method: http.MethodGet, URL: u},
	})
	got, err := io.ReadAll(gotResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("unsupported JS encoding body modified: got %q, want %q", got, original)
	}
	if enc := gotResp.Header.Get("Content-Encoding"); enc != "zstd" {
		t.Fatalf("Content-Encoding = %q, want zstd", enc)
	}
}

func TestMITMDomainConfigurationProperty(t *testing.T) {
	parameters := gopter.DefaultTestParameters()
	parameters.MinSuccessfulTests = 100
	properties := gopter.NewProperties(parameters)

	mitmDomains := MITMDomains()
	passThroughDomains := PassThroughDomains()

	properties.Property("video streaming domains are not in MITM list", prop.ForAll(
		func(domainIndex int) bool {
			domain := passThroughDomains[domainIndex%len(passThroughDomains)]
			for _, mitmDomain := range mitmDomains {
				if strings.Contains(mitmDomain, domain) || strings.Contains(domain, mitmDomain) {
					return false
				}
			}
			return true
		},
		gen.IntRange(0, len(passThroughDomains)-1),
	))

	properties.Property("MITM domains are page content domains only", prop.ForAll(
		func(domainIndex int) bool {
			domain := mitmDomains[domainIndex%len(mitmDomains)]
			videoPatterns := []string{
				"finder.video",
				"findermp.video",
				"szextshort",
			}

			for _, pattern := range videoPatterns {
				if strings.Contains(domain, pattern) {
					return false
				}
			}
			return true
		},
		gen.IntRange(0, len(mitmDomains)-1),
	))

	properties.Property("pass-through domains are video streaming domains", prop.ForAll(
		func(domainIndex int) bool {
			domain := passThroughDomains[domainIndex%len(passThroughDomains)]
			videoPatterns := []string{
				"finder.video",
				"findermp.video",
				"szextshort",
				"mpvideo.qpic.cn",
			}

			for _, pattern := range videoPatterns {
				if strings.Contains(domain, pattern) {
					return true
				}
			}
			return false
		},
		gen.IntRange(0, len(passThroughDomains)-1),
	))

	properties.Property("MITM and pass-through domains are disjoint", prop.ForAll(
		func(mitmIdx, passIdx int) bool {
			mitmDomain := mitmDomains[mitmIdx%len(mitmDomains)]
			passDomain := passThroughDomains[passIdx%len(passThroughDomains)]
			return mitmDomain != passDomain &&
				!strings.Contains(mitmDomain, passDomain) &&
				!strings.Contains(passDomain, mitmDomain)
		},
		gen.IntRange(0, len(mitmDomains)-1),
		gen.IntRange(0, len(passThroughDomains)-1),
	))

	properties.TestingRun(t)
}

func TestInjectDownloadButtonScriptUnicodeNoPanic(t *testing.T) {
	ps := NewProxyServer(nil, 0)
	// Turkish capital I with dot above ('İ' U+0130) expands byte length under strings.ToLower.
	html := "<html><!-- İİİİİİİİİİ --><HEAD data-x=\"İ\"><title>Test</title></HEAD><body>hello İ</body></html>"
	out := ps.injectDownloadButtonScript(html)
	if !strings.Contains(out, `<HEAD data-x="İ"><script>`) {
		t.Fatalf("expected script injected immediately after <HEAD ...>, got prefix: %q", out[:min(len(out), 160)])
	}
	if !strings.Contains(out, "window.__easydownload_token__=") {
		t.Fatalf("expected session anti-CSRF token injected into script")
	}
}

func TestHandleWeChatAPIRequestRequiresSessionTokenAndAllowedHTTPSHost(t *testing.T) {
	ps := NewProxyServer(nil, 0)
	token := ps.jsInjector.GetSessionToken()
	if token == "" {
		t.Fatal("expected initial proxy session token")
	}

	makeReq := func(rawURL, host, headerToken string) *http.Request {
		req, err := http.NewRequest(http.MethodPost, rawURL, strings.NewReader(`{"ts":1}`))
		if err != nil {
			t.Fatal(err)
		}
		if host != "" {
			req.Host = host
		}
		if headerToken != "" {
			req.Header.Set(wechatAPITokenHeader, headerToken)
		}
		return req
	}

	// 1. Missing token -> 403 Forbidden
	_, resp := ps.handleWeChatAPIRequest(makeReq("https://channels.weixin.qq.com/res-downloader/wechat?type=ping", "channels.weixin.qq.com", ""), nil)
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for missing token, got %v", resp)
	}

	// 2. Wrong token -> 403 Forbidden
	_, resp = ps.handleWeChatAPIRequest(makeReq("https://channels.weixin.qq.com/res-downloader/wechat?type=ping", "channels.weixin.qq.com", "wrong-token"), nil)
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong token, got %v", resp)
	}

	// 3. Plain HTTP -> ignored (nil response, not intercepted)
	_, resp = ps.handleWeChatAPIRequest(makeReq("http://channels.weixin.qq.com/res-downloader/wechat?type=ping", "channels.weixin.qq.com", token), nil)
	if resp != nil {
		t.Fatalf("expected plain HTTP request not to be intercepted, got status %d", resp.StatusCode)
	}

	// 4. Unanchored evil host -> ignored
	_, resp = ps.handleWeChatAPIRequest(makeReq("https://channels.weixin.qq.com.evil.example/res-downloader/wechat?type=ping", "channels.weixin.qq.com.evil.example", token), nil)
	if resp != nil {
		t.Fatalf("expected evil lookalike host not to be intercepted, got status %d", resp.StatusCode)
	}

	// 5. Valid HTTPS + exact host + valid session token -> 200 OK
	_, resp = ps.handleWeChatAPIRequest(makeReq("https://channels.weixin.qq.com/res-downloader/wechat?type=ping", "channels.weixin.qq.com", token), nil)
	if resp == nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for valid WeChat API request, got %v", resp)
	}
}

func TestDialUpstreamConnectChainsThroughHTTPProxy(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var receivedTarget string
	var receivedAuth string
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		req, readErr := http.ReadRequest(bufio.NewReader(conn))
		if readErr != nil {
			return
		}
		receivedTarget = req.Host
		receivedAuth = req.Header.Get("Proxy-Authorization")
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\nhello-tunnel"))
	}()

	ps := NewProxyServer(nil, 0)
	ps.SetUpstreamProxy("http://alice:secret@" + ln.Addr().String())

	conn, err := ps.dialUpstreamConnect(nil, "tcp", "example.com:443")
	if err != nil {
		t.Fatalf("dialUpstreamConnect failed: %v", err)
	}
	defer conn.Close()

	buf := make([]byte, len("hello-tunnel"))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read tunnel payload failed: %v", err)
	}
	<-done

	if string(buf) != "hello-tunnel" {
		t.Fatalf("tunnel payload = %q, want hello-tunnel", string(buf))
	}
	if receivedTarget != "example.com:443" {
		t.Fatalf("CONNECT target = %q, want example.com:443", receivedTarget)
	}
	if !strings.HasPrefix(receivedAuth, "Basic ") {
		t.Fatalf("expected Basic Proxy-Authorization header, got %q", receivedAuth)
	}
}
