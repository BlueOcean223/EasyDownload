package wechat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"EasyDownload/internal/infra/credential"
	"EasyDownload/internal/infra/logger"

	"github.com/gorilla/websocket"
)

const (
	yuanbaoLoginURL       = "https://yuanbao.tencent.com/"
	defaultCDPPollPeriod  = 1200 * time.Millisecond
	defaultCDPSessionTTL  = 3 * time.Minute
	defaultCDPReadyWait   = 15 * time.Second
	defaultCDPQRWait      = 35 * time.Second
	maxCDPTargetListBytes = 1 * 1024 * 1024
)

// YuanbaoQRSession is the Wails-friendly polling snapshot for an in-app
// Chrome/Edge CDP WeChat QR login session.
type YuanbaoQRSession struct {
	SessionID string `json:"sessionId"`
	Status    string `json:"status"` // "loading", "ready", "scanned", "confirmed", "expired", "error"
	QRDataURL string `json:"qrDataUrl,omitempty"`
	Message   string `json:"message,omitempty"`
}

// DiscoverChromiumBrowser locates a locally installed Chrome, Edge, Chromium,
// or Brave executable across macOS, Windows, and PATH.
func DiscoverChromiumBrowser() (string, bool) {
	var candidates []string

	switch runtime.GOOS {
	case "darwin":
		candidates = append(candidates,
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		)
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			candidates = append(candidates,
				filepath.Join(home, "Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome"),
				filepath.Join(home, "Applications", "Microsoft Edge.app", "Contents", "MacOS", "Microsoft Edge"),
				filepath.Join(home, "Applications", "Chromium.app", "Contents", "MacOS", "Chromium"),
				filepath.Join(home, "Applications", "Brave Browser.app", "Contents", "MacOS", "Brave Browser"),
			)
		}
	case "windows":
		roots := []string{
			os.Getenv("ProgramFiles"),
			os.Getenv("ProgramFiles(x86)"),
			os.Getenv("LocalAppData"),
		}
		relPaths := []string{
			filepath.Join("Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join("Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join("Chromium", "Application", "chrome.exe"),
			filepath.Join("BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
		}
		for _, root := range roots {
			if strings.TrimSpace(root) == "" {
				continue
			}
			for _, rel := range relPaths {
				candidates = append(candidates, filepath.Join(root, rel))
			}
		}
	}

	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, true
		}
	}

	for _, name := range []string{
		"google-chrome",
		"google-chrome-stable",
		"microsoft-edge",
		"msedge",
		"chromium",
		"chromium-browser",
		"brave-browser",
		"chrome",
	} {
		if found, err := exec.LookPath(name); err == nil && found != "" {
			return found, true
		}
	}

	return "", false
}

type cdpBrowserProcess interface {
	Stop() error
}

type execBrowserProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
	once sync.Once
}

func launchLocalChromium(browserPath string, port int, userDataDir string, targetURL string) (cdpBrowserProcess, error) {
	args := []string{
		"--headless=new",
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-debugging-address=127.0.0.1",
		fmt.Sprintf("--user-data-dir=%s", userDataDir),
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--window-size=1280,900",
		targetURL,
	}
	cmd := exec.Command(browserPath, args...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动本地浏览器失败: %w", err)
	}
	proc := &execBrowserProcess{
		cmd:  cmd,
		done: make(chan struct{}),
	}
	go func() {
		_ = cmd.Wait()
		close(proc.done)
	}()
	return proc, nil
}

func (p *execBrowserProcess) Stop() error {
	if p == nil || p.cmd == nil {
		return nil
	}
	var killErr error
	p.once.Do(func() {
		if p.cmd.Process != nil {
			err := p.cmd.Process.Kill()
			if err != nil && !errors.Is(err, os.ErrProcessDone) {
				killErr = err
			}
		}
		select {
		case <-p.done:
		case <-time.After(3 * time.Second):
		}
	})
	return killErr
}

