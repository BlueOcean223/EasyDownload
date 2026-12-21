package proxy

import (
	"EasyDownload/internal/download/wechat"
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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
	if !shouldMITMHost("res.wx.qq.com:443") {
		t.Fatal("expected res.wx.qq.com to be MITM'ed")
	}
	if !shouldMITMHost("res2.wx.qq.com:443") {
		t.Fatal("expected res2.wx.qq.com to be MITM'ed")
	}
	if shouldMITMHost("wxapp.tc.qq.com:443") {
		t.Fatal("unused wxapp.tc.qq.com must NOT be MITM'ed")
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

func TestHandleWeChatHTMLStripsAltSvcCSPAndSRI(t *testing.T) {
	ps := NewProxyServer(nil, 0)
	ps.jsInjector.SetVersion("vtest")
	original := []byte(`<html><head></head><body><script src="/app.js" integrity="sha384-abc123" crossorigin="anonymous"></script><script src='/two.js' INTEGRITY='sha256-xyz'></script></body></html>`)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":                        []string{"TEXT/HTML; charset=utf-8"},
			"Alt-Svc":                             []string{`h3=":443"; ma=86400`},
			"Content-Security-Policy":             []string{"default-src 'self'"},
			"Content-Security-Policy-Report-Only": []string{"script-src 'strict-dynamic'"},
			"ETag":                                []string{`"abc"`},
			"Last-Modified":                       []string{"Mon, 01 Jan 2026 00:00:00 GMT"},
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
		t.Fatal("Alt-Svc must be stripped to prevent QUIC bypass")
	}
	if gotResp.Header.Get("Content-Security-Policy") != "" || gotResp.Header.Get("Content-Security-Policy-Report-Only") != "" {
		t.Fatal("CSP headers must be stripped on rewritten HTML")
	}
	if gotResp.Header.Get("ETag") != "" || gotResp.Header.Get("Last-Modified") != "" {
		t.Fatal("cache validators must be stripped on rewritten HTML")
	}
	if !strings.Contains(gotResp.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("Cache-Control = %q, want no-store", gotResp.Header.Get("Cache-Control"))
	}
	if strings.Contains(strings.ToLower(string(body)), "integrity=") {
		t.Fatalf("expected SRI integrity attributes to be stripped, got: %s", body)
	}
	if !strings.Contains(string(body), "/app.js?v=vtest") || !strings.Contains(string(body), `crossorigin="anonymous"`) {
		t.Fatalf("expected versioned JS link and non-SRI attributes preserved, got: %s", body)
	}
	if ps.Diagnostics().HTMLRewritten != 1 {
		t.Fatalf("HTMLRewritten = %d, want 1", ps.Diagnostics().HTMLRewritten)
	}
}

func TestHandleWeChatJSRewritesVersionedImportsRelaxedPathAndContentType(t *testing.T) {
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
		t.Fatal("Alt-Svc must be stripped on JS responses")
	}
	if !strings.Contains(string(gotVerBytes), `import("./chunk.js?v=vtest")`) ||
		!strings.Contains(string(gotVerBytes), `from "./dep.js?v=vtest"`) {
		t.Fatalf("expected dynamic imports to be versioned, got: %s", gotVerBytes)
	}

	// 2. Finder JS on res2.wx.qq.com WITHOUT "publish" in URL and uppercase ecmascript CT should be injected.
	bundleURL := "https://res2.wx.qq.com/t/wx_fed/finder/web/web-finder/res/js/feed.chunk.abc.js"
	bundleBody := []byte(`class F { finderGetCommentDetail(e) { return e; } nextSync(){} }`)
	for i := 0; i < 12; i++ {
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"Application/ECMAScript; charset=utf-8"},
			},
			Body:          io.NopCloser(bytes.NewReader(bundleBody)),
			ContentLength: int64(len(bundleBody)),
		}
		got := ps.handleWeChatJSResponse(resp, makeCtx(bundleURL))
		b, _ := io.ReadAll(got.Body)
		if !strings.Contains(string(b), "__easydownload_tryUpdateFromAny__") {
			t.Fatalf("iteration %d: expected relaxed bundle URL & ecmascript CT to be injectable", i)
		}
	}
	if ps.Diagnostics().JSInjected != 12 {
		t.Fatalf("JSInjected = %d, want 12", ps.Diagnostics().JSInjected)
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
	html := "<html><!-- İİİİİİİİİİ --><HEAD data-x=\"İ\"><title>Test</title></HEAD><body>hello İ</body></html>"
	out := ps.injectDownloadButtonScript(html)
	if !strings.Contains(out, `<HEAD data-x="İ"><script>`) {
		t.Fatalf("expected script injected immediately after <HEAD ...>, got prefix: %q", out[:min(len(out), 160)])
	}
	if !strings.Contains(out, "window.__easydownload_token__=") {
		t.Fatalf("expected session anti-CSRF token injected into script")
	}
}

