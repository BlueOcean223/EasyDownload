package wechat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"EasyDownload/internal/infra/credential"
	"EasyDownload/internal/infra/logger"

	"github.com/gorilla/websocket"
)

const (
	yuanbaoLoginURL         = "https://yuanbao.tencent.com/"
	defaultCDPPollPeriod    = 1200 * time.Millisecond
	defaultCDPSyncPoll      = 250 * time.Millisecond
	defaultCDPSessionTTL    = 3 * time.Minute
	defaultCDPQRTTL         = 180 * time.Second
	defaultCDPReadyWait     = 15 * time.Second
	defaultCDPQRWait        = 35 * time.Second
	defaultCDPWriteTimeout  = 2 * time.Second
	defaultCDPClickThrottle = 2 * time.Second
	staleCDPProfilePrefix   = "easydownload-yuanbao-cdp-"
	staleCDPProfileMaxAge   = 30 * time.Minute
	maxCDPTargetListBytes   = 1 * 1024 * 1024
	maxCDPQRImageBytes      = 2 * 1024 * 1024
)

var (
	wxErrCodePattern         = regexp.MustCompile(`wx_errcode\s*=\s*(\d+)`)
	qrConnectCodePathPattern = regexp.MustCompile(`(?:https?://open\.weixin\.qq\.com)?(/connect/qrcode/[A-Za-z0-9_-]+)`)
	pngMagicHeader           = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
)