type qrLoginSessionState struct {
	mu          sync.RWMutex
	snapshot    YuanbaoQRSession
	userDataDir string
	proc        cdpBrowserProcess
	cancel      context.CancelFunc
	done        chan struct{}
	cleanupOnce sync.Once
}

func (s *qrLoginSessionState) getSnapshot() YuanbaoQRSession {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshot
}

func (s *qrLoginSessionState) update(status, qrDataURL, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshot.Status = status
	s.snapshot.QRDataURL = qrDataURL
	s.snapshot.Message = message
}

func (s *qrLoginSessionState) cleanup() {
	s.cleanupOnce.Do(func() {
		if s.proc != nil {
			_ = s.proc.Stop()
		}
		if s.userDataDir != "" {
			// Retry briefly on Windows where file locks may lag milliseconds behind process exit.
			for attempt := 0; attempt < 5; attempt++ {
				if err := os.RemoveAll(s.userDataDir); err == nil || os.IsNotExist(err) {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
	})
}

// YuanbaoQRLoginManager orchestrates headless local Chrome/Edge CDP sessions
// to capture the Tencent Yuanbao WeChat login QR code and extract hy_user /
// hy_token cookies into secure credential storage.
type YuanbaoQRLoginManager struct {
	mu       sync.Mutex
	sessions map[string]*qrLoginSessionState

	discoverBrowser func() (string, bool)
	launchBrowser   func(browserPath string, port int, userDataDir string, targetURL string) (cdpBrowserProcess, error)
	storeCookie     func(string) error
	cdpBaseURLFunc  func(port int) string
	httpClient      *http.Client

	pollInterval    time.Duration
	sessionTimeout  time.Duration
	cdpReadyTimeout time.Duration
	qrWaitTimeout   time.Duration
}

// NewYuanbaoQRLoginManager creates a new CDP QR login manager with production defaults.
func NewYuanbaoQRLoginManager() *YuanbaoQRLoginManager {
	return &YuanbaoQRLoginManager{
		sessions:        make(map[string]*qrLoginSessionState),
		discoverBrowser: DiscoverChromiumBrowser,
		launchBrowser:   launchLocalChromium,
		storeCookie:     credential.StoreYuanbaoCookie,
		cdpBaseURLFunc: func(port int) string {
			return fmt.Sprintf("http://127.0.0.1:%d", port)
		},
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				Proxy: nil, // Always talk directly to loopback CDP endpoint.
			},
		},
		pollInterval:    defaultCDPPollPeriod,
		sessionTimeout:  defaultCDPSessionTTL,
		cdpReadyTimeout: defaultCDPReadyWait,
		qrWaitTimeout:   defaultCDPQRWait,
	}
}

// Start cancels any prior active QR session, launches an isolated headless
// Chromium browser on a loopback ephemeral port, and begins QR capture +
// cookie polling asynchronously.
func (m *YuanbaoQRLoginManager) Start(ctx context.Context) (YuanbaoQRSession, error) {
	if ctx != nil && ctx.Err() != nil {
		return YuanbaoQRSession{Status: "error", Message: "登录操作已取消"}, ctx.Err()
	}

	// Always cancel prior sessions first so we never leak browser processes.
	m.Shutdown()

	browserPath, ok := m.discoverBrowser()
	if !ok {
		return YuanbaoQRSession{
			Status:  "error",
			Message: "未检测到本机 Chrome 或 Edge 浏览器，请使用手动粘贴 Cookie / cURL 登录",
		}, errors.New("未检测到可用的 Chrome/Edge 浏览器")
	}

	port, err := reserveLoopbackPort()
	if err != nil {
		return YuanbaoQRSession{Status: "error", Message: "无法分配本地调试端口"}, err
	}

	tmpDir, err := os.MkdirTemp("", "easydownload-yuanbao-cdp-*")
	if err != nil {
		return YuanbaoQRSession{Status: "error", Message: "无法创建临时浏览器目录"}, err
	}

	proc, err := m.launchBrowser(browserPath, port, tmpDir, yuanbaoLoginURL)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return YuanbaoQRSession{Status: "error", Message: err.Error()}, err
	}

	sessionID := "ybqr_" + randomHex(8)
	sessionCtx, cancel := context.WithTimeout(context.Background(), m.sessionTimeout)
	state := &qrLoginSessionState{
		snapshot: YuanbaoQRSession{
			SessionID: sessionID,
			Status:    "loading",
			Message:   "正在启动本地浏览器并加载腾讯元宝登录二维码...",
		},
		userDataDir: tmpDir,
		proc:        proc,
		cancel:      cancel,
		done:        make(chan struct{}),
	}

	m.mu.Lock()
	m.sessions[sessionID] = state
	m.mu.Unlock()

	go m.runSession(sessionCtx, state, port)
	return state.getSnapshot(), nil
}