func TestHandleWeChatAPIRequestRequiresSessionTokenAndTracksDiagnostics(t *testing.T) {
	ps := NewProxyServer(nil, 0)
	token := ps.jsInjector.GetSessionToken()
	if token == "" {
		t.Fatal("expected initial proxy session token")
	}

	makeReq := func(rawURL, host, headerToken, body string) *http.Request {
		req, err := http.NewRequest(http.MethodPost, rawURL, strings.NewReader(body))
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
	_, resp := ps.handleWeChatAPIRequest(makeReq("https://channels.weixin.qq.com/res-downloader/wechat?type=ping", "channels.weixin.qq.com", "", `{"ts":1}`), nil)
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for missing token, got %v", resp)
	}

	// 2. Wrong token -> 403 Forbidden
	_, resp = ps.handleWeChatAPIRequest(makeReq("https://channels.weixin.qq.com/res-downloader/wechat?type=ping", "channels.weixin.qq.com", "wrong-token", `{"ts":1}`), nil)
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong token, got %v", resp)
	}

	// 3. Plain HTTP -> ignored
	_, resp = ps.handleWeChatAPIRequest(makeReq("http://channels.weixin.qq.com/res-downloader/wechat?type=ping", "channels.weixin.qq.com", token, `{"ts":1}`), nil)
	if resp != nil {
		t.Fatalf("expected plain HTTP request not to be intercepted, got status %d", resp.StatusCode)
	}

	// 4. Unanchored evil host & removed wxapp.tc.qq.com -> ignored
	_, resp = ps.handleWeChatAPIRequest(makeReq("https://channels.weixin.qq.com.evil.example/res-downloader/wechat?type=ping", "channels.weixin.qq.com.evil.example", token, `{"ts":1}`), nil)
	if resp != nil {
		t.Fatalf("expected evil lookalike host not to be intercepted, got status %d", resp.StatusCode)
	}
	_, resp = ps.handleWeChatAPIRequest(makeReq("https://wxapp.tc.qq.com/res-downloader/wechat?type=ping", "wxapp.tc.qq.com", token, `{"ts":1}`), nil)
	if resp != nil {
		t.Fatalf("expected removed wxapp.tc.qq.com not to be intercepted, got status %d", resp.StatusCode)
	}

	// 5. Valid HTTPS + exact host + valid session token -> 200 OK & updates PingsReceived/LastPingAt
	_, resp = ps.handleWeChatAPIRequest(makeReq("https://channels.weixin.qq.com/res-downloader/wechat?type=ping", "channels.weixin.qq.com", token, `{"ts":1}`), nil)
	if resp == nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for valid WeChat API request, got %v", resp)
	}
	diag := ps.Diagnostics()
	if diag.PingsReceived != 1 || diag.LastPingAt == "" {
		t.Fatalf("expected PingsReceived=1 and non-empty LastPingAt, got %+v", diag)
	}

	// 6. Live skipped notification updates LiveSkippedCount
	_, resp = ps.handleWeChatAPIRequest(makeReq("https://channels.weixin.qq.com/res-downloader/wechat?type=live_skipped", "channels.weixin.qq.com", token, `{"url":"https://live.example/a.m3u8"}`), nil)
	if resp == nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for live_skipped, got %v", resp)
	}
	// Direct m3u8 payload via type=1 also increments LiveSkippedCount
	_, resp = ps.handleWeChatAPIRequest(makeReq("https://channels.weixin.qq.com/res-downloader/wechat?type=1", "channels.weixin.qq.com", token, `{"media":[{"url":"https://live.example/stream.m3u8"}]}`), nil)
	if resp == nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for type=1 live payload, got %v", resp)
	}
	if got := ps.Diagnostics().LiveSkippedCount; got != 2 {
		t.Fatalf("LiveSkippedCount = %d, want 2", got)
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

func TestUpstreamSafeguardsLoopbackRFC1918BypassAndSelfLoopGuard(t *testing.T) {
	ps := NewProxyServer(nil, 8899)
	ps.SetUpstreamProxy("http://127.0.0.1:7890")

	bypassTargets := []string{
		"http://localhost:8080/api",
		"http://127.0.0.1:8080/api",
		"http://[::1]:8080/api",
		"http://printer.local/status",
		"http://10.0.0.5:8080/x",
		"http://172.16.0.10:443/x",
		"http://192.168.1.1/router",
		"http://169.254.169.254/latest",
	}
	for _, raw := range bypassTargets {
		req, _ := http.NewRequest(http.MethodGet, raw, nil)
		u, err := ps.upstreamProxyForRequest(req)
		if err != nil {
			t.Fatalf("upstreamProxyForRequest(%q) error: %v", raw, err)
		}
		if u != nil {
			t.Fatalf("expected %q to bypass upstream proxy, got %v", raw, u)
		}
	}

	// External host uses upstream proxy.
	extReq, _ := http.NewRequest(http.MethodGet, "https://channels.weixin.qq.com/web/pages/home", nil)
	u, err := ps.upstreamProxyForRequest(extReq)
	if err != nil || u == nil || u.Host != "127.0.0.1:7890" {
		t.Fatalf("expected external host to use upstream 127.0.0.1:7890, got u=%v err=%v", u, err)
	}

	// Self-loop guard: upstream pointing to EasyDownload's own listen port must be ignored.
	for _, selfURL := range []string{"http://127.0.0.1:8899", "http://localhost:8899", "http://[::1]:8899"} {
		ps.SetUpstreamProxy(selfURL)
		got, err := ps.upstreamProxyForRequest(extReq)
		if err != nil {
			t.Fatalf("unexpected error for %q: %v", selfURL, err)
		}
		if got != nil {
			t.Fatalf("self-loop upstream %q must be ignored, got %v", selfURL, got)
		}
	}
}

func TestAutoUpstreamPrecedenceAndStopClearsAutoUpstream(t *testing.T) {
	ps := NewProxyServer(nil, 8899)
	ps.SetProxyMode(ProxyModePAC)
	ps.SetAutoUpstreamProxy("http://127.0.0.1:7890")

	if got := ps.EffectiveUpstreamProxy(); got != "http://127.0.0.1:7890" {
		t.Fatalf("EffectiveUpstreamProxy = %q, want auto-chained", got)
	}
	if d := ps.Diagnostics(); d.ProxyMode != ProxyModePAC || d.AutoChainedUpstream != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected diagnostics: %+v", d)
	}

	// Explicit upstream takes precedence over auto-chained.
	ps.SetUpstreamProxy("socks5://127.0.0.1:1080")
	if got := ps.EffectiveUpstreamProxy(); got != "socks5://127.0.0.1:1080" {
		t.Fatalf("EffectiveUpstreamProxy = %q, want explicit upstream", got)
	}

	// Clearing explicit falls back to auto-chained.
	ps.SetUpstreamProxy("")
	if got := ps.EffectiveUpstreamProxy(); got != "http://127.0.0.1:7890" {
		t.Fatalf("EffectiveUpstreamProxy = %q, want auto-chained fallback", got)
	}

	// Stop clears ephemeral auto-chained upstream.
	_ = ps.Stop()
	if got := ps.EffectiveUpstreamProxy(); got != "" {
		t.Fatalf("expected auto-chained upstream to be cleared on Stop, got %q", got)
	}
}

