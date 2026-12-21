package proxy

import (
	"EasyDownload/internal/download/wechat"
	"EasyDownload/internal/infra/logger"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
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
	// ProxyModeGlobal configures the OS global HTTP/HTTPS system proxy.
	ProxyModeGlobal = "global"
	// ProxyModePAC configures the OS Auto-Proxy (PAC) URL served by the local proxy.
	ProxyModePAC = "pac"
	// ProxyModeManual listens locally without modifying OS system proxy settings.
	ProxyModeManual = "manual"

	maxWeChatAPIBodyBytes    = 4 << 20  // 4 MiB cap on /res-downloader/wechat POST payloads
	maxProxyInspectBodyBytes = 32 << 20 // 32 MiB cap on MITM HTML/JS inspection and decompression
)

var (
	errProxyBodyTooLarge = errors.New("proxy response body exceeds inspection limit")

	scriptOpenTagRegex  = regexp.MustCompile(`(?i)<script\b[^>]*>`)
	sriIntegrityAttrReg = regexp.MustCompile(`(?i)\s+integrity\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)`)
)

// ProxyDiagnostics exposes lightweight live health counters and effective routing
// metadata for the current proxy session.
type ProxyDiagnostics struct {
	Running             bool   `json:"running"`
	ProxyMode           string `json:"proxyMode"`
	ProxyPort           int    `json:"proxyPort"`
	EffectiveUpstream   string `json:"effectiveUpstream"`
	AutoChainedUpstream string `json:"autoChainedUpstream"`
	ConnectTotal        int64  `json:"connectTotal"`
	MITMDomainsSeen     int64  `json:"mitmDomainsSeen"`
	TLSHandshakeErrors  int64  `json:"tlsHandshakeErrors"`
	HTMLRewritten       int64  `json:"htmlRewritten"`
	JSInjected          int64  `json:"jsInjected"`
	PingsReceived       int64  `json:"pingsReceived"`
	LastPingAt          string `json:"lastPingAt"`
	LiveSkippedCount    int64  `json:"liveSkippedCount"`
}

