package proxy

import (
	"EasyDownload/internal/download/wechat"
	"EasyDownload/internal/infra/logger"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/elazarl/goproxy"
)

const (
	maxWeChatAPIBodyBytes    = 4 << 20  // 4 MiB cap on /res-downloader/wechat POST payloads
	maxProxyInspectBodyBytes = 32 << 20 // 32 MiB cap on MITM HTML/JS inspection and decompression
)

var errProxyBodyTooLarge = errors.New("proxy response body exceeds inspection limit")

// ProxyServer represents the MITM proxy server using goproxy
type ProxyServer struct {
	proxy       *goproxy.ProxyHttpServer
	httpServer  *http.Server
	certManager *CertManager
	listener    net.Listener
	port        int
	running     bool
	mu          sync.RWMutex

	// Per-instance CONNECT actions to avoid mutating goproxy package globals.
	okConnect   *goproxy.ConnectAction
	mitmConnect *goproxy.ConnectAction

	// Callback for detected videos
	onVideoDetected func(wechat.VideoInfo)

	// Upstream proxy support
	upstreamProxy string

	// Diagnostics
	debug atomic.Bool

	// WeChat video capture components
	jsInjector    *JSInjector
	wechatHandler *wechat.Handler

	// Track distinct non-target finder JS paths injected in the current proxy session
	// so re-fetching the same bundle does not exhaust the budget, and restarting the
	// proxy starts fresh.
	injectedJSMu    sync.Mutex
	injectedJSPaths map[string]struct{}
	sessionToken    string
}

type readCloser struct {
	io.Reader
	io.Closer
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

// NewProxyServer creates a new proxy server instance
func NewProxyServer(certManager *CertManager, port int) *ProxyServer {
	ps := &ProxyServer{
		certManager: certManager,
		port:        port,
		running:     false,
	}

	// Initialize WeChat video capture components
	ps.jsInjector = NewJSInjector()
	ps.wechatHandler = wechat.NewHandler()
	ps.injectedJSPaths = make(map[string]struct{})
	ps.resetInjectionSession()

	// Forward the boundary model to the composition root. It is converted to
	// detection.Video before entering the DetectionStore.
	ps.wechatHandler.SetVideoCallback(func(info wechat.VideoInfo) {
		if callback := ps.videoCallback(); callback != nil {
			callback(info)
		}
	})

	return ps
}

// SetVideoCallback sets the callback function for detected videos
func (ps *ProxyServer) SetVideoCallback(callback func(wechat.VideoInfo)) {
	ps.mu.Lock()
	ps.onVideoDetected = callback
	ps.mu.Unlock()
}

func (ps *ProxyServer) videoCallback() func(wechat.VideoInfo) {
	ps.mu.RLock()
	callback := ps.onVideoDetected
	ps.mu.RUnlock()
	return callback
}

// SetUpstreamProxy sets the upstream proxy URL for proxy chaining.
// When the proxy is already running, the outbound transport is rebuilt so the
// change takes effect immediately for new upstream requests.
func (ps *ProxyServer) SetUpstreamProxy(proxyURL string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	ps.upstreamProxy = strings.TrimSpace(proxyURL)
	if ps.running && ps.proxy != nil && ps.proxy.Tr != nil {
		// The transport's Proxy func reads ps.upstreamProxy for every new request;
		// close idle connections so future requests pick up the new routing promptly.
		ps.proxy.Tr.CloseIdleConnections()
	}
}

// SetDebug enables/disables verbose proxy diagnostics logging.
func (ps *ProxyServer) SetDebug(enabled bool) {
	ps.debug.Store(enabled)
}

// setupTransport configures the HTTP transport with optimized settings.
// This is always called regardless of upstream proxy configuration.
// Key optimizations:
// - Disable HTTP/2 to avoid multiplexing issues with video streaming
// - Connection pooling for better performance
// - Reasonable timeouts for stability
func (ps *ProxyServer) setupTransport() {
	transport := &http.Transport{
		DisableKeepAlives: false,
		ForceAttemptHTTP2: false, // Disable HTTP/2 to avoid video streaming issues
		TLSNextProto:      make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 10,
	}

	// The proxy function reads the latest upstream setting per request, allowing
	// runtime changes without swapping ps.proxy.Tr while requests are in flight.
	transport.Proxy = ps.upstreamProxyForRequest
	if ps.upstreamProxy != "" {
		logger.Info("Using upstream proxy: %s", ps.upstreamProxy)
	}

	if oldTransport := ps.proxy.Tr; oldTransport != nil {
		oldTransport.CloseIdleConnections()
	}
	ps.proxy.Tr = transport
	logger.Info("Transport configured: HTTP/2 disabled, connection pooling enabled")
}

func (ps *ProxyServer) upstreamProxyForRequest(req *http.Request) (*url.URL, error) {
	ps.mu.RLock()
	proxyURL := strings.TrimSpace(ps.upstreamProxy)
	ps.mu.RUnlock()
	if proxyURL == "" {
		return nil, nil
	}
	parsed, err := url.Parse(proxyURL)
	if err != nil {
		logger.Error("Invalid upstream proxy URL: %v", err)
		return nil, nil
	}
	return parsed, nil
}

// Start starts the proxy server
func (ps *ProxyServer) Start() error {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	if ps.running {
		return fmt.Errorf("proxy server is already running")
	}

	// Load CA certificate
	caCert, caKey, err := ps.certManager.LoadCACert()
	if err != nil {
		return fmt.Errorf("failed to load CA certificate: %w", err)
	}

	// Create goproxy instance
	ps.proxy = goproxy.NewProxyHttpServer()
	ps.proxy.Verbose = false
	ps.proxy.KeepAcceptEncoding = true

	// Set up CA certificate for MITM without mutating goproxy package globals.
	goproxyCa, err := tls.X509KeyPair(
		pemEncodeCert(caCert.Raw),
		pemEncodeKey(caKey),
	)
	if err != nil {
		return fmt.Errorf("failed to create TLS certificate: %w", err)
	}

	goproxyCa.Leaf = caCert
	tlsConfig := goproxy.TLSConfigFromCA(&goproxyCa)
	ps.okConnect = &goproxy.ConnectAction{Action: goproxy.ConnectAccept, TLSConfig: tlsConfig}
	ps.mitmConnect = &goproxy.ConnectAction{Action: goproxy.ConnectMitm, TLSConfig: tlsConfig}

	// Reset per-session JS injection tracking, anti-CSRF token, and cache-busting version.
	ps.resetInjectionSession()

	// Set up request/response handlers
	ps.setupHandlers()

	// Configure optimized transport (always, regardless of upstream proxy)
	ps.setupTransport()
	// Route pass-through HTTPS CONNECT tunnels through upstreamProxy when configured.
	ps.proxy.ConnectDial = nil
	ps.proxy.ConnectDialWithReq = ps.dialUpstreamConnect

	// Start listening on localhost only. This proxy is intended for the local
	// desktop app/system proxy and must not become reachable from the LAN.
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", ps.port))
	if err != nil {
		return fmt.Errorf("failed to start listener: %w", err)
	}
	srv := &http.Server{
		Handler:           ps.proxy,
		ReadHeaderTimeout: 30 * time.Second,
	}
	ps.listener = listener
	ps.httpServer = srv
	ps.running = true

	// Start serving in a goroutine using local snapshots to avoid races with Stop().
	go func(server *http.Server, ln net.Listener) {
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			logger.Error("Proxy server stopped with error: %v", err)
		}
	}(srv, listener)

	logger.Info("Proxy server started on 127.0.0.1:%d", ps.port)
	return nil
}