// Poll returns the latest status snapshot for sessionID.
func (m *YuanbaoQRLoginManager) Poll(sessionID string) YuanbaoQRSession {
	m.mu.Lock()
	state, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok {
		return YuanbaoQRSession{
			SessionID: sessionID,
			Status:    "error",
			Message:   "二维码登录会话不存在或已结束",
		}
	}
	return state.getSnapshot()
}

// Cancel terminates a single active QR login session and waits for browser and
// temporary profile cleanup to complete.
func (m *YuanbaoQRLoginManager) Cancel(sessionID string) {
	m.mu.Lock()
	state, ok := m.sessions[sessionID]
	if ok {
		delete(m.sessions, sessionID)
	}
	m.mu.Unlock()
	if !ok {
		return
	}
	state.cancel()
	<-state.done
	state.cleanup()
}

// Shutdown cancels and cleans up all active QR login sessions.
func (m *YuanbaoQRLoginManager) Shutdown() {
	m.mu.Lock()
	active := make([]*qrLoginSessionState, 0, len(m.sessions))
	for id, st := range m.sessions {
		active = append(active, st)
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	for _, st := range active {
		st.cancel()
	}
	for _, st := range active {
		<-st.done
		st.cleanup()
	}
}

func (m *YuanbaoQRLoginManager) runSession(ctx context.Context, state *qrLoginSessionState, port int) {
	defer close(state.done)
	defer state.cleanup()

	wsURL, err := m.waitForCDPPageTarget(ctx, port)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			state.update("expired", "", "二维码加载超时，请重试")
		} else if ctx.Err() == nil {
			state.update("error", "", fmt.Sprintf("连接本地浏览器调试接口失败: %v", err))
		}
		return
	}

	cdp, err := dialCDPClient(ctx, wsURL)
	if err != nil {
		if ctx.Err() == nil {
			state.update("error", "", fmt.Sprintf("连接浏览器调试通道失败: %v", err))
		}
		return
	}
	defer func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		_, _ = cdp.Call(closeCtx, "Browser.close", nil)
		closeCancel()
		cdp.Close()
	}()

	// Enable required CDP domains.
	for _, method := range []string{"Page.enable", "Network.enable", "Runtime.enable"} {
		if _, err := cdp.Call(ctx, method, nil); err != nil {
			if ctx.Err() == nil {
				state.update("error", "", fmt.Sprintf("初始化浏览器调试协议失败: %v", err))
			}
			return
		}
	}

	// Phase 1: locate and capture the WeChat login QR code (or capture cookies if already logged in).
	qrDeadline := time.Now().Add(m.qrWaitTimeout)
	clickedLogin := false
	for {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state.update("expired", "", "二维码已超时，请重新获取")
			}
			return
		}

		// Check if cookies already arrived.
		if confirmed, storeErr := m.tryCaptureYuanbaoCookies(ctx, cdp); confirmed {
			if storeErr != nil {
				state.update("error", "", fmt.Sprintf("保存元宝登录凭据失败: %v", storeErr))
			} else {
				state.update("confirmed", "", "腾讯元宝登录成功")
			}
			return
		}

		qrRes, evalErr := inspectYuanbaoLoginQR(ctx, cdp, !clickedLogin)
		if evalErr == nil {
			if qrRes.Clicked {
				clickedLogin = true
			}
			if qrRes.Found {
				dataURL := strings.TrimSpace(qrRes.DataURL)
				if dataURL == "" && qrRes.Rect.Width >= 60 && qrRes.Rect.Height >= 60 {
					if shot, shotErr := captureQRClip(ctx, cdp, qrRes.Rect); shotErr == nil && shot != "" {
						dataURL = shot
					}
				}
				if dataURL != "" {
					state.update("ready", dataURL, "请使用微信扫描二维码登录腾讯元宝")
					break
				}
			}
		}

		if time.Now().After(qrDeadline) {
			state.update("expired", "", "等待登录二维码超时，请重试或改用手动粘贴 Cookie")
			return
		}

		timer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state.update("expired", "", "二维码已超时，请重新获取")
			}
			return
		}
	}

	// Phase 2: poll Network.getCookies until hy_user and hy_token appear.
	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state.update("expired", "", "二维码已超时，请重新获取")
			}
			return
		case <-ticker.C:
			confirmed, storeErr := m.tryCaptureYuanbaoCookies(ctx, cdp)
			if confirmed {
				if storeErr != nil {
					state.update("error", "", fmt.Sprintf("保存元宝登录凭据失败: %v", storeErr))
				} else {
					logger.Info("Yuanbao CDP QR login confirmed and credentials stored securely")
					state.update("confirmed", "", "腾讯元宝登录成功")
				}
				return
			}

			// Best-effort QR scanned / expired visual state updates.
			if statusCheck, err := inspectYuanbaoLoginQR(ctx, cdp, false); err == nil {
				cur := state.getSnapshot()
				if statusCheck.Expired {
					state.update("expired", "", "二维码已过期，请重新获取")
					return
				}
				if statusCheck.Scanned && cur.Status == "ready" {
					state.update("scanned", cur.QRDataURL, "已扫码，请在手机微信上确认登录")
				}
			}
		}
	}
}