// ProxyServer represents the MITM proxy server using goproxy.
type ProxyServer struct {
	proxy       *goproxy.ProxyHttpServer
	httpServer  *http.Server
	certManager *CertManager
	leafSigner  *leafCertSigner
	listener    net.Listener
	port        int
	running     bool
	proxyMode   string
	mu          sync.RWMutex

	// Per-instance CONNECT actions to avoid mutating goproxy package globals.
	okConnect   *goproxy.ConnectAction
	mitmConnect *goproxy.ConnectAction

	// Callback for detected videos
	onVideoDetected func(wechat.VideoInfo)

	// Upstream proxy support (explicit setting takes precedence over ephemeral auto-chained)
	upstreamProxy     string
	autoUpstreamProxy string

	// Diagnostics
	debug              atomic.Bool
	connectTotal       atomic.Int64
	mitmDomainsSeen    atomic.Int64
	tlsHandshakeErrors atomic.Int64
	htmlRewritten      atomic.Int64
	jsInjected         atomic.Int64
	pingsReceived      atomic.Int64
	liveSkippedCount   atomic.Int64
	lastPingAt         string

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

// proxyEventLogger captures goproxy warnings to track client TLS handshake errors
// and route logs through EasyDownload's logger instead of stderr.
type proxyEventLogger struct {
	ps *ProxyServer
}

func (l *proxyEventLogger) Printf(format string, v ...interface{}) {
	msg := fmt.Sprintf(format, v...)
	if strings.Contains(strings.ToLower(msg), "cannot handshake client") {
		l.ps.tlsHandshakeErrors.Add(1)
		logger.Warn("[proxy] %s", strings.TrimSpace(msg))
		return
	}
	if l.ps.debug.Load() {
		logger.Debug("[goproxy] %s", strings.TrimSpace(msg))
	}
}

// NewProxyServer creates a new proxy server instance.
func NewProxyServer(certManager *CertManager, port int) *ProxyServer {
	ps := &ProxyServer{
		certManager: certManager,
		port:        port,
		running:     false,
		proxyMode:   ProxyModeGlobal,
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

// SetVideoCallback sets the callback function for detected videos.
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

// SetProxyMode records the active proxy mode ("global", "pac", or "manual")
// reported in diagnostics.
func (ps *ProxyServer) SetProxyMode(mode string) {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	switch normalized {
	case ProxyModeGlobal, ProxyModePAC, ProxyModeManual:
	default:
		normalized = ProxyModeGlobal
	}
	ps.mu.Lock()
	ps.proxyMode = normalized
	ps.mu.Unlock()
}

// GetProxyMode returns the currently active proxy mode.
func (ps *ProxyServer) GetProxyMode() string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if ps.proxyMode == "" {
		return ProxyModeGlobal
	}
	return ps.proxyMode
}

// SetUpstreamProxy sets the user-configured upstream proxy URL for proxy chaining.
// When the proxy is already running, idle connections are closed so the change
// takes effect immediately for new upstream requests.
func (ps *ProxyServer) SetUpstreamProxy(proxyURL string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	ps.upstreamProxy = strings.TrimSpace(proxyURL)
	if ps.running && ps.proxy != nil && ps.proxy.Tr != nil {
		ps.proxy.Tr.CloseIdleConnections()
	}
}

// SetAutoUpstreamProxy sets an ephemeral auto-chained upstream proxy (such as a
// pre-existing Clash/Mihomo system proxy). Explicit upstreamProxy takes precedence,
// and autoUpstreamProxy is automatically cleared on Stop.
func (ps *ProxyServer) SetAutoUpstreamProxy(raw string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	ps.autoUpstreamProxy = strings.TrimSpace(raw)
	if ps.running && ps.proxy != nil && ps.proxy.Tr != nil {
		ps.proxy.Tr.CloseIdleConnections()
	}
}

// EffectiveUpstreamProxy returns the active upstream proxy URL, giving explicit
// user configuration precedence over auto-chained upstream detection.
func (ps *ProxyServer) EffectiveUpstreamProxy() string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.effectiveUpstreamLocked()
}

func (ps *ProxyServer) effectiveUpstreamLocked() string {
	if ps.upstreamProxy != "" {
		return ps.upstreamProxy
	}
	return ps.autoUpstreamProxy
}

// PACURL returns the localhost URL serving EasyDownload's Proxy Auto-Config script.
func (ps *ProxyServer) PACURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d/proxy.pac", ps.effectiveListenPort())
}

// IncrementLiveSkipped increments the count of skipped live streams/manifests.
func (ps *ProxyServer) IncrementLiveSkipped() {
	ps.liveSkippedCount.Add(1)
}

// RedactProxyURL returns a log- and UI-safe representation of a proxy URL with
// any embedded userinfo password redacted. Empty, schemeless, or malformed
// inputs are handled safely without ever exposing credentials.
func RedactProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		if u, err := url.Parse(trimmed); err == nil && u != nil && u.Scheme != "" {
			return u.Redacted()
		}
	} else {
		if u, err := url.Parse("http://" + trimmed); err == nil && u != nil && u.Host != "" {
			return strings.TrimPrefix(u.Redacted(), "http://")
		}
	}

	// Fallback for malformed inputs: strip everything before the last '@' in the
	// authority segment so passwords containing special characters never leak.
	schemePrefix := ""
	rest := trimmed
	if idx := strings.Index(rest, "://"); idx >= 0 {
		schemePrefix = rest[:idx+3]
		rest = rest[idx+3:]
	}
	authEnd := strings.IndexAny(rest, "/?#")
	authority := rest
	suffix := ""
	if authEnd >= 0 {
		authority = rest[:authEnd]
		suffix = rest[authEnd:]
	}
	if atIdx := strings.LastIndex(authority, "@"); atIdx >= 0 {
		return schemePrefix + "xxxxx@" + authority[atIdx+1:] + suffix
	}
	return "<invalid-proxy-url>"
}