// Stop stops the proxy server
func (ps *ProxyServer) Stop() error {
	ps.mu.Lock()
	if !ps.running {
		ps.mu.Unlock()
		return nil
	}

	ps.running = false
	srv := ps.httpServer
	listener := ps.listener
	var transport *http.Transport
	if ps.proxy != nil {
		transport = ps.proxy.Tr
	}
	ps.httpServer = nil
	ps.listener = nil
	ps.mu.Unlock()

	if srv != nil {
		_ = srv.Close()
	} else if listener != nil {
		_ = listener.Close()
	}
	if transport != nil {
		transport.CloseIdleConnections()
	}

	logger.Info("Proxy server stopped")
	return nil
}

// IsRunning returns whether the proxy is running
func (ps *ProxyServer) IsRunning() bool {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.running
}

// SetPort updates the port used by the next Start. Changing a live listener is
// deliberately rejected; callers can persist the setting and apply it after
// Stop instead of creating a second listener or an ambiguous partial switch.
func (ps *ProxyServer) SetPort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("proxy port must be between 1 and 65535")
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.running && port != ps.port {
		return fmt.Errorf("cannot change proxy port while proxy is running")
	}
	ps.port = port
	return nil
}

// GetPort returns the proxy port
func (ps *ProxyServer) GetPort() int {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.port
}

// pemEncodeCert encodes a certificate to PEM format
func pemEncodeCert(certDER []byte) []byte {
	return []byte("-----BEGIN CERTIFICATE-----\n" +
		base64Encode(certDER) +
		"\n-----END CERTIFICATE-----\n")
}

// pemEncodeKey encodes an RSA private key to PEM format
func pemEncodeKey(key interface{}) []byte {
	switch k := key.(type) {
	case *rsa.PrivateKey:
		keyDER := x509.MarshalPKCS1PrivateKey(k)
		return []byte("-----BEGIN RSA PRIVATE KEY-----\n" +
			base64Encode(keyDER) +
			"\n-----END RSA PRIVATE KEY-----\n")
	default:
		return nil
	}
}

// base64Encode encodes bytes to base64 with line breaks
func base64Encode(data []byte) string {
	encoded := base64.StdEncoding.EncodeToString(data)
	var result strings.Builder
	for i := 0; i < len(encoded); i += 64 {
		end := i + 64
		if end > len(encoded) {
			end = len(encoded)
		}
		result.WriteString(encoded[i:end])
		if end < len(encoded) {
			result.WriteString("\n")
		}
	}
	return result.String()
}

// MITMDomains returns the list of domains that should have MITM enabled.
// These are page content domains where we need to inject scripts.
// Video streaming domains are NOT included to ensure smooth video playback.
func MITMDomains() []string {
	return []string{
		"channels.weixin.qq.com", // WeChat video channel pages
		"res.wx.qq.com",          // WeChat static resources (JS files for injection)
		"wxapp.tc.qq.com",        // Fake domain for injected JS to send data
	}
}

// PassThroughDomains returns the list of video streaming domains that should
// NOT have MITM enabled. These domains pass through directly to avoid
// performance issues with video loading.
func PassThroughDomains() []string {
	return []string{
		"finder.video.qq.com",      // WeChat video streaming
		"findermp.video.qq.com",    // WeChat video streaming (alternate)
		"szextshort.weixin.qq.com", // WeChat short video streaming
		"mpvideo.qpic.cn",          // WeChat video CDN
	}
}