func (m *YuanbaoQRLoginManager) tryCaptureYuanbaoCookies(ctx context.Context, cdp *cdpClient) (bool, error) {
	raw, err := cdp.Call(ctx, "Network.getCookies", map[string]any{
		"urls": []string{"https://yuanbao.tencent.com"},
	})
	if err != nil {
		return false, nil
	}
	var resp struct {
		Cookies []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"cookies"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return false, nil
	}

	var hyUser, hyToken, hySource string
	for _, c := range resp.Cookies {
		switch c.Name {
		case "hy_user":
			if strings.TrimSpace(c.Value) != "" {
				hyUser = strings.TrimSpace(c.Value)
			}
		case "hy_token":
			if strings.TrimSpace(c.Value) != "" {
				hyToken = strings.TrimSpace(c.Value)
			}
		case "hy_source":
			if strings.TrimSpace(c.Value) != "" {
				hySource = strings.TrimSpace(c.Value)
			}
		}
	}
	if hyUser == "" || hyToken == "" {
		return false, nil
	}
	if hySource == "" {
		hySource = "web"
	}
	rawCookie := fmt.Sprintf("hy_user=%s; hy_token=%s; hy_source=%s", hyUser, hyToken, hySource)
	return true, m.storeCookie(rawCookie)
}