// YuanbaoQRSession is the Wails-friendly polling snapshot for an in-app
// Chrome/Edge CDP WeChat QR login session.
type YuanbaoQRSession struct {
	SessionID string `json:"sessionId"`
	Status    string `json:"status"`          // "loading", "ready", "scanned", "confirmed", "expired", "error"
	Stage     string `json:"stage,omitempty"` // "launching"|"loading_page"|"fetching_qr"|"ready"|"scanned"|"syncing"|"confirmed"|"expired"|"error"
	QRDataURL string `json:"qrDataUrl,omitempty"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
	Message   string `json:"message,omitempty"`
}

// DiscoverChromiumBrowser locates a locally installed Chrome, Edge, Chromium,
// or Brave executable across CHROME_BIN, macOS, Windows, and PATH.
func DiscoverChromiumBrowser() (string, bool) {
	if envBin := strings.TrimSpace(os.Getenv("CHROME_BIN")); envBin != "" {
		if info, err := os.Stat(envBin); err == nil && !info.IsDir() {
			return envBin, true
		}
		if found, err := exec.LookPath(envBin); err == nil && found != "" {
			return found, true
		}
	}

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

// CleanupStaleCDPProfiles removes leftover easydownload-yuanbao-cdp-* temp
// profile directories in os.TempDir() that are older than 30 minutes.
func CleanupStaleCDPProfiles() {
	cleanupStaleCDPProfilesInDir(os.TempDir(), staleCDPProfileMaxAge, time.Now())
}

func cleanupStaleCDPProfilesInDir(baseDir string, maxAge time.Duration, now time.Time) {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return
	}
	cutoff := now.Add(-maxAge)
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), staleCDPProfilePrefix) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(filepath.Join(baseDir, entry.Name()))
		}
	}
}

type cdpBrowserProcess interface {
	Stop() error
}

type execBrowserProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
	once sync.Once
}

func buildChromiumArgs(port int, userDataDir string, targetURL string) []string {
	return []string{
		"--headless=new",
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-debugging-address=127.0.0.1",
		fmt.Sprintf("--user-data-dir=%s", userDataDir),
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--use-mock-keychain",
		"--password-store=basic",
		"--no-proxy-server",
		"--disable-gpu",
		"--disable-dev-shm-usage",
		"--disable-background-networking",
		"--disable-sync",
		"--metrics-recording-only",
		"--mute-audio",
		"--disable-blink-features=AutomationControlled",
		"--lang=zh-CN",
		"--window-size=1280,900",
		targetURL,
	}
}

func launchLocalChromium(browserPath string, port int, userDataDir string, targetURL string) (cdpBrowserProcess, error) {
	args := buildChromiumArgs(port, userDataDir, targetURL)
	cmd := exec.Command(browserPath, args...)
	configureBrowserCmd(cmd)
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
		killErr = terminateBrowserProcessTree(p.cmd, p.done)
	})
	return killErr
}

type qrLoginSessionState struct {
	mu              sync.RWMutex
	snapshot        YuanbaoQRSession
	userDataDir     string
	proc            cdpBrowserProcess
	cdp             *cdpClient
	cancel          context.CancelFunc
	done            chan struct{}
	stopBrowserOnce sync.Once
	removeDirOnce   sync.Once
}

func (s *qrLoginSessionState) getSnapshot() YuanbaoQRSession {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshot
}

func (s *qrLoginSessionState) setCDP(cdp *cdpClient) {
	s.mu.Lock()
	s.cdp = cdp
	s.mu.Unlock()
}

func (s *qrLoginSessionState) closeCDP() {
	s.mu.RLock()
	cdp := s.cdp
	s.mu.RUnlock()
	if cdp != nil {
		cdp.Close()
	}
}

func (s *qrLoginSessionState) setLoadingStage(stage, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snapshot.Status != "loading" {
		return
	}
	s.snapshot.Stage = stage
	s.snapshot.Message = message
}

func (s *qrLoginSessionState) setQRReady(qrDataURL string, expiresAt int64, onlyIfLoading bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snapshot.Status == "confirmed" || s.snapshot.Status == "error" || s.snapshot.Stage == "syncing" {
		return false
	}
	if onlyIfLoading && s.snapshot.Status != "loading" {
		return false
	}
	s.snapshot.Status = "ready"
	s.snapshot.Stage = "ready"
	s.snapshot.QRDataURL = qrDataURL
	s.snapshot.ExpiresAt = expiresAt
	s.snapshot.Message = "请使用微信扫描二维码登录腾讯元宝"
	return true
}

func (s *qrLoginSessionState) setScanned(stage, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snapshot.Status == "confirmed" || s.snapshot.Status == "error" {
		return
	}
	if s.snapshot.Stage == "syncing" && stage == "scanned" {
		return
	}
	s.snapshot.Status = "scanned"
	s.snapshot.Stage = stage
	s.snapshot.Message = message
}

func (s *qrLoginSessionState) setTerminal(status, stage, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snapshot.Status == "confirmed" && status != "confirmed" {
		return
	}
	s.snapshot.Status = status
	s.snapshot.Stage = stage
	s.snapshot.QRDataURL = ""
	s.snapshot.ExpiresAt = 0
	s.snapshot.Message = message
}

func (s *qrLoginSessionState) stopBrowser() {
	s.stopBrowserOnce.Do(func() {
		if s.proc != nil {
			_ = s.proc.Stop()
		}
	})
}

func (s *qrLoginSessionState) removeUserDataDir() {
	s.removeDirOnce.Do(func() {
		if s.userDataDir == "" {
			return
		}
		// Retry briefly on Windows where file locks may lag milliseconds behind process exit.
		for attempt := 0; attempt < 5; attempt++ {
			if err := os.RemoveAll(s.userDataDir); err == nil || os.IsNotExist(err) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
}

// terminate tears down a session in deadlock-free order:
// cancel context -> close CDP WebSocket -> kill browser process tree FIRST ->
// wait for runSession goroutine exit -> remove temporary userDataDir.
func (s *qrLoginSessionState) terminate() {
	if s.cancel != nil {
		s.cancel()
	}
	s.closeCDP()
	s.stopBrowser()
	if s.done != nil {
		<-s.done
	}
	s.removeUserDataDir()
}

// YuanbaoQRLoginManager orchestrates headless local Chrome/Edge CDP sessions
// to capture the Tencent Yuanbao WeChat login QR code and extract hy_user /
// hy_token cookies into secure credential storage.
type YuanbaoQRLoginManager struct {
	// lifecycleMu serializes Start, Cancel, and Shutdown so concurrent Start +
	// Shutdown can never leak a Chrome process.
	lifecycleMu sync.Mutex

	mu       sync.Mutex
	sessions map[string]*qrLoginSessionState

	discoverBrowser func() (string, bool)
	launchBrowser   func(browserPath string, port int, userDataDir string, targetURL string) (cdpBrowserProcess, error)
	storeCookie     func(string) error
	cdpBaseURLFunc  func(port int) string
	fetchBackupQR   func(ctx context.Context, qrURL string) ([]byte, string, error)
	httpClient      *http.Client
	now             func() time.Time

	pollInterval    time.Duration
	sessionTimeout  time.Duration
	cdpReadyTimeout time.Duration
	qrWaitTimeout   time.Duration
}

// NewYuanbaoQRLoginManager creates a new CDP QR login manager with production defaults.
func NewYuanbaoQRLoginManager() *YuanbaoQRLoginManager {
	m := &YuanbaoQRLoginManager{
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
		now:             time.Now,
		pollInterval:    defaultCDPPollPeriod,
		sessionTimeout:  defaultCDPSessionTTL,
		cdpReadyTimeout: defaultCDPReadyWait,
		qrWaitTimeout:   defaultCDPQRWait,
	}
	m.fetchBackupQR = m.defaultFetchBackupQR
	return m
}

// Start cancels any prior active QR session, cleans stale profiles, launches an
// isolated headless Chromium browser on a loopback ephemeral port, and begins
// QR capture + cookie polling asynchronously.
func (m *YuanbaoQRLoginManager) Start(ctx context.Context) (YuanbaoQRSession, error) {
	if ctx != nil && ctx.Err() != nil {
		return YuanbaoQRSession{Status: "error", Stage: "error", Message: "登录操作已取消"}, ctx.Err()
	}

	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()

	if ctx != nil && ctx.Err() != nil {
		return YuanbaoQRSession{Status: "error", Stage: "error", Message: "登录操作已取消"}, ctx.Err()
	}

	// Always cancel prior sessions first so we never leak browser processes.
	m.shutdownLocked()

	// Best-effort cleanup of orphaned temp profiles from prior crashed sessions.
	CleanupStaleCDPProfiles()

	browserPath, ok := m.discoverBrowser()
	if !ok {
		return YuanbaoQRSession{
			Status:  "error",
			Stage:   "error",
			Message: "未检测到本机 Chrome 或 Edge 浏览器，请使用手动粘贴 Cookie / cURL 登录",
		}, errors.New("未检测到可用的 Chrome/Edge 浏览器")
	}

	port, err := reserveLoopbackPort()
	if err != nil {
		return YuanbaoQRSession{Status: "error", Stage: "error", Message: "无法分配本地调试端口"}, err
	}

	tmpDir, err := os.MkdirTemp("", staleCDPProfilePrefix+"*")
	if err != nil {
		return YuanbaoQRSession{Status: "error", Stage: "error", Message: "无法创建临时浏览器目录"}, err
	}

	proc, err := m.launchBrowser(browserPath, port, tmpDir, yuanbaoLoginURL)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return YuanbaoQRSession{Status: "error", Stage: "error", Message: err.Error()}, err
	}

	sessionID := "ybqr_" + randomHex(8)
	sessionCtx, cancel := context.WithTimeout(context.Background(), m.sessionTimeout)
	state := &qrLoginSessionState{
		snapshot: YuanbaoQRSession{
			SessionID: sessionID,
			Status:    "loading",
			Stage:     "launching",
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
			Stage:     "error",
			Message:   "二维码登录会话不存在或已结束",
		}
	}
	return state.getSnapshot()
}

// Cancel terminates a single active QR login session and waits for browser and
// temporary profile cleanup to complete.
func (m *YuanbaoQRLoginManager) Cancel(sessionID string) {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()

	m.mu.Lock()
	state, ok := m.sessions[sessionID]
	if ok {
		delete(m.sessions, sessionID)
	}
	m.mu.Unlock()
	if !ok {
		return
	}
	state.terminate()
}

// Shutdown cancels and cleans up all active QR login sessions.
func (m *YuanbaoQRLoginManager) Shutdown() {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	m.shutdownLocked()
}

func (m *YuanbaoQRLoginManager) shutdownLocked() {
	m.mu.Lock()
	active := make([]*qrLoginSessionState, 0, len(m.sessions))
	for id, st := range m.sessions {
		active = append(active, st)
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	for _, st := range active {
		if st.cancel != nil {
			st.cancel()
		}
		st.closeCDP()
	}
	for _, st := range active {
		st.stopBrowser()
	}
	for _, st := range active {
		if st.done != nil {
			<-st.done
		}
		st.removeUserDataDir()
	}
}

func (m *YuanbaoQRLoginManager) runSession(ctx context.Context, state *qrLoginSessionState, port int) {
	defer func() {
		state.closeCDP()
		state.stopBrowser()
		state.removeUserDataDir()
		close(state.done)
	}()

	wsURL, err := m.waitForCDPPageTarget(ctx, port)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			state.setTerminal("expired", "expired", "二维码加载超时，请重试")
		} else if ctx.Err() == nil {
			state.setTerminal("error", "error", fmt.Sprintf("连接本地浏览器调试接口失败: %v", err))
		}
		return
	}

	cdp, err := dialCDPClient(ctx, wsURL)
	if err != nil {
		if ctx.Err() == nil {
			state.setTerminal("error", "error", fmt.Sprintf("连接浏览器调试通道失败: %v", err))
		}
		return
	}
	state.setCDP(cdp)
	defer func() {
		// Only attempt graceful Browser.close when exiting normally (not cancelled).
		if ctx.Err() == nil {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
			_, _ = cdp.Call(closeCtx, "Browser.close", nil)
			closeCancel()
		}
		cdp.Close()
	}()

	qrReadyCh := make(chan struct{}, 1)
	syncNowCh := make(chan struct{}, 1)
	expiredCh := make(chan struct{}, 1)
	backupQRCh := make(chan string, 2)

	notify := func(ch chan struct{}) {
		select {
		case ch <- struct{}{}:
		default:
		}
	}

	// Register Fetch.requestPaused handler BEFORE enabling Fetch domain.
	cdp.OnEvent("Fetch.requestPaused", func(_ string, params json.RawMessage) {
		m.handleFetchRequestPaused(ctx, cdp, state, params, qrReadyCh, syncNowCh, expiredCh, backupQRCh)
	})

	// Enable required CDP domains.
	for _, method := range []string{"Page.enable", "Network.enable", "Runtime.enable"} {
		if _, err := cdp.Call(ctx, method, nil); err != nil {
			if ctx.Err() == nil {
				state.setTerminal("error", "error", fmt.Sprintf("初始化浏览器调试协议失败: %v", err))
			}
			return
		}
	}

	// Best-effort Fetch interception for direct WeChat QR PNG & real-time long-poll scan events.
	if _, err := cdp.Call(ctx, "Fetch.enable", map[string]any{
		"patterns": []map[string]any{
			{"urlPattern": "*open.weixin.qq.com/connect/qrconnect*", "requestStage": "Response"},
			{"urlPattern": "*open.weixin.qq.com/connect/qrcode/*", "requestStage": "Response"},
			{"urlPattern": "*long.open.weixin.qq.com/connect/l/qrconnect*", "requestStage": "Response"},
			{"urlPattern": "*lp.open.weixin.qq.com/connect/l/qrconnect*", "requestStage": "Response"},
		},
	}); err != nil {
		logger.Debug("Yuanbao CDP Fetch.enable unavailable, falling back to screenshot/cookie polling: %v", err)
	}

	state.setLoadingStage("loading_page", "正在加载腾讯元宝登录页面...")

	// Phase 1: locate and capture the WeChat login QR code (or capture cookies if already logged in).
	qrDeadline := time.Now().Add(m.qrWaitTimeout)
	var lastClickAt time.Time
	var pendingBackupQRURL string
	var pendingBackupAt time.Time
	for {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state.setTerminal("expired", "expired", "二维码已超时，请重新获取")
			}
			return
		}

		// If Fetch interception already delivered the crisp QR or transitioned state, advance immediately.
		curSnap := state.getSnapshot()
		if curSnap.Status == "ready" || curSnap.Status == "scanned" {
			break
		}
		if curSnap.Status == "expired" || curSnap.Status == "error" || curSnap.Status == "confirmed" {
			return
		}

		// Check if cookies already arrived.
		if confirmed, storeErr := m.tryCaptureYuanbaoCookies(ctx, cdp); confirmed {
			if storeErr != nil {
				state.setTerminal("error", "error", fmt.Sprintf("保存元宝登录凭据失败: %v", storeErr))
			} else {
				state.setTerminal("confirmed", "confirmed", "腾讯元宝登录成功")
			}
			return
		}

		// Check if backup QR URL was extracted from qrconnect HTML and /connect/qrcode/ hasn't fired yet.
		select {
		case backupURL := <-backupQRCh:
			if backupURL != "" {
				pendingBackupQRURL = backupURL
				pendingBackupAt = time.Now().Add(200 * time.Millisecond)
			}
		default:
		}
		if pendingBackupQRURL != "" && !time.Now().Before(pendingBackupAt) && state.getSnapshot().Status == "loading" && m.fetchBackupQR != nil {
			if imgBytes, mimeType, fetchErr := m.fetchBackupQR(ctx, pendingBackupQRURL); fetchErr == nil && len(imgBytes) > 0 && !isBlankOrSolidPNG(imgBytes) {
				if dataURL := buildQRDataURL(imgBytes, mimeType); dataURL != "" {
					if state.setQRReady(dataURL, m.now().Add(defaultCDPQRTTL).Unix(), true) {
						pendingBackupQRURL = ""
						break
					}
				}
			}
			pendingBackupQRURL = ""
		}

		allowClick := lastClickAt.IsZero() || time.Since(lastClickAt) >= defaultCDPClickThrottle
		qrRes, evalErr := inspectYuanbaoLoginQR(ctx, cdp, allowClick)
		if evalErr == nil {
			if qrRes.Clicked {
				lastClickAt = time.Now()
				state.setLoadingStage("fetching_qr", "正在打开微信扫码登录二维码...")
			}
			// Re-check whether Fetch interception delivered a crisp QR while Runtime.evaluate ran.
			if snap := state.getSnapshot(); snap.Status == "ready" || snap.Status == "scanned" {
				break
			}
			if qrRes.Found {
				state.setLoadingStage("fetching_qr", "正在获取微信登录二维码...")
				dataURL := strings.TrimSpace(qrRes.DataURL)
				if dataURL == "" && qrRes.Rect.Width >= 60 && qrRes.Rect.Height >= 60 {
					if shot, shotErr := captureQRClip(ctx, cdp, qrRes.Rect); shotErr == nil && shot != "" {
						dataURL = shot
					}
				}
				if dataURL != "" {
					if state.setQRReady(dataURL, m.now().Add(defaultCDPQRTTL).Unix(), true) {
						break
					}
					if snap := state.getSnapshot(); snap.Status == "ready" || snap.Status == "scanned" {
						break
					}
				}
			}
		}

		if time.Now().After(qrDeadline) {
			state.setTerminal("expired", "expired", "等待登录二维码超时，请重试或改用手动粘贴 Cookie")
			return
		}

		timer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-qrReadyCh:
			timer.Stop()
		case <-syncNowCh:
			timer.Stop()
			notify(syncNowCh)
			goto phase2
		case <-expiredCh:
			timer.Stop()
			return
		case backupURL := <-backupQRCh:
			timer.Stop()
			if backupURL != "" {
				pendingBackupQRURL = backupURL
				pendingBackupAt = time.Now().Add(200 * time.Millisecond)
			}
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state.setTerminal("expired", "expired", "二维码已超时，请重新获取")
			}
			return
		}
	}

phase2:
	// Phase 2: poll cookies until hy_user and hy_token appear, reacting immediately to
	// wx_errcode=405 (syncNowCh) and wx_errcode=402/403 (expiredCh).
	pollPeriod := m.pollInterval
	if pollPeriod <= 0 {
		pollPeriod = defaultCDPPollPeriod
	}
	syncPollPeriod := defaultCDPSyncPoll
	if pollPeriod < syncPollPeriod {
		syncPollPeriod = pollPeriod
	}

	ticker := time.NewTicker(pollPeriod)
	defer ticker.Stop()
	syncMode := false

	checkCookies := func() bool {
		confirmed, storeErr := m.tryCaptureYuanbaoCookies(ctx, cdp)
		if !confirmed {
			return false
		}
		if storeErr != nil {
			state.setTerminal("error", "error", fmt.Sprintf("保存元宝登录凭据失败: %v", storeErr))
		} else {
			state.setTerminal("confirmed", "confirmed", "腾讯元宝登录成功")
		}
		return true
	}

	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state.setTerminal("expired", "expired", "二维码已超时，请重新获取")
			}
			return
		case <-expiredCh:
			return
		case <-syncNowCh:
			if !syncMode {
				syncMode = true
				ticker.Reset(syncPollPeriod)
			}
			if checkCookies() {
				return
			}
		case <-ticker.C:
			if checkCookies() {
				return
			}

			// Best-effort DOM scanned / expired visual state fallback when top frame reflects status.
			if statusCheck, err := inspectYuanbaoLoginQR(ctx, cdp, false); err == nil {
				cur := state.getSnapshot()
				if statusCheck.Expired && cur.Stage != "syncing" {
					state.setTerminal("expired", "expired", "二维码已过期，请重新获取")
					return
				}
				if statusCheck.Scanned && cur.Status == "ready" {
					state.setScanned("scanned", "已扫码，请在手机微信上确认登录")
				}
			}
		}
	}
}

type cdpFetchRequestPaused struct {
	RequestID string `json:"requestId"`
	Request   struct {
		URL string `json:"url"`
	} `json:"request"`
	ResponseStatusCode int `json:"responseStatusCode"`
	ResponseHeaders    []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"responseHeaders"`
}