// setupHandlers configures the goproxy request and response handlers
func (ps *ProxyServer) setupHandlers() {
	mitmConnect := ps.mitmConnect
	if mitmConnect == nil {
		mitmConnect = goproxy.MitmConnect
	}
	okConnect := ps.okConnect
	if okConnect == nil {
		okConnect = goproxy.OkConnect
	}

	// Use strict selective MITM: only domains listed in MITMDomains are decrypted.
	// Everything else is passed through as a direct CONNECT tunnel to avoid
	// breaking unrelated traffic and to keep the privacy boundary narrow.
	ps.proxy.OnRequest().HandleConnectFunc(func(host string, ctx *goproxy.ProxyCtx) (*goproxy.ConnectAction, string) {
		if shouldMITMHost(host) {
			if ps.debug.Load() {
				logger.Info("[proxy-debug] CONNECT MITM: %s", host)
			}
			return mitmConnect, host
		}
		if ps.debug.Load() {
			logger.Info("[proxy-debug] CONNECT pass-through (outside MITM allowlist): %s", host)
		}
		return okConnect, host
	})
	logger.Info("Configured CONNECT handling: strict MITM allowlist")

	// Set up WeChat-specific handlers
	ps.setupWeChatHandlers()
}

func shouldMITMHost(host string) bool {
	for _, domain := range MITMDomains() {
		if hostMatchesDomain(host, domain) {
			return true
		}
	}
	return false
}

func hostMatchesDomain(host, domain string) bool {
	host = strings.TrimSpace(strings.ToLower(host))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(host, ".")
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	return host == domain || strings.HasSuffix(host, "."+domain)
}

// readResponseBody reads and (if possible) decompresses the response body.
// Returns:
// - body: response bytes (decoded if supported encoding)
// - decoded: true if Content-Encoding was decoded (gzip/br) and body is now plain
func readResponseBody(resp *http.Response) (body []byte, decoded bool, err error) {
	if resp.Body == nil {
		return []byte{}, false, nil
	}

	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	switch encoding {
	case "gzip":
		gzReader, gzErr := gzip.NewReader(resp.Body)
		if gzErr != nil {
			// If gzip fails, fall back to raw (but mark as not decoded)
			body, err = io.ReadAll(resp.Body)
			return body, false, err
		}
		defer gzReader.Close()
		body, err = io.ReadAll(gzReader)
		return body, err == nil, err
	case "br":
		brReader := brotli.NewReader(resp.Body)
		body, err = io.ReadAll(brReader)
		return body, err == nil, err
	default:
		body, err = io.ReadAll(resp.Body)
		return body, false, err
	}
}

// setupWeChatHandlers configures WeChat-specific request and response handlers
func (ps *ProxyServer) setupWeChatHandlers() {
	// Video streaming domains - pass through without any modification
	videoStreamingPattern := regexp.MustCompile(`^(?i)(?:.+\.)?(?:finder\.video\.qq\.com|findermp\.video\.qq\.com|szextshort\.weixin\.qq\.com|mpvideo\.qpic\.cn)(?::\d+)?$`)
	ps.proxy.OnResponse(goproxy.ReqHostMatches(videoStreamingPattern)).
		DoFunc(func(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
			// Return response as-is without any modification
			return resp
		})

	// Strip conditional cache validators and unsupported encodings (such as zstd in
	// WeChat 4.x embedded Chromium/XWeb) on MITM allowlisted HTML/JS domains so
	// responses are always inspectable and do not short-circuit with 304.
	ps.proxy.OnRequest(goproxy.ReqHostMatches(regexp.MustCompile(`^(?i)(?:.+\.)?(?:channels\.weixin\.qq\.com|res\.wx\.qq\.com)(?::\d+)?$`))).
		DoFunc(ps.prepareWeChatAssetRequest)

	// Handle requests to /res-downloader/wechat endpoint (from injected JS)
	ps.proxy.OnRequest(goproxy.ReqHostMatches(regexp.MustCompile(`^(?i)(?:.+\.)?wxapp\.tc\.qq\.com(?::\d+)?$`))).
		DoFunc(ps.handleWeChatAPIRequest)

	// Handle same-origin requests to /res-downloader/wechat from channels.weixin.qq.com
	// (We inject a script into Channels pages and post back to the same origin.)
	ps.proxy.OnRequest(goproxy.ReqHostMatches(regexp.MustCompile(`^(?i)(?:.+\.)?channels\.weixin\.qq\.com(?::\d+)?$`))).
		DoFunc(ps.handleWeChatAPIRequest)

	// Diagnostics: capture WeChat page error reports (contains useful JS error details)
	ps.proxy.OnRequest(goproxy.ReqHostMatches(regexp.MustCompile(`^(?i)(?:.+\.)?channels\.weixin\.qq\.com(?::\d+)?$`))).
		DoFunc(ps.handleWeChatReportRequest)

	// Handle JS responses from res.wx.qq.com for injection
	ps.proxy.OnResponse(goproxy.ReqHostMatches(regexp.MustCompile(`^(?i)(?:.+\.)?res\.wx\.qq\.com(?::\d+)?$`))).
		DoFunc(ps.handleWeChatJSResponse)

	// Handle HTML responses from channels.weixin.qq.com for version injection
	ps.proxy.OnResponse(goproxy.ReqHostMatches(regexp.MustCompile(`^(?i)(?:.+\.)?channels\.weixin\.qq\.com(?::\d+)?$`))).
		DoFunc(ps.handleWeChatHTMLResponse)
}