type cdpTarget struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func (m *YuanbaoQRLoginManager) waitForCDPPageTarget(ctx context.Context, port int) (string, error) {
	deadline := time.Now().Add(m.cdpReadyTimeout)
	baseURL := strings.TrimRight(m.cdpBaseURLFunc(port), "/")
	endpoints := []string{baseURL + "/json", baseURL + "/json/list"}

	var lastErr error
	for {
		for _, ep := range endpoints {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
			if err != nil {
				lastErr = err
				continue
			}
			resp, err := m.httpClient.Do(req)
			if err != nil {
				lastErr = err
				continue
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxCDPTargetListBytes))
			_ = resp.Body.Close()
			if readErr != nil || resp.StatusCode != http.StatusOK {
				lastErr = fmt.Errorf("cdp /json status=%d err=%v", resp.StatusCode, readErr)
				continue
			}
			var targets []cdpTarget
			if err := json.Unmarshal(body, &targets); err != nil {
				lastErr = err
				continue
			}
			if wsURL := selectCDPPageTarget(targets); wsURL != "" {
				return wsURL, nil
			}
		}

		if time.Now().After(deadline) {
			if lastErr != nil {
				return "", lastErr
			}
			return "", errors.New("timed out waiting for CDP page target")
		}

		timer := time.NewTimer(150 * time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		}
	}
}

func selectCDPPageTarget(targets []cdpTarget) string {
	fallback := ""
	for _, t := range targets {
		if t.Type != "page" || strings.TrimSpace(t.WebSocketDebuggerURL) == "" {
			continue
		}
		if strings.Contains(strings.ToLower(t.URL), "yuanbao.tencent.com") {
			return t.WebSocketDebuggerURL
		}
		if fallback == "" {
			fallback = t.WebSocketDebuggerURL
		}
	}
	return fallback
}

type qrBoundingRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type qrInspectResult struct {
	Found   bool           `json:"found"`
	Clicked bool           `json:"clicked"`
	Scanned bool           `json:"scanned"`
	Expired bool           `json:"expired"`
	DataURL string         `json:"dataUrl"`
	Rect    qrBoundingRect `json:"rect"`
}