// Diagnostics returns a snapshot of the proxy's current state and session counters.
func (ps *ProxyServer) Diagnostics() ProxyDiagnostics {
	ps.mu.RLock()
	running := ps.running
	mode := ps.proxyMode
	if mode == "" {
		mode = ProxyModeGlobal
	}
	port := ps.effectiveListenPortLocked()
	effectiveUpstream := RedactProxyURL(ps.effectiveUpstreamLocked())
	autoUpstream := RedactProxyURL(ps.autoUpstreamProxy)
	lastPingAt := ps.lastPingAt
	ps.mu.RUnlock()

	return ProxyDiagnostics{
		Running:             running,
		ProxyMode:           mode,
		ProxyPort:           port,
		EffectiveUpstream:   effectiveUpstream,
		AutoChainedUpstream: autoUpstream,
		ConnectTotal:        ps.connectTotal.Load(),
		MITMDomainsSeen:     ps.mitmDomainsSeen.Load(),
		TLSHandshakeErrors:  ps.tlsHandshakeErrors.Load(),
		HTMLRewritten:       ps.htmlRewritten.Load(),
		JSInjected:          ps.jsInjected.Load(),
		PingsReceived:       ps.pingsReceived.Load(),
		LastPingAt:          lastPingAt,
		LiveSkippedCount:    ps.liveSkippedCount.Load(),
	}
}

func (ps *ProxyServer) resetDiagnosticsLocked() {
	ps.connectTotal.Store(0)
	ps.mitmDomainsSeen.Store(0)
	ps.tlsHandshakeErrors.Store(0)
	ps.htmlRewritten.Store(0)
	ps.jsInjected.Store(0)
	ps.pingsReceived.Store(0)
	ps.liveSkippedCount.Store(0)
	ps.lastPingAt = ""
}

func (ps *ProxyServer) effectiveListenPort() int {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.effectiveListenPortLocked()
}

func (ps *ProxyServer) effectiveListenPortLocked() int {
	if ps.listener != nil {
		if tcpAddr, ok := ps.listener.Addr().(*net.TCPAddr); ok && tcpAddr.Port > 0 {
			return tcpAddr.Port
		}
	}
	return ps.port
}

// SetDebug enables/disables verbose proxy diagnostics logging and JS trace emission.
func (ps *ProxyServer) SetDebug(enabled bool) {
	ps.debug.Store(enabled)
	if ps.jsInjector != nil {
		ps.jsInjector.SetDebug(enabled)
	}
}

// setupTransport configures the outbound HTTP transport used for MITM requests.
// Video CDN domains bypass this transport completely via pass-through CONNECT tunnels.
func (ps *ProxyServer) setupTransport() {
	transport := &http.Transport{
		DisableKeepAlives: false,
		ForceAttemptHTTP2: false,
		TLSNextProto:      make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 10,
	}

	// The proxy function reads the latest effective upstream setting per request,
	// allowing runtime changes without swapping ps.proxy.Tr while requests are in flight.
	transport.Proxy = ps.upstreamProxyForRequest
	if eff := ps.effectiveUpstreamLocked(); eff != "" {
		logger.Info("Using upstream proxy: %s", RedactProxyURL(eff))
	}

	if oldTransport := ps.proxy.Tr; oldTransport != nil {
		oldTransport.CloseIdleConnections()
	}
	ps.proxy.Tr = transport
	logger.Info("Transport configured: TLS 1.2+, HTTP/2 disabled, connection pooling enabled")
}

func (ps *ProxyServer) upstreamProxyForRequest(req *http.Request) (*url.URL, error) {
	targetHost := ""
	if req != nil {
		if req.URL != nil && req.URL.Host != "" {
			targetHost = req.URL.Host
		} else {
			targetHost = req.Host
		}
	}
	return ps.resolveUpstreamProxyForTarget(targetHost)
}