// handleWeChatReportRequest logs request bodies for /web/report-error and /web/report-perf
// to help diagnose why the Channels page fails under MITM.
func (ps *ProxyServer) handleWeChatReportRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	if !ps.debug.Load() || r == nil || r.URL == nil {
		return r, nil
	}
	if !strings.Contains(r.URL.Path, "/web/report-") {
		return r, nil
	}

	// Only log the known endpoints to reduce noise
	if !strings.Contains(r.URL.Path, "/web/report-error") && !strings.Contains(r.URL.Path, "/web/report-perf") {
		return r, nil
	}

	// Avoid buffering huge bodies; peek at most maxLog+1 bytes and stream the rest untouched.
	const maxLog = 8 * 1024
	var peeked []byte
	truncated := false
	if r.Body != nil {
		origBody := r.Body
		b, err := io.ReadAll(io.LimitReader(origBody, maxLog+1))
		if err == nil {
			peeked = b
		}
		r.Body = readCloser{
			Reader: io.MultiReader(bytes.NewReader(peeked), origBody),
			Closer: origBody,
		}
	}

	logBody := peeked
	if len(logBody) > maxLog {
		logBody = logBody[:maxLog]
		truncated = true
	}
	logger.Info("[proxy-debug] REPORT %s %s ct=%q peekLen=%d truncated=%v body=%s",
		r.Method,
		r.URL.String(),
		r.Header.Get("Content-Type"),
		len(logBody),
		truncated,
		string(logBody),
	)

	return r, nil
}

func isAllowedWeChatAPIHost(host string) bool {
	return hostMatchesDomain(host, "channels.weixin.qq.com") || hostMatchesDomain(host, "wxapp.tc.qq.com")
}

// handleWeChatAPIRequest handles POST requests to /res-downloader/wechat
// Supports type=1/2 (video detection) and type=download (trigger download)
func (ps *ProxyServer) handleWeChatAPIRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	if r == nil || r.URL == nil {
		return r, nil
	}
	// Only handle requests to our virtual endpoint
	if r.URL.Path != "/res-downloader/wechat" && !strings.HasSuffix(r.URL.Path, "/res-downloader/wechat") {
		return r, nil
	}

	// Never intercept plain HTTP proxy requests or unallowlisted hosts.
	if strings.EqualFold(r.URL.Scheme, "http") {
		return r, nil
	}
	if !isAllowedWeChatAPIHost(r.Host) || (r.URL.Host != "" && !isAllowedWeChatAPIHost(r.URL.Host)) {
		return r, nil
	}

	// Only handle POST requests
	if r.Method != http.MethodPost {
		return r, nil
	}

	// Require per-session anti-CSRF token injected into WeChat pages so other
	// origins/local processes cannot forge detections or downloads through the proxy.
	if expectedToken := ps.getSessionToken(); expectedToken != "" {
		providedToken := strings.TrimSpace(r.Header.Get(wechatAPITokenHeader))
		if len(providedToken) != len(expectedToken) ||
			subtle.ConstantTimeCompare([]byte(providedToken), []byte(expectedToken)) != 1 {
			logger.Warn("Rejected unauthorized /res-downloader/wechat request from host=%q", r.Host)
			return r, goproxy.NewResponse(r, goproxy.ContentTypeText, http.StatusForbidden, "Forbidden")
		}
	}

	// Get request type from query parameter
	reqType := r.URL.Query().Get("type")
	if reqType == "" {
		reqType = "1" // Default to video detection
	}

	// Read bounded request body
	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(io.LimitReader(r.Body, maxWeChatAPIBodyBytes+1))
		_ = r.Body.Close()
		if err != nil {
			logger.Error("Failed to read WeChat request body: %v", err)
			return r, goproxy.NewResponse(r, goproxy.ContentTypeText, http.StatusBadRequest, "Bad Request")
		}
		if len(body) > maxWeChatAPIBodyBytes {
			return r, goproxy.NewResponse(r, goproxy.ContentTypeText, http.StatusRequestEntityTooLarge, "Payload Too Large")
		}
	}

	if ps.debug.Load() {
		// Avoid dumping huge bodies; keep first 2KB
		const maxLog = 2 * 1024
		logBody := body
		truncated := false
		if len(logBody) > maxLog {
			logBody = logBody[:maxLog]
			truncated = true
		}
		logger.Info("[proxy-debug] WECHAT_API %s %s host=%q type=%q len=%d truncated=%v body=%s",
			r.Method,
			r.URL.String(),
			r.Host,
			reqType,
			len(body),
			truncated,
			string(logBody),
		)
	}

	// Heartbeat from injected scripts to help diagnose whether script is running at all.
	if reqType == "ping" {
		if ps.debug.Load() {
			logger.Info("[proxy-debug] WECHAT_PING host=%q len=%d", r.Host, len(body))
		}
		return r, goproxy.NewResponse(r, goproxy.ContentTypeText, http.StatusOK, "OK")
	}

	// Low-frequency trace from injected scripts (throttled on client side).
	// Useful to confirm whether injected hooks are being executed and what they see.
	if reqType == "trace" {
		if ps.debug.Load() {
			logger.Info("[proxy-debug] WECHAT_TRACE host=%q len=%d body=%s", r.Host, len(body), string(body))
		}
		return r, goproxy.NewResponse(r, goproxy.ContentTypeText, http.StatusOK, "OK")
	}

	// Process the request through WeChatHandler with type
	if err := ps.wechatHandler.HandleRequestWithType(body, reqType); err != nil {
		logger.Debug("WeChat request processing (type=%s): %v", reqType, err)
	}

	// Return a success response to the injected JS
	return r, goproxy.NewResponse(r, goproxy.ContentTypeText, http.StatusOK, "OK")
}

func generateProxySessionToken() string {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err == nil {
		return hex.EncodeToString(buf)
	}
	return fmt.Sprintf("session-%d", time.Now().UnixNano())
}

func (ps *ProxyServer) getSessionToken() string {
	ps.injectedJSMu.Lock()
	defer ps.injectedJSMu.Unlock()
	return ps.sessionToken
}

// resetInjectionSession resets per-session JS injection tracking and refreshes
// the cache-busting version parameter and anti-CSRF token on each proxy Start.
func (ps *ProxyServer) resetInjectionSession() {
	token := generateProxySessionToken()
	ps.injectedJSMu.Lock()
	ps.injectedJSPaths = make(map[string]struct{})
	ps.sessionToken = token
	ps.injectedJSMu.Unlock()
	if ps.jsInjector != nil {
		ps.jsInjector.SetVersion(time.Now().Format("20060102150405"))
		ps.jsInjector.SetSessionToken(token)
	}
}