func TestPACEndpointAndLiveMITMHandshakeDiagnostics(t *testing.T) {
	caCert, cm := newTestCA(t)

	ps := NewProxyServer(cm, 0)
	if err := ps.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer ps.Stop()

	// 1. Verify /proxy.pac via NonproxyHandler on the live listener.
	pacURL := ps.PACURL()
	resp, err := http.Get(pacURL)
	if err != nil {
		t.Fatalf("GET %s failed: %v", pacURL, err)
	}
	pacBytes, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PAC status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "application/x-ns-proxy-autoconfig") {
		t.Fatalf("PAC Content-Type = %q", resp.Header.Get("Content-Type"))
	}
	pacText := string(pacBytes)
	wantProxyDirective := fmt.Sprintf("PROXY 127.0.0.1:%d", ps.effectiveListenPort())
	for _, want := range []string{"FindProxyForURL", "channels.weixin.qq.com", "res.wx.qq.com", "res2.wx.qq.com", wantProxyDirective, `"DIRECT"`} {
		if !strings.Contains(pacText, want) {
			t.Fatalf("PAC script missing %q:\n%s", want, pacText)
		}
	}
	if strings.Contains(pacText, "wxapp.tc.qq.com") {
		t.Fatalf("PAC script should not include removed wxapp.tc.qq.com:\n%s", pacText)
	}

	// 2. Verify non-PAC direct request returns 404.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/unknown", nil)
	ps.handleNonProxyRequest(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-PAC request status = %d, want 404", rec.Code)
	}

	// 3. Perform a live CONNECT + TLS handshake for channels.weixin.qq.com:443 and verify
	// ECDSA P-256 leaf cert, TLS 1.2+, HTTP/1.1 ALPN, and diagnostics counters.
	proxyAddr := fmt.Sprintf("127.0.0.1:%d", ps.effectiveListenPort())
	rawConn, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		t.Fatalf("dial proxy failed: %v", err)
	}
	defer rawConn.Close()

	_, err = io.WriteString(rawConn, "CONNECT channels.weixin.qq.com:443 HTTP/1.1\r\nHost: channels.weixin.qq.com:443\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(rawConn)
	connectResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read CONNECT response failed: %v", err)
	}
	if connectResp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT status = %d, want 200", connectResp.StatusCode)
	}

	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	tlsConn := tls.Client(rawConn, &tls.Config{
		ServerName: "channels.weixin.qq.com",
		RootCAs:    roots,
		NextProtos: []string{"h2", "http/1.1"},
	})
	if err := tlsConn.Handshake(); err != nil {
		t.Fatalf("TLS handshake with MITM proxy failed: %v", err)
	}
	state := tlsConn.ConnectionState()
	if state.Version < tls.VersionTLS12 {
		t.Fatalf("negotiated TLS version %#x < TLS 1.2", state.Version)
	}
	if state.NegotiatedProtocol != "http/1.1" {
		t.Fatalf("negotiated ALPN = %q, want http/1.1", state.NegotiatedProtocol)
	}
	if len(state.PeerCertificates) == 0 {
		t.Fatal("expected peer certificate")
	}
	if _, ok := state.PeerCertificates[0].PublicKey.(*ecdsa.PublicKey); !ok {
		t.Fatalf("expected ECDSA leaf public key, got %T", state.PeerCertificates[0].PublicKey)
	}
	_ = tlsConn.Close()

	// 4. Verify TLS handshake error counter increments on goproxy handshake warning.
	ps.proxy.Logger.Printf("[001] WARN: Cannot handshake client channels.weixin.qq.com:443 EOF\n")

	diag := ps.Diagnostics()
	if !diag.Running {
		t.Fatal("expected Diagnostics().Running == true")
	}
	if diag.ConnectTotal < 1 || diag.MITMDomainsSeen < 1 {
		t.Fatalf("expected ConnectTotal>=1 and MITMDomainsSeen>=1, got %+v", diag)
	}
	if diag.TLSHandshakeErrors < 1 {
		t.Fatalf("expected TLSHandshakeErrors>=1, got %+v", diag)
	}
}