func (ps *ProxyServer) resolveUpstreamProxyForTarget(targetHost string) (*url.URL, error) {
	if targetHost != "" && shouldBypassUpstreamHost(targetHost) {
		return nil, nil
	}

	ps.mu.RLock()
	proxyURL := strings.TrimSpace(ps.effectiveUpstreamLocked())
	listenPort := ps.effectiveListenPortLocked()
	ps.mu.RUnlock()

	if proxyURL == "" {
		return nil, nil
	}

	parsed, err := url.Parse(proxyURL)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Err != nil {
			logger.Error("Invalid upstream proxy URL %q: %v", RedactProxyURL(proxyURL), urlErr.Err)
		} else {
			logger.Error("Invalid upstream proxy URL %q", RedactProxyURL(proxyURL))
		}
		return nil, nil
	}
	if isSelfProxyTarget(parsed, listenPort) {
		logger.Warn("Ignoring self-referencing upstream proxy %q on port %d", RedactProxyURL(proxyURL), listenPort)
		return nil, nil
	}
	return parsed, nil
}

// shouldBypassUpstreamHost returns true for loopback, local, and RFC1918 / link-local
// private addresses so local services and LAN traffic never traverse an upstream VPN proxy.
func shouldBypassUpstreamHost(hostOrAddr string) bool {
	h := strings.TrimSpace(hostOrAddr)
	if h == "" {
		return false
	}
	if splitHost, _, err := net.SplitHostPort(h); err == nil {
		h = splitHost
	}
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() ||
			ip.IsPrivate() ||
			ip.IsLinkLocalUnicast() ||
			ip.IsLinkLocalMulticast() ||
			ip.IsUnspecified()
	}
	return false
}

// isSelfProxyTarget prevents infinite proxy recursion when an upstream proxy URL
// points back at EasyDownload's own localhost listener port.
func isSelfProxyTarget(proxyURL *url.URL, listenPort int) bool {
	if proxyURL == nil || listenPort <= 0 {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(proxyURL.Hostname()))
	if !isLoopbackHost(host) {
		return false
	}
	portText := proxyURL.Port()
	if portText == "" {
		switch strings.ToLower(proxyURL.Scheme) {
		case "http":
			portText = "80"
		case "https":
			portText = "443"
		case "socks5", "socks5h":
			portText = "1080"
		default:
			return false
		}
	}
	port, err := strconv.Atoi(portText)
	return err == nil && port == listenPort
}

// Start starts the proxy server.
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

	// Build reusable ECDSA P-256 leaf signer with bounded LRU/TTL cache.
	leafSigner, err := newLeafCertSigner(caCert, caKey, defaultLeafCacheMaxEntries, defaultLeafCacheTTL)
	if err != nil {
		return fmt.Errorf("failed to initialize leaf certificate signer: %w", err)
	}
	ps.leafSigner = leafSigner

	// Create goproxy instance
	ps.proxy = goproxy.NewProxyHttpServer()
	ps.proxy.Verbose = false
	ps.proxy.KeepAcceptEncoding = true
	ps.proxy.Logger = &proxyEventLogger{ps: ps}
	ps.proxy.NonproxyHandler = http.HandlerFunc(ps.handleNonProxyRequest)

	// Set up per-instance CONNECT actions without mutating goproxy package globals.
	tlsConfig := leafSigner.TLSConfigFunc(func() {
		ps.tlsHandshakeErrors.Add(1)
	})
	ps.okConnect = &goproxy.ConnectAction{Action: goproxy.ConnectAccept, TLSConfig: tlsConfig}
	ps.mitmConnect = &goproxy.ConnectAction{Action: goproxy.ConnectMitm, TLSConfig: tlsConfig}

	// Reset diagnostics counters and per-session JS injection tracking / token / version.
	ps.resetDiagnosticsLocked()
	ps.resetInjectionSession()
	if ps.jsInjector != nil {
		ps.jsInjector.SetDebug(ps.debug.Load())
	}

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

	logger.Info("Proxy server started on 127.0.0.1:%d", ps.effectiveListenPortLocked())
	return nil
}