// prepareWeChatAssetRequest strips conditional cache headers and unsupported
// content encodings (e.g. zstd) for MITM'd WeChat page/script requests so fresh,
// decodable responses arrive for injection.
func (ps *ProxyServer) prepareWeChatAssetRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	if r == nil {
		return r, nil
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		r.Header.Del("If-None-Match")
		r.Header.Del("If-Modified-Since")
		if ae := r.Header.Get("Accept-Encoding"); ae != "" {
			r.Header.Set("Accept-Encoding", filterSupportedAcceptEncoding(ae))
		}
	}
	return r, nil
}

// filterSupportedAcceptEncoding keeps only encodings that decodeBodyBytes can
// decode (gzip, br) so upstream servers do not send zstd/deflate for MITM'd HTML/JS.
func filterSupportedAcceptEncoding(header string) string {
	parts := strings.Split(header, ",")
	kept := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	for _, raw := range parts {
		token := strings.ToLower(strings.TrimSpace(strings.SplitN(raw, ";", 2)[0]))
		if token != "gzip" && token != "br" {
			continue
		}
		if _, ok := seen[token]; ok {
			continue
		}
		seen[token] = struct{}{}
		kept = append(kept, token)
	}
	if len(kept) == 0 {
		return "gzip, br"
	}
	return strings.Join(kept, ", ")
}

func (ps *ProxyServer) allowNonTargetJSInjection(basePath string) bool {
	const maxDistinctWeChatJSInjections = 8
	ps.injectedJSMu.Lock()
	defer ps.injectedJSMu.Unlock()
	if ps.injectedJSPaths == nil {
		ps.injectedJSPaths = make(map[string]struct{})
	}
	if _, already := ps.injectedJSPaths[basePath]; already {
		return true
	}
	return len(ps.injectedJSPaths) < maxDistinctWeChatJSInjections
}

func (ps *ProxyServer) recordNonTargetJSInjection(basePath string) {
	ps.injectedJSMu.Lock()
	defer ps.injectedJSMu.Unlock()
	if ps.injectedJSPaths == nil {
		ps.injectedJSPaths = make(map[string]struct{})
	}
	ps.injectedJSPaths[basePath] = struct{}{}
}

func setNoStoreHeaders(h http.Header) {
	h.Del("ETag")
	h.Del("Last-Modified")
	h.Set("Cache-Control", "no-store, no-cache, must-revalidate")
	h.Set("Pragma", "no-cache")
}

// handleWeChatJSResponse handles JS responses from res.wx.qq.com for injection
// It processes two types of JS files:
// 1. Target / candidate finder bundles: Apply both injection AND import version rewriting
// 2. Other versioned JS files: Apply only version rewriting to their internal imports
func (ps *ProxyServer) handleWeChatJSResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	if resp == nil || ctx == nil || ctx.Req == nil {
		return resp
	}

	// Prevent HTTP/3 (QUIC) upgrades that would bypass the local TCP MITM proxy.
	resp.Header.Del("Alt-Svc")

	if ctx.Req.Method == http.MethodHead || resp.StatusCode != http.StatusOK {
		return resp
	}

	requestPath := ctx.Req.URL.String()
	basePath := strings.Split(requestPath, "?")[0]
	if ps.debug.Load() {
		logger.Info("[proxy-debug] RESP res.wx.qq.com %s status=%d enc=%q ct=%q", requestPath, resp.StatusCode, resp.Header.Get("Content-Encoding"), resp.Header.Get("Content-Type"))
	}

	contentType := resp.Header.Get("Content-Type")
	// Only process JavaScript files
	if !strings.Contains(contentType, "javascript") && !strings.Contains(contentType, "text/plain") {
		if ps.debug.Load() {
			logger.Info("[proxy-debug] SKIP js (content-type): %s ct=%q", requestPath, contentType)
		}
		return resp
	}

	// Read raw bytes first so we can keep pass-through responses unchanged if we decide not to inject.
	rawBody, err := readResponseBodyRaw(resp)
	if err != nil {
		if !errors.Is(err, errProxyBodyTooLarge) {
			logger.Error("Failed to read JS response body: %v", err)
		}
		return resp
	}

	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	decodedBody, decoded, derr := decodeBodyBytes(rawBody, encoding)
	if derr != nil {
		// Can't inspect/modify; keep original body/headers intact
		if ps.debug.Load() {
			logger.Info("[proxy-debug] SKIP js (decode failed enc=%q): %s", encoding, requestPath)
		}
		return resp
	}
	if !decoded && encoding != "" && encoding != "identity" {
		// Unsupported encoding (e.g. zstd); preserve original bytes unmodified.
		if ps.debug.Load() {
			logger.Info("[proxy-debug] SKIP js (cannot decode enc=%q): %s", encoding, requestPath)
		}
		return resp
	}

	jsContent := string(decodedBody)

	// Decide whether to inject capture hooks and/or rewrite dynamic import versions:
	// - Always inject into virtual_svg-icons-register (known-safe)
	// - Additionally, inject into distinct finder bundles containing target patterns
	// - For versioned finder JS files, propagate ?v= to internal imports to bypass stale cache
	isTargetFile := ps.jsInjector.IsTargetJSFile(requestPath)
	isFinderBundle := strings.Contains(requestPath, "/t/wx_fed/finder/web/web-finder/res/js/") &&
		strings.HasSuffix(basePath, ".js") &&
		strings.Contains(requestPath, "publish")
	isVersionedJS := ps.jsInjector.ShouldProcessJSForVersioning(requestPath)
	hasCandidate := strings.Contains(jsContent, "finderGetCommentDetail") || strings.Contains(jsContent, "get media")

	wantInject := isTargetFile || (isFinderBundle && hasCandidate)
	if !wantInject && !isVersionedJS {
		if ps.debug.Load() {
			logger.Info("[proxy-debug] SKIP js (pass-through): %s", requestPath)
		}
		return resp
	}

	modifiedJS := jsContent
	injected := false
	if wantInject {
		if isTargetFile || ps.allowNonTargetJSInjection(basePath) {
			candidateJS := ps.jsInjector.InjectAll(modifiedJS)
			if candidateJS != modifiedJS {
				modifiedJS = candidateJS
				injected = true
				if !isTargetFile {
					ps.recordNonTargetJSInjection(basePath)
				}
			}
		} else if ps.debug.Load() {
			logger.Info("[proxy-debug] SKIP js inject (distinct bundle budget reached): %s", requestPath)
		}
	}

	if isTargetFile || isVersionedJS || injected {
		modifiedJS = ps.jsInjector.AddVersionToJSImports(modifiedJS)
	}

	if modifiedJS == jsContent {
		if ps.debug.Load() {
			logger.Info("[proxy-debug] SKIP js (no changes): %s", requestPath)
		}
		return resp
	}

	if injected {
		logger.Info("Injected capture code into WeChat JS file: %s", ctx.Req.URL.Path)
	}

	// Create new response with modified body
	modifiedBody := []byte(modifiedJS)
	resp.Body = io.NopCloser(bytes.NewReader(modifiedBody))
	resp.ContentLength = int64(len(modifiedBody))
	resp.Header.Set("Content-Length", fmt.Sprintf("%d", len(modifiedBody)))
	setNoStoreHeaders(resp.Header)
	// We are serving plain JS bytes now; remove encoding to avoid mismatches.
	if decoded || strings.TrimSpace(resp.Header.Get("Content-Encoding")) != "" {
		resp.Header.Del("Content-Encoding")
	}
	if ps.debug.Load() {
		logger.Info("[proxy-debug] REWRITE js done: %s injected=%v decoded=%v in=%d out=%d", requestPath, injected, decoded, len(jsContent), len(modifiedBody))
	}

	return resp
}