func (m *YuanbaoQRLoginManager) handleFetchRequestPaused(
	ctx context.Context,
	cdp *cdpClient,
	state *qrLoginSessionState,
	params json.RawMessage,
	qrReadyCh chan<- struct{},
	syncNowCh chan<- struct{},
	expiredCh chan<- struct{},
	backupQRCh chan<- string,
) {
	var ev cdpFetchRequestPaused
	if err := json.Unmarshal(params, &ev); err != nil || strings.TrimSpace(ev.RequestID) == "" {
		return
	}

	// ALWAYS continue the paused request/response so Chrome never stalls.
	defer func() {
		contCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if ev.ResponseStatusCode > 0 {
			if _, err := cdp.Call(contCtx, "Fetch.continueResponse", map[string]any{
				"requestId": ev.RequestID,
			}); err != nil {
				_, _ = cdp.Call(contCtx, "Fetch.continueRequest", map[string]any{
					"requestId": ev.RequestID,
				})
			}
		} else {
			_, _ = cdp.Call(contCtx, "Fetch.continueRequest", map[string]any{
				"requestId": ev.RequestID,
			})
		}
	}()

	reqURL := strings.TrimSpace(ev.Request.URL)
	lowerURL := strings.ToLower(reqURL)
	if lowerURL == "" {
		return
	}

	bodyCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	switch {
	case strings.Contains(lowerURL, "long.open.weixin.qq.com/connect/l/qrconnect") ||
		strings.Contains(lowerURL, "lp.open.weixin.qq.com/connect/l/qrconnect"):
		bodyBytes, err := getFetchResponseBodyBytes(bodyCtx, cdp, ev.RequestID)
		if err != nil || len(bodyBytes) == 0 {
			return
		}
		code, ok := parseWeChatQRErrCode(string(bodyBytes))
		if !ok {
			return
		}
		switch code {
		case 404:
			state.setScanned("scanned", "已扫码，请在手机微信上确认登录")
		case 405:
			state.setScanned("syncing", "手机已确认，正在同步腾讯元宝登录态...")
			select {
			case syncNowCh <- struct{}{}:
			default:
			}
		case 402, 403:
			state.setTerminal("expired", "expired", "二维码已过期或已取消，请点击刷新重新获取")
			select {
			case expiredCh <- struct{}{}:
			default:
			}
		}

	case strings.Contains(lowerURL, "open.weixin.qq.com/connect/qrcode/"):
		bodyBytes, err := getFetchResponseBodyBytes(bodyCtx, cdp, ev.RequestID)
		if err != nil || len(bodyBytes) == 0 {
			return
		}
		mimeType := headerContentType(ev.ResponseHeaders)
		if isBlankOrSolidPNG(bodyBytes) {
			return
		}
		dataURL := buildQRDataURL(bodyBytes, mimeType)
		if dataURL == "" {
			return
		}
		if state.setQRReady(dataURL, m.now().Add(defaultCDPQRTTL).Unix(), false) {
			select {
			case qrReadyCh <- struct{}{}:
			default:
			}
		}

	case strings.Contains(lowerURL, "open.weixin.qq.com/connect/qrconnect"):
		bodyBytes, err := getFetchResponseBodyBytes(bodyCtx, cdp, ev.RequestID)
		if err != nil || len(bodyBytes) == 0 {
			return
		}
		if qrPath := extractWeChatQRCodePath(string(bodyBytes)); qrPath != "" {
			backupURL := "https://open.weixin.qq.com" + qrPath
			select {
			case backupQRCh <- backupURL:
			default:
			}
		}
	}
}