// Stop stops the proxy server and clears ephemeral auto-chained upstream state.
func (ps *ProxyServer) Stop() error {
	ps.mu.Lock()
	if !ps.running {
		ps.autoUpstreamProxy = ""
		ps.mu.Unlock()
		return nil
	}

	ps.running = false
	ps.autoUpstreamProxy = ""
	srv := ps.httpServer
	listener := ps.listener
	var transport *http.Transport
	if ps.proxy != nil {
		transport = ps.proxy.Tr
	}
	ps.httpServer = nil
	ps.listener = nil
	ps.leafSigner = nil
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

// IsRunning returns whether the proxy is running.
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

// GetPort returns the proxy port.
func (ps *ProxyServer) GetPort() int {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.port
}

func (ps *ProxyServer) handleNonProxyRequest(w http.ResponseWriter, r *http.Request) {
	if r != nil && r.URL != nil && r.URL.Path == "/proxy.pac" &&
		(r.Method == http.MethodGet || r.Method == http.MethodHead) {
		pac := ps.buildPACScript()
		w.Header().Set("Content-Type", "application/x-ns-proxy-autoconfig; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Content-Length", strconv.Itoa(len(pac)))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, pac)
		}
		return
	}
	http.Error(w, "This is a proxy server. Does not respond to non-proxy requests.", http.StatusNotFound)
}

func pacUpstreamDirective(upstreamRaw string, listenPort int) string {
	trimmed := strings.TrimSpace(upstreamRaw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return ""
	}
	if isSelfProxyTarget(parsed, listenPort) {
		return ""
	}

	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	var keyword, defaultPort string
	switch scheme {
	case "http":
		keyword = "PROXY"
		defaultPort = "80"
	case "https":
		keyword = "PROXY"
		defaultPort = "443"
	case "socks5", "socks5h":
		keyword = "SOCKS5"
		defaultPort = "1080"
	default:
		return ""
	}

	host := strings.TrimSpace(parsed.Hostname())
	if host == "" || strings.ContainsAny(host, " \t\r\n;\"'\\") {
		return ""
	}
	portText := strings.TrimSpace(parsed.Port())
	if portText == "" {
		portText = defaultPort
	}
	portNum, err := strconv.Atoi(portText)
	if err != nil || portNum < 1 || portNum > 65535 {
		return ""
	}

	return fmt.Sprintf("%s %s; DIRECT", keyword, net.JoinHostPort(host, strconv.Itoa(portNum)))
}

func (ps *ProxyServer) buildPACScript() string {
	ps.mu.RLock()
	port := ps.effectiveListenPortLocked()
	upstreamRaw := strings.TrimSpace(ps.effectiveUpstreamLocked())
	ps.mu.RUnlock()

	domains := MITMDomains()
	conditions := make([]string, 0, len(domains))
	for _, domain := range domains {
		quoted := strconv.Quote(domain)
		quotedDot := strconv.Quote("." + domain)
		conditions = append(conditions, fmt.Sprintf("host === %s || dnsDomainIs(host, %s)", quoted, quotedDot))
	}

	fallback := pacUpstreamDirective(upstreamRaw, port)
	if fallback == "" {
		return fmt.Sprintf(`function FindProxyForURL(url, host) {
  host = (host || "").toLowerCase().replace(/\.$/, "");
  if (%s) {
    return "PROXY 127.0.0.1:%d";
  }
  return "DIRECT";
}
`, strings.Join(conditions, " ||\n      "), port)
	}

	return fmt.Sprintf(`function FindProxyForURL(url, host) {
  host = (host || "").toLowerCase().replace(/\.$/, "");
  if (%s) {
    return "PROXY 127.0.0.1:%d";
  }
  var bareHost = host.replace(/^\[|\]$/g, "");
  if ((bareHost.indexOf(":") === -1 && isPlainHostName(bareHost)) ||
      bareHost === "localhost" ||
      dnsDomainIs(bareHost, ".localhost") ||
      dnsDomainIs(bareHost, ".local") ||
      bareHost === "::1" ||
      bareHost === "::" ||
      bareHost === "0.0.0.0" ||
      /^(127|10)\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(bareHost) ||
      /^(192\.168|169\.254|172\.(1[6-9]|2\d|3[0-1]))\.\d{1,3}\.\d{1,3}$/.test(bareHost) ||
      /^(fe[89ab][0-9a-f]|f[cd][0-9a-f]{2}):/.test(bareHost)) {
    return "DIRECT";
  }
  return %s;
}
`, strings.Join(conditions, " ||\n      "), port, strconv.Quote(fallback))
}