// readResponseBodyRaw reads up to maxProxyInspectBodyBytes from resp.Body and
// restores resp.Body so pass-through responses remain intact. Responses larger
// than the cap return errProxyBodyTooLarge while preserving the full stream.
func readResponseBodyRaw(resp *http.Response) ([]byte, error) {
	if resp.Body == nil {
		return []byte{}, nil
	}
	origBody := resp.Body
	raw, err := io.ReadAll(io.LimitReader(origBody, maxProxyInspectBodyBytes+1))
	if err != nil {
		resp.Body = readCloser{
			Reader: io.MultiReader(bytes.NewReader(raw), origBody),
			Closer: origBody,
		}
		return raw, err
	}
	if len(raw) > maxProxyInspectBodyBytes {
		resp.Body = readCloser{
			Reader: io.MultiReader(bytes.NewReader(raw), origBody),
			Closer: origBody,
		}
		return nil, errProxyBodyTooLarge
	}
	_ = origBody.Close()
	// Restore the original bytes for pass-through
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	return raw, nil
}

// decodeBodyBytes decodes gzip/br response bodies from raw bytes for inspection/modification.
// Returns decoded bytes, a decoded flag (true if encoding was decoded), and error if decoding failed.
func decodeBodyBytes(raw []byte, encoding string) ([]byte, bool, error) {
	switch encoding {
	case "gzip":
		gr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, false, err
		}
		defer gr.Close()
		b, err := io.ReadAll(io.LimitReader(gr, maxProxyInspectBodyBytes+1))
		if err != nil {
			return nil, false, err
		}
		if len(b) > maxProxyInspectBodyBytes {
			return nil, false, errProxyBodyTooLarge
		}
		return b, true, nil
	case "br":
		br := brotli.NewReader(bytes.NewReader(raw))
		b, err := io.ReadAll(io.LimitReader(br, maxProxyInspectBodyBytes+1))
		if err != nil {
			return nil, false, err
		}
		if len(b) > maxProxyInspectBodyBytes {
			return nil, false, errProxyBodyTooLarge
		}
		return b, true, nil
	default:
		// no encoding
		return raw, false, nil
	}
}