func getFetchResponseBodyBytes(ctx context.Context, cdp *cdpClient, requestID string) ([]byte, error) {
	raw, err := cdp.Call(ctx, "Fetch.getResponseBody", map[string]any{
		"requestId": requestID,
	})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Body          string `json:"body"`
		Base64Encoded bool   `json:"base64Encoded"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	if resp.Base64Encoded {
		return base64.StdEncoding.DecodeString(strings.TrimSpace(resp.Body))
	}
	return []byte(resp.Body), nil
}

func parseWeChatQRErrCode(body string) (int, bool) {
	m := wxErrCodePattern.FindStringSubmatch(body)
	if len(m) < 2 {
		return 0, false
	}
	code, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return code, true
}

func extractWeChatQRCodePath(htmlBody string) string {
	m := qrConnectCodePathPattern.FindStringSubmatch(htmlBody)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(m[1])
}

func headerContentType(headers []struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}) string {
	for _, h := range headers {
		if strings.EqualFold(strings.TrimSpace(h.Name), "content-type") {
			return strings.TrimSpace(h.Value)
		}
	}
	return ""
}

func buildQRDataURL(imgBytes []byte, headerMime string) string {
	if len(imgBytes) == 0 {
		return ""
	}
	mimeType := normalizeQRImageMime(headerMime)
	if mimeType == "" {
		mimeType = normalizeQRImageMime(http.DetectContentType(imgBytes))
	}
	if mimeType == "" {
		return ""
	}
	return fmt.Sprintf("data:%s;base64,%s", mimeType, base64.StdEncoding.EncodeToString(imgBytes))
}

func normalizeQRImageMime(raw string) string {
	ct := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	switch ct {
	case "image/png", "image/jpeg", "image/jpg", "image/webp", "image/gif":
		if ct == "image/jpg" {
			return "image/jpeg"
		}
		return ct
	default:
		return ""
	}
}

func (m *YuanbaoQRLoginManager) defaultFetchBackupQR(ctx context.Context, qrURL string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, qrURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", yuanbaoUserAgent)
	req.Header.Set("Referer", "https://open.weixin.qq.com/")
	req.Header.Del("Cookie")

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("qr backup status=%d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCDPQRImageBytes))
	if err != nil {
		return nil, "", err
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// isBlankOrSolidPNG inspects valid PNG payloads and returns true when all
// sampled pixels are nearly identical (e.g. a premature blank white/transparent
// iframe screenshot). Non-PNG payloads return false so callers using synthetic
// test fixtures or JPEG/WebP images are unaffected.
func isBlankOrSolidPNG(data []byte) bool {
	if len(data) < len(pngMagicHeader) || !bytes.Equal(data[:len(pngMagicHeader)], pngMagicHeader) {
		return false
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return false
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return true
	}
	stepX := max(1, w/24)
	stepY := max(1, h/24)

	r0, g0, b0, a0 := img.At(bounds.Min.X, bounds.Min.Y).RGBA()
	const tolerance = uint32(2048) // ~8/255 channel delta in 16-bit RGBA space
	diffExceeded := func(a, b uint32) bool {
		if a > b {
			return a-b > tolerance
		}
		return b-a > tolerance
	}

	for y := bounds.Min.Y; y < bounds.Max.Y; y += stepY {
		for x := bounds.Min.X; x < bounds.Max.X; x += stepX {
			r, g, b, a := img.At(x, y).RGBA()
			if diffExceeded(r, r0) || diffExceeded(g, g0) || diffExceeded(b, b0) || diffExceeded(a, a0) {
				return false
			}
		}
	}
	return true
}

type cdpCookie struct {
	Name    string  `json:"name"`
	Value   string  `json:"value"`
	Domain  string  `json:"domain"`
	Expires float64 `json:"expires"`
}

func (m *YuanbaoQRLoginManager) tryCaptureYuanbaoCookies(ctx context.Context, cdp *cdpClient) (bool, error) {
	var cookies []cdpCookie

	if raw, err := cdp.Call(ctx, "Network.getAllCookies", nil); err == nil {
		var resp struct {
			Cookies []cdpCookie `json:"cookies"`
		}
		if json.Unmarshal(raw, &resp) == nil {
			cookies = resp.Cookies
		}
	}
	if len(cookies) == 0 {
		raw, err := cdp.Call(ctx, "Network.getCookies", map[string]any{
			"urls": []string{"https://yuanbao.tencent.com"},
		})
		if err != nil {
			return false, nil
		}
		var resp struct {
			Cookies []cdpCookie `json:"cookies"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return false, nil
		}
		cookies = resp.Cookies
	}

	hyUser, hyToken, hySource := selectYuanbaoCookies(cookies, m.now())
	if hyUser == "" || hyToken == "" {
		return false, nil
	}
	if hySource == "" {
		hySource = "web"
	}
	rawCookie := fmt.Sprintf("hy_user=%s; hy_token=%s; hy_source=%s", hyUser, hyToken, hySource)
	storeErr := m.storeCookie(rawCookie)
	if storeErr == nil {
		logger.Info("Yuanbao CDP QR login confirmed for %s and credentials stored securely", MaskYuanbaoUserID(rawCookie))
	}
	return true, storeErr
}