// MITMDomains returns the list of domains that should have MITM enabled.
// These are page content and static JS bundle domains where we need to inject scripts.
// Video streaming domains are NOT included to ensure smooth video playback.
func MITMDomains() []string {
	return []string{
		"channels.weixin.qq.com", // WeChat video channel pages
		"res.wx.qq.com",          // WeChat static resources (JS files for injection)
		"res2.wx.qq.com",         // WeChat static resources (alternate CDN)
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

// setupHandlers configures the goproxy request and response handlers.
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
		ps.connectTotal.Add(1)
		if shouldMITMHost(host) {
			ps.mitmDomainsSeen.Add(1)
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

// setupWeChatHandlers configures WeChat-specific request and response handlers.
func (ps *ProxyServer) setupWeChatHandlers() {
	// Strip conditional cache validators and unsupported encodings (such as zstd in
	// WeChat 4.x embedded Chromium/XWeb) on MITM allowlisted HTML/JS domains so
	// responses are always inspectable and do not short-circuit with 304.
	ps.proxy.OnRequest(goproxy.ReqHostMatches(regexp.MustCompile(`^(?i)(?:.+\.)?(?:channels\.weixin\.qq\.com|res\.wx\.qq\.com|res2\.wx\.qq\.com)(?::\d+)?$`))).
		DoFunc(ps.prepareWeChatAssetRequest)

	// Handle same-origin requests to /res-downloader/wechat from channels.weixin.qq.com
	ps.proxy.OnRequest(goproxy.ReqHostMatches(regexp.MustCompile(`^(?i)(?:.+\.)?channels\.weixin\.qq\.com(?::\d+)?$`))).
		DoFunc(ps.handleWeChatAPIRequest)

	// Diagnostics: capture WeChat page error reports (contains useful JS error details)
	ps.proxy.OnRequest(goproxy.ReqHostMatches(regexp.MustCompile(`^(?i)(?:.+\.)?channels\.weixin\.qq\.com(?::\d+)?$`))).
		DoFunc(ps.handleWeChatReportRequest)

	// Handle JS responses from res.wx.qq.com and res2.wx.qq.com for injection
	ps.proxy.OnResponse(goproxy.ReqHostMatches(regexp.MustCompile(`^(?i)(?:.+\.)?(?:res\.wx\.qq\.com|res2\.wx\.qq\.com)(?::\d+)?$`))).
		DoFunc(ps.handleWeChatJSResponse)

	// Handle HTML responses from channels.weixin.qq.com for version injection and script injection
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

	if !strings.Contains(r.URL.Path, "/web/report-error") && !strings.Contains(r.URL.Path, "/web/report-perf") {
		return r, nil
	}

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
	return hostMatchesDomain(host, "channels.weixin.qq.com")
}

// handleWeChatAPIRequest handles POST requests to /res-downloader/wechat.
// Supports type=1/2 (video detection), type=download, type=ping, type=trace, and type=live_skipped.
func (ps *ProxyServer) handleWeChatAPIRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	if r == nil || r.URL == nil {
		return r, nil
	}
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

	reqType := r.URL.Query().Get("type")
	if reqType == "" {
		reqType = "1"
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

	// Heartbeat from injected scripts to confirm script execution in diagnostics.
	if reqType == "ping" {
		ps.pingsReceived.Add(1)
		nowStr := time.Now().UTC().Format(time.RFC3339)
		ps.mu.Lock()
		ps.lastPingAt = nowStr
		ps.mu.Unlock()
		if ps.debug.Load() {
			logger.Info("[proxy-debug] WECHAT_PING host=%q len=%d", r.Host, len(body))
		}
		return r, goproxy.NewResponse(r, goproxy.ContentTypeText, http.StatusOK, "OK")
	}

	// Live stream skipped notification from injected runtime.
	if reqType == "live_skipped" {
		ps.IncrementLiveSkipped()
		if ps.debug.Load() {
			logger.Info("[proxy-debug] WECHAT_LIVE_SKIPPED host=%q body=%s", r.Host, string(body))
		}
		return r, goproxy.NewResponse(r, goproxy.ContentTypeText, http.StatusOK, "OK")
	}

	// Low-frequency trace from injected scripts (emitted only when debug is enabled).
	if reqType == "trace" {
		if ps.debug.Load() {
			logger.Info("[proxy-debug] WECHAT_TRACE host=%q len=%d body=%s", r.Host, len(body), string(body))
		}
		return r, goproxy.NewResponse(r, goproxy.ContentTypeText, http.StatusOK, "OK")
	}

	// Process the request through WeChatHandler with type
	if err := ps.wechatHandler.HandleRequestWithType(body, reqType); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "live/stream") {
			ps.IncrementLiveSkipped()
		}
		logger.Debug("WeChat request processing (type=%s): %v", reqType, err)
	}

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

func isJavaScriptContentType(contentType string) bool {
	lower := strings.ToLower(contentType)
	return strings.Contains(lower, "javascript") ||
		strings.Contains(lower, "ecmascript") ||
		strings.Contains(lower, "text/plain")
}

func stripScriptIntegrityAttributes(html string) string {
	return scriptOpenTagRegex.ReplaceAllStringFunc(html, func(tag string) string {
		return sriIntegrityAttrReg.ReplaceAllString(tag, "")
	})
}

// handleWeChatJSResponse handles JS responses from res.wx.qq.com / res2.wx.qq.com for injection.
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
		logger.Info("[proxy-debug] RESP js %s status=%d enc=%q ct=%q", requestPath, resp.StatusCode, resp.Header.Get("Content-Encoding"), resp.Header.Get("Content-Type"))
	}

	// Never alter WeChat's WASM video decoder loader bundle.
	if strings.Contains(strings.ToLower(basePath), "wasm_video_decode") {
		if ps.debug.Load() {
			logger.Info("[proxy-debug] SKIP js (wasm_video_decode): %s", requestPath)
		}
		return resp
	}

	contentType := resp.Header.Get("Content-Type")
	if !isJavaScriptContentType(contentType) {
		if ps.debug.Load() {
			logger.Info("[proxy-debug] SKIP js (content-type): %s ct=%q", requestPath, contentType)
		}
		return resp
	}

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
		if ps.debug.Load() {
			logger.Info("[proxy-debug] SKIP js (decode failed enc=%q): %s", encoding, requestPath)
		}
		return resp
	}
	if !decoded && encoding != "" && encoding != "identity" {
		if ps.debug.Load() {
			logger.Info("[proxy-debug] SKIP js (cannot decode enc=%q): %s", encoding, requestPath)
		}
		return resp
	}

	jsContent := string(decodedBody)

	isTargetFile := ps.jsInjector.IsTargetJSFile(requestPath)
	lowerBasePath := strings.ToLower(basePath)
	isFinderBundle := (strings.Contains(lowerBasePath, "/finder/") || strings.Contains(lowerBasePath, "/web-finder/")) &&
		strings.HasSuffix(lowerBasePath, ".js")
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
		ps.jsInjected.Add(1)
		logger.Info("Injected capture code into WeChat JS file: %s", ctx.Req.URL.Path)
	}

	modifiedBody := []byte(modifiedJS)
	resp.Body = io.NopCloser(bytes.NewReader(modifiedBody))
	resp.ContentLength = int64(len(modifiedBody))
	resp.Header.Set("Content-Length", fmt.Sprintf("%d", len(modifiedBody)))
	setNoStoreHeaders(resp.Header)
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
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	return raw, nil
}