// handleWeChatHTMLResponse handles HTML responses from channels.weixin.qq.com
// to add version parameters to JS links for cache busting and inject download button script
func (ps *ProxyServer) handleWeChatHTMLResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	if resp == nil {
		return resp
	}

	// Prevent HTTP/3 (QUIC) upgrades that would bypass the local TCP MITM proxy.
	resp.Header.Del("Alt-Svc")

	if resp.StatusCode != http.StatusOK || (ctx != nil && ctx.Req != nil && ctx.Req.Method == http.MethodHead) {
		return resp
	}

	contentType := resp.Header.Get("Content-Type")
	if ps.debug.Load() && ctx != nil && ctx.Req != nil {
		logger.Info("[proxy-debug] RESP channels.weixin.qq.com %s status=%d enc=%q ct=%q", ctx.Req.URL.String(), resp.StatusCode, resp.Header.Get("Content-Encoding"), contentType)
	}
	// Only process HTML responses
	if !strings.Contains(contentType, "text/html") {
		if ps.debug.Load() && ctx != nil && ctx.Req != nil {
			logger.Info("[proxy-debug] SKIP html (content-type): %s ct=%q", ctx.Req.URL.String(), contentType)
		}
		return resp
	}

	// Read raw bytes first and restore the original body. If the response uses an
	// unsupported/invalid Content-Encoding, returning resp below still preserves
	// the original body for pass-through.
	rawBody, err := readResponseBodyRaw(resp)
	if err != nil {
		if !errors.Is(err, errProxyBodyTooLarge) {
			logger.Error("Failed to read HTML response body: %v", err)
		}
		return resp
	}
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	body, decoded, err := decodeBodyBytes(rawBody, encoding)
	if err != nil {
		if ps.debug.Load() && ctx != nil && ctx.Req != nil {
			logger.Info("[proxy-debug] SKIP html (decode failed enc=%q): %s", resp.Header.Get("Content-Encoding"), ctx.Req.URL.String())
		}
		return resp
	}
	// If Content-Encoding exists (other than identity) and we didn't decode it, do NOT modify this response.
	if !decoded && encoding != "" && encoding != "identity" {
		if ps.debug.Load() && ctx != nil && ctx.Req != nil {
			logger.Info("[proxy-debug] SKIP html (cannot decode enc=%q): %s", resp.Header.Get("Content-Encoding"), ctx.Req.URL.String())
		}
		return resp
	}

	// Add version to JS links
	htmlContent := string(body)
	modifiedHTML := ps.jsInjector.AddVersionToJSLinks(htmlContent)

	// Inject download button script into HTML
	modifiedHTML = ps.injectDownloadButtonScript(modifiedHTML)

	// Create new response with modified body
	modifiedBody := []byte(modifiedHTML)
	resp.Body = io.NopCloser(bytes.NewReader(modifiedBody))
	resp.ContentLength = int64(len(modifiedBody))
	resp.Header.Set("Content-Length", fmt.Sprintf("%d", len(modifiedBody)))
	setNoStoreHeaders(resp.Header)
	// Remove encoding only if we decoded it or stripped identity
	if decoded || encoding == "identity" {
		resp.Header.Del("Content-Encoding")
	}
	if ps.debug.Load() && ctx != nil && ctx.Req != nil {
		logger.Info("[proxy-debug] REWRITE html done: %s decoded=%v out=%d", ctx.Req.URL.String(), decoded, len(modifiedBody))
	}

	return resp
}

// indexASCIIFold finds the first byte index of ASCII lowercase needle in s using
// ASCII-only case folding so byte offsets always match s even with multi-byte Unicode.
func indexASCIIFold(s, lowerNeedle string) int {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		return 0
	}
	if nLen > len(s) {
		return -1
	}
	for i := 0; i <= len(s)-nLen; i++ {
		matched := true
		for j := 0; j < nLen; j++ {
			b := s[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

// lastIndexASCIIFold finds the last byte index of ASCII lowercase needle in s.
func lastIndexASCIIFold(s, lowerNeedle string) int {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		return len(s)
	}
	if nLen > len(s) {
		return -1
	}
	for i := len(s) - nLen; i >= 0; i-- {
		matched := true
		for j := 0; j < nLen; j++ {
			b := s[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

// injectDownloadButtonScript injects the download button JavaScript into HTML content
func (ps *ProxyServer) injectDownloadButtonScript(htmlContent string) string {
	downloadScript := ps.jsInjector.GetDownloadButtonScript()
	if downloadScript == "" {
		return htmlContent
	}

	scriptTag := fmt.Sprintf("<script>%s</script>", downloadScript)

	// Prefer injecting early (inside <head>) so fetch/XHR hooks are installed
	// before the page's main bundles execute. Use ASCII-only case folding so
	// Unicode characters (e.g. Turkish İ) never shift byte offsets.
	if headIdx := indexASCIIFold(htmlContent, "<head"); headIdx != -1 {
		if gtIdx := strings.IndexByte(htmlContent[headIdx:], '>'); gtIdx != -1 {
			insertAt := headIdx + gtIdx + 1
			return htmlContent[:insertAt] + scriptTag + htmlContent[insertAt:]
		}
	}

	// Fallback: insert before the first <script ...> to be as early as possible
	if scriptIdx := indexASCIIFold(htmlContent, "<script"); scriptIdx != -1 {
		return htmlContent[:scriptIdx] + scriptTag + htmlContent[scriptIdx:]
	}

	// Last resorts: before </body> / </html> / append
	if idx := lastIndexASCIIFold(htmlContent, "</body>"); idx != -1 {
		return htmlContent[:idx] + scriptTag + htmlContent[idx:]
	}
	if idx := lastIndexASCIIFold(htmlContent, "</html>"); idx != -1 {
		return htmlContent[:idx] + scriptTag + htmlContent[idx:]
	}

	// If no closing tags found, append to end
	return htmlContent + scriptTag
}

// dialUpstreamConnect dials pass-through CONNECT tunnels through the configured
// upstream proxy (HTTP/HTTPS CONNECT or SOCKS5/SOCKS5h), or directly when unset.
func (ps *ProxyServer) dialUpstreamConnect(req *http.Request, network, addr string) (net.Conn, error) {
	ctx := context.Background()
	if req != nil && req.Context() != nil {
		ctx = req.Context()
	}
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	upstreamURL, err := ps.upstreamProxyForRequest(req)
	if err != nil {
		return nil, err
	}
	if upstreamURL == nil {
		return dialer.DialContext(ctx, network, addr)
	}

	scheme := strings.ToLower(upstreamURL.Scheme)
	switch scheme {
	case "http", "https":
		return dialViaHTTPConnectProxy(ctx, dialer, upstreamURL, network, addr)
	case "socks5", "socks5h":
		return dialViaSOCKS5Proxy(ctx, dialer, upstreamURL, network, addr)
	default:
		return dialer.DialContext(ctx, network, addr)
	}
}

func dialViaHTTPConnectProxy(ctx context.Context, dialer *net.Dialer, proxyURL *url.URL, network, targetAddr string) (net.Conn, error) {
	proxyAddr := proxyURL.Host
	if _, _, err := net.SplitHostPort(proxyAddr); err != nil {
		defaultPort := "80"
		if strings.EqualFold(proxyURL.Scheme, "https") {
			defaultPort = "443"
		}
		proxyAddr = net.JoinHostPort(proxyURL.Hostname(), defaultPort)
	}

	conn, err := dialer.DialContext(ctx, network, proxyAddr)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(proxyURL.Scheme, "https") {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: proxyURL.Hostname()})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, err
		}
		conn = tlsConn
	}

	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)

	connectReq := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: targetAddr},
		Host:   targetAddr,
		Header: make(http.Header),
	}
	if proxyURL.User != nil {
		password, _ := proxyURL.User.Password()
		cred := base64.StdEncoding.EncodeToString([]byte(proxyURL.User.Username() + ":" + password))
		connectReq.Header.Set("Proxy-Authorization", "Basic "+cred)
	}
	if err := connectReq.Write(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, connectReq)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("upstream proxy CONNECT %s failed: %s", targetAddr, resp.Status)
	}
	_ = conn.SetDeadline(time.Time{})

	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