// selectYuanbaoCookies extracts hy_user, hy_token, and hy_source from CDP
// cookies, ignoring expired cookies (expires > 0 && expires <= now) and
// preferring cookies whose domain contains "yuanbao".
func selectYuanbaoCookies(cookies []cdpCookie, now time.Time) (hyUser, hyToken, hySource string) {
	nowUnix := float64(now.Unix())
	var (
		prefUser, prefToken, prefSource string
		fbUser, fbToken, fbSource       string
	)
	for _, c := range cookies {
		val := strings.TrimSpace(c.Value)
		if val == "" {
			continue
		}
		if c.Expires > 0 && c.Expires <= nowUnix {
			continue
		}
		isYuanbao := strings.Contains(strings.ToLower(strings.TrimSpace(c.Domain)), "yuanbao")
		switch c.Name {
		case "hy_user":
			if isYuanbao {
				prefUser = val
			} else if fbUser == "" {
				fbUser = val
			}
		case "hy_token":
			if isYuanbao {
				prefToken = val
			} else if fbToken == "" {
				fbToken = val
			}
		case "hy_source":
			if isYuanbao {
				prefSource = val
			} else if fbSource == "" {
				fbSource = val
			}
		}
	}
	return firstNonEmpty(prefUser, fbUser), firstNonEmpty(prefToken, fbToken), firstNonEmpty(prefSource, fbSource)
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
			// Auto-check unchecked privacy/terms agreement checkboxes if shown by the login modal.
			const checkboxes = Array.from(document.querySelectorAll('input[type="checkbox"], [role="checkbox"]'));
			for (const cb of checkboxes) {
				const checked = cb.tagName === 'INPUT' ? !!cb.checked : cb.getAttribute('aria-checked') === 'true';
				if (checked) continue;
				const containerText = ((cb.closest('label, div, form, p') || cb.parentElement || {}).innerText || '');
				if (/协议|隐私|同意|条款|terms|privacy|agree/i.test(containerText)) {
					cb.click();
				}
			}

			const loginLabels = new Set(['登录', '立即登录', '微信登录', '登录/注册', '登录 / 注册', 'log in', 'sign in']);
			const btns = Array.from(document.querySelectorAll('button, a, div[role="button"], span'));
			for (const b of btns) {
				const r = b.getBoundingClientRect();
				if (!r || r.width <= 0 || r.height <= 0) continue;
				const rawTxt = (b.innerText || '').trim().replace(/\s+/g, ' ');
				const normTxt = rawTxt.toLowerCase();
				if (loginLabels.has(rawTxt) || loginLabels.has(normTxt)) {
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
			"scale":  2,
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
	b64 := strings.TrimSpace(shotResp.Data)
	if b64 == "" {
		return "", errors.New("empty screenshot data")
	}
	if decoded, err := base64.StdEncoding.DecodeString(b64); err == nil {
		if isBlankOrSolidPNG(decoded) {
			return "", errors.New("blank screenshot frame")
		}
	}
	return "data:image/png;base64," + b64, nil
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

type cdpEventHandler func(method string, params json.RawMessage)

// cdpClient is a lightweight JSON-RPC client over a Chrome DevTools Protocol WebSocket.
type cdpClient struct {
	conn      *websocket.Conn
	writeMu   sync.Mutex
	nextID    atomic.Int64
	pendingMu sync.Mutex
	pending   map[int64]chan cdpResponse
	eventMu   sync.RWMutex
	events    map[string][]cdpEventHandler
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
		events:  make(map[string][]cdpEventHandler),
		closed:  make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// OnEvent registers a callback invoked asynchronously (in its own goroutine)
// whenever an unsolicited CDP event with the given method arrives.
func (c *cdpClient) OnEvent(method string, handler cdpEventHandler) {
	if c == nil || method == "" || handler == nil {
		return
	}
	c.eventMu.Lock()
	c.events[method] = append(c.events[method], handler)
	c.eventMu.Unlock()
}

func (c *cdpClient) dispatchEvent(method string, params json.RawMessage) {
	c.eventMu.RLock()
	handlers := append([]cdpEventHandler(nil), c.events[method]...)
	c.eventMu.RUnlock()
	if len(handlers) == 0 {
		return
	}
	paramsCopy := append(json.RawMessage(nil), params...)
	for _, h := range handlers {
		h := h
		// Dispatch in a separate goroutine so callbacks can safely invoke cdp.Call
		// without deadlocking readLoop.
		go h(method, paramsCopy)
	}
}

func (c *cdpClient) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-c.closed:
		return nil, errors.New("cdp connection closed")
	default:
	}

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

	writeDeadline := time.Now().Add(defaultCDPWriteTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(writeDeadline) {
		writeDeadline = dl
	}

	c.writeMu.Lock()
	select {
	case <-c.closed:
		c.writeMu.Unlock()
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, errors.New("cdp connection closed")
	default:
	}
	_ = c.conn.SetWriteDeadline(writeDeadline)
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
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(msg, &envelope); err != nil {
			continue
		}
		if envelope.ID == 0 {
			if envelope.Method != "" {
				c.dispatchEvent(envelope.Method, envelope.Params)
			}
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
		var resp cdpResponse
		if envelope.Error != nil {
			resp = cdpResponse{Err: fmt.Errorf("cdp error %d: %s", envelope.Error.Code, envelope.Error.Message)}
		} else {
			resp = cdpResponse{Result: envelope.Result}
		}
		select {
		case ch <- resp:
		default:
		}
	}
}

func (c *cdpClient) Close() {
	c.closeOnce.Do(func() {
		close(c.closed)
		_ = c.conn.Close()
		c.pendingMu.Lock()
		for id, ch := range c.pending {
			select {
			case ch <- cdpResponse{Err: errors.New("cdp connection closed")}:
			default:
			}
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
	})
}