// decodeBodyBytes decodes gzip/br response bodies from raw bytes for inspection/modification.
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
		return raw, false, nil
	}
}

// handleWeChatHTMLResponse handles HTML responses from channels.weixin.qq.com
// to strip CSP/SRI, version JS links, and inject the download/capture runtime.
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
	if !strings.Contains(strings.ToLower(contentType), "text/html") {
		if ps.debug.Load() && ctx != nil && ctx.Req != nil {
			logger.Info("[proxy-debug] SKIP html (content-type): %s ct=%q", ctx.Req.URL.String(), contentType)
		}
		return resp
	}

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
	if !decoded && encoding != "" && encoding != "identity" {
		if ps.debug.Load() && ctx != nil && ctx.Req != nil {
			logger.Info("[proxy-debug] SKIP html (cannot decode enc=%q): %s", resp.Header.Get("Content-Encoding"), ctx.Req.URL.String())
		}
		return resp
	}

	// Strip SRI attributes from script tags, version JS links, and inject runtime.
	htmlContent := stripScriptIntegrityAttributes(string(body))
	modifiedHTML := ps.jsInjector.AddVersionToJSLinks(htmlContent)
	modifiedHTML = ps.injectDownloadButtonScript(modifiedHTML)

	modifiedBody := []byte(modifiedHTML)
	resp.Body = io.NopCloser(bytes.NewReader(modifiedBody))
	resp.ContentLength = int64(len(modifiedBody))
	resp.Header.Set("Content-Length", fmt.Sprintf("%d", len(modifiedBody)))
	resp.Header.Del("Content-Security-Policy")
	resp.Header.Del("Content-Security-Policy-Report-Only")
	setNoStoreHeaders(resp.Header)
	if decoded || encoding == "identity" {
		resp.Header.Del("Content-Encoding")
	}

	ps.htmlRewritten.Add(1)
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