func dialViaSOCKS5Proxy(ctx context.Context, dialer *net.Dialer, proxyURL *url.URL, network, targetAddr string) (net.Conn, error) {
	proxyAddr := proxyURL.Host
	if _, _, err := net.SplitHostPort(proxyAddr); err != nil {
		proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "1080")
	}

	targetHost, targetPortText, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil, fmt.Errorf("invalid target address %q: %w", targetAddr, err)
	}
	targetPort, err := strconv.Atoi(targetPortText)
	if err != nil || targetPort < 1 || targetPort > 65535 {
		return nil, fmt.Errorf("invalid target port %q", targetPortText)
	}

	conn, err := dialer.DialContext(ctx, network, proxyAddr)
	if err != nil {
		return nil, err
	}
	closeOnErr := true
	defer func() {
		if closeOnErr {
			_ = conn.Close()
		}
	}()

	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)

	hasAuth := proxyURL.User != nil && proxyURL.User.Username() != ""
	var greeting []byte
	if hasAuth {
		greeting = []byte{0x05, 0x02, 0x00, 0x02}
	} else {
		greeting = []byte{0x05, 0x01, 0x00}
	}
	if _, err := conn.Write(greeting); err != nil {
		return nil, err
	}

	methodReply := make([]byte, 2)
	if _, err := io.ReadFull(conn, methodReply); err != nil {
		return nil, err
	}
	if methodReply[0] != 0x05 {
		return nil, fmt.Errorf("unsupported SOCKS version: %d", methodReply[0])
	}
	switch methodReply[1] {
	case 0x00:
		// No authentication required
	case 0x02:
		if !hasAuth {
			return nil, fmt.Errorf("SOCKS5 proxy requires authentication")
		}
		username := proxyURL.User.Username()
		password, _ := proxyURL.User.Password()
		if len(username) > 255 || len(password) > 255 {
			return nil, fmt.Errorf("SOCKS5 credentials too long")
		}
		authReq := make([]byte, 0, 3+len(username)+len(password))
		authReq = append(authReq, 0x01, byte(len(username)))
		authReq = append(authReq, username...)
		authReq = append(authReq, byte(len(password)))
		authReq = append(authReq, password...)
		if _, err := conn.Write(authReq); err != nil {
			return nil, err
		}
		authReply := make([]byte, 2)
		if _, err := io.ReadFull(conn, authReply); err != nil {
			return nil, err
		}
		if authReply[1] != 0x00 {
			return nil, fmt.Errorf("SOCKS5 authentication failed")
		}
	default:
		return nil, fmt.Errorf("SOCKS5 proxy rejected authentication methods (%d)", methodReply[1])
	}

	req := make([]byte, 0, 7+len(targetHost))
	req = append(req, 0x05, 0x01, 0x00)
	if ip := net.ParseIP(targetHost); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			req = append(req, 0x01)
			req = append(req, v4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(targetHost) > 255 {
			return nil, fmt.Errorf("target hostname too long for SOCKS5")
		}
		req = append(req, 0x03, byte(len(targetHost)))
		req = append(req, targetHost...)
	}
	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], uint16(targetPort))
	req = append(req, portBuf[:]...)
	if _, err := conn.Write(req); err != nil {
		return nil, err
	}

	header := make([]byte, 4)
	if _, err := io.ReadFull(conn, header); err != nil {
		return nil, err
	}
	if header[0] != 0x05 {
		return nil, fmt.Errorf("invalid SOCKS5 connect reply version: %d", header[0])
	}
	if header[1] != 0x00 {
		return nil, fmt.Errorf("SOCKS5 connect to %s failed with status 0x%02x", targetAddr, header[1])
	}

	var addrBytes int
	switch header[3] {
	case 0x01:
		addrBytes = 4
	case 0x04:
		addrBytes = 16
	case 0x03:
		var lenByte [1]byte
		if _, err := io.ReadFull(conn, lenByte[:]); err != nil {
			return nil, err
		}
		addrBytes = int(lenByte[0])
	default:
		return nil, fmt.Errorf("unsupported SOCKS5 reply address type: %d", header[3])
	}
	discard := make([]byte, addrBytes+2)
	if _, err := io.ReadFull(conn, discard); err != nil {
		return nil, err
	}

	_ = conn.SetDeadline(time.Time{})
	closeOnErr = false
	return conn, nil
}

// GetWeChatHandler returns the WeChat handler instance
func (ps *ProxyServer) GetWeChatHandler() *wechat.Handler {
	return ps.wechatHandler
}

// GetJSInjector returns the JS injector instance
func (ps *ProxyServer) GetJSInjector() *JSInjector {
	return ps.jsInjector
}