func inspectYuanbaoLoginQR(ctx context.Context, cdp *cdpClient, allowClick bool) (qrInspectResult, error) {
	expr := fmt.Sprintf(`(() => {
		const allowClick = %t;
		const bodyText = (document.body && document.body.innerText) || '';
		const scanned = /扫描成功|请在手机|已扫码/.test(bodyText);
		const expired = /二维码已过期|二维码已失效|刷新二维码/.test(bodyText);

		const selectors = [
			'iframe[src*="open.weixin.qq.com/connect/qrconnect"]',
			'iframe[src*="qrconnect"]',
			'img[src*="open.weixin.qq.com/connect/qrcode"]',
			'img[src*="qrconnect"]',
			'img[src*="qrcode"]',
			'img[alt*="二维码"]',
			'canvas[class*="qr"]',
			'[class*="qrcode"] canvas',
			'[class*="qr-code"] canvas',
			'[class*="login"] canvas'
		];
		for (const sel of selectors) {
			const el = document.querySelector(sel);
			if (!el) continue;
			const r = el.getBoundingClientRect();
			if (r && r.width >= 80 && r.height >= 80 && r.bottom > 0 && r.right > 0) {
				let dataUrl = '';
				if (el.tagName === 'IMG' && typeof el.src === 'string' && el.src.startsWith('data:image/')) {
					dataUrl = el.src;
				}
				return {
					found: true,
					clicked: false,
					scanned,
					expired,
					dataUrl,
					rect: { x: r.left, y: r.top, width: r.width, height: r.height }
				};
			}
		}

		let clicked = false;
		if (allowClick) {
			const btns = Array.from(document.querySelectorAll('button, a, div[role="button"], span'));
			for (const b of btns) {
				const txt = (b.innerText || '').trim();
				if (txt === '登录' || txt === '立即登录' || txt === '微信登录' || txt === '登录/注册') {
					b.click();
					clicked = true;
					break;
				}
			}
		}
		return { found: false, clicked, scanned, expired, dataUrl: '', rect: { x: 0, y: 0, width: 0, height: 0 } };
	})()`, allowClick)

	raw, err := cdp.Call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
	})
	if err != nil {
		return qrInspectResult{}, err
	}

	var evalResp struct {
		Result struct {
			Value qrInspectResult `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &evalResp); err != nil {
		return qrInspectResult{}, err
	}
	return evalResp.Result.Value, nil
}

func captureQRClip(ctx context.Context, cdp *cdpClient, rect qrBoundingRect) (string, error) {
	raw, err := cdp.Call(ctx, "Page.captureScreenshot", map[string]any{
		"format": "png",
		"clip": map[string]any{
			"x":      rect.X,
			"y":      rect.Y,
			"width":  rect.Width,
			"height": rect.Height,
			"scale":  1,
		},
	})
	if err != nil {
		return "", err
	}
	var shotResp struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &shotResp); err != nil {
		return "", err
	}
	if strings.TrimSpace(shotResp.Data) == "" {
		return "", errors.New("empty screenshot data")
	}
	return "data:image/png;base64," + strings.TrimSpace(shotResp.Data), nil
}

func reserveLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("failed to determine tcp port")
	}
	return addr.Port, nil
}

// cdpClient is a lightweight JSON-RPC client over a Chrome DevTools Protocol WebSocket.
type cdpClient struct {
	conn      *websocket.Conn
	writeMu   sync.Mutex
	nextID    atomic.Int64
	pendingMu sync.Mutex
	pending   map[int64]chan cdpResponse
	closed    chan struct{}
	closeOnce sync.Once
}

type cdpResponse struct {
	Result json.RawMessage
	Err    error
}

func dialCDPClient(ctx context.Context, wsURL string) (*cdpClient, error) {
	dialer := websocket.Dialer{
		HandshakeTimeout: 5 * time.Second,
		Proxy:            nil, // Always connect directly to 127.0.0.1 CDP.
	}
	conn, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return nil, err
	}
	c := &cdpClient{
		conn:    conn,
		pending: make(map[int64]chan cdpResponse),
		closed:  make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func (c *cdpClient) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan cdpResponse, 1)

	c.pendingMu.Lock()
	select {
	case <-c.closed:
		c.pendingMu.Unlock()
		return nil, errors.New("cdp connection closed")
	default:
		c.pending[id] = ch
	}
	c.pendingMu.Unlock()

	payload := map[string]any{
		"id":     id,
		"method": method,
	}
	if params != nil {
		payload["params"] = params
	}

	c.writeMu.Lock()
	writeErr := c.conn.WriteJSON(payload)
	c.writeMu.Unlock()
	if writeErr != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, writeErr
	}

	select {
	case resp := <-ch:
		return resp.Result, resp.Err
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, ctx.Err()
	case <-c.closed:
		return nil, errors.New("cdp connection closed")
	}
}

func (c *cdpClient) readLoop() {
	defer c.Close()
	for {
		_, msg, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var envelope struct {
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(msg, &envelope); err != nil || envelope.ID == 0 {
			// Ignore unsolicited CDP events.
			continue
		}

		c.pendingMu.Lock()
		ch, ok := c.pending[envelope.ID]
		if ok {
			delete(c.pending, envelope.ID)
		}
		c.pendingMu.Unlock()

		if !ok {
			continue
		}
		if envelope.Error != nil {
			ch <- cdpResponse{Err: fmt.Errorf("cdp error %d: %s", envelope.Error.Code, envelope.Error.Message)}
		} else {
			ch <- cdpResponse{Result: envelope.Result}
		}
	}
}

func (c *cdpClient) Close() {
	c.closeOnce.Do(func() {
		close(c.closed)
		_ = c.conn.Close()
		c.pendingMu.Lock()
		for id, ch := range c.pending {
			ch <- cdpResponse{Err: errors.New("cdp connection closed")}
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
	})
}