// injectDownloadButtonScript injects the download button JavaScript into HTML content.
func (ps *ProxyServer) injectDownloadButtonScript(htmlContent string) string {
	downloadScript := ps.jsInjector.GetDownloadButtonScript()
	if downloadScript == "" {
		return htmlContent
	}

	scriptTag := fmt.Sprintf("<script>%s</script>", downloadScript)

	if headIdx := indexASCIIFold(htmlContent, "<head"); headIdx != -1 {
		if gtIdx := strings.IndexByte(htmlContent[headIdx:], '>'); gtIdx != -1 {
			insertAt := headIdx + gtIdx + 1
			return htmlContent[:insertAt] + scriptTag + htmlContent[insertAt:]
		}
	}

	if scriptIdx := indexASCIIFold(htmlContent, "<script"); scriptIdx != -1 {
		return htmlContent[:scriptIdx] + scriptTag + htmlContent[scriptIdx:]
	}

	if idx := lastIndexASCIIFold(htmlContent, "</body>"); idx != -1 {
		return htmlContent[:idx] + scriptTag + htmlContent[idx:]
	}
	if idx := lastIndexASCIIFold(htmlContent, "</html>"); idx != -1 {
		return htmlContent[:idx] + scriptTag + htmlContent[idx:]
	}

	return htmlContent + scriptTag
}

// dialUpstreamConnect dials pass-through CONNECT tunnels through the configured
// upstream proxy (HTTP/HTTPS CONNECT or SOCKS5/SOCKS5h), bypassing loopback/LAN
// targets and preventing self-loops, or directly when unset.
func (ps *ProxyServer) dialUpstreamConnect(req *http.Request, network, addr string) (net.Conn, error) {
	ctx := context.Background()
	if req != nil && req.Context() != nil {
		ctx = req.Context()
	}
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	target := addr
	if target == "" && req != nil {
		if req.URL != nil && req.URL.Host != "" {
			target = req.URL.Host
		} else {
			target = req.Host
		}
	}

	upstreamURL, err := ps.resolveUpstreamProxyForTarget(target)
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
		tlsConn := tls.Client(conn, &tls.Config{
			ServerName: proxyURL.Hostname(),
			MinVersion: tls.VersionTLS12,
		})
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

// GetWeChatHandler returns the WeChat handler instance.
func (ps *ProxyServer) GetWeChatHandler() *wechat.Handler {
	return ps.wechatHandler
}

// GetJSInjector returns the JS injector instance.
func (ps *ProxyServer) GetJSInjector() *JSInjector {
	return ps.jsInjector
}
