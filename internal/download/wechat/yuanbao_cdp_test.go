package wechat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

type fakeCDPBrowserProcess struct {
	stopped atomic.Bool
}

func (p *fakeCDPBrowserProcess) Stop() error {
	p.stopped.Store(true)
	return nil
}

type mockCDPServer struct {
	srv         *httptest.Server
	mu          sync.Mutex
	allowCookie bool
	scanned     bool
	expired     bool
	qrBase64    string
	cookies     []map[string]string
}

func newMockCDPServer(t *testing.T) *mockCDPServer {
	t.Helper()
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}
	m := &mockCDPServer{
		qrBase64: base64.StdEncoding.EncodeToString([]byte("fake-png-qr-bytes")),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/json", func(w http.ResponseWriter, r *http.Request) {
		wsURL := "ws" + strings.TrimPrefix(m.srv.URL, "http") + "/devtools/page/1"
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]cdpTarget{
			{
				ID:                   "page-1",
				Type:                 "page",
				URL:                  "https://yuanbao.tencent.com/",
				WebSocketDebuggerURL: wsURL,
			},
		})
	})
	mux.HandleFunc("/devtools/page/1", func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID     int64           `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(msg, &req); err != nil {
				continue
			}

			var result any = map[string]any{}
			switch req.Method {
			case "Page.enable", "Network.enable", "Runtime.enable":
				result = map[string]any{}
			case "Runtime.evaluate":
				m.mu.Lock()
				scanned := m.scanned
				expired := m.expired
				m.mu.Unlock()
				result = map[string]any{
					"result": map[string]any{
						"value": map[string]any{
							"found":   true,
							"clicked": false,
							"scanned": scanned,
							"expired": expired,
							"dataUrl": "",
							"rect": map[string]any{
								"x":      120,
								"y":      140,
								"width":  220,
								"height": 220,
							},
						},
					},
				}
			case "Page.captureScreenshot":
				result = map[string]any{"data": m.qrBase64}
			case "Network.getCookies":
				m.mu.Lock()
				var cookies []map[string]string
				if m.allowCookie {
					cookies = append([]map[string]string(nil), m.cookies...)
				}
				m.mu.Unlock()
				result = map[string]any{"cookies": cookies}
			}

			_ = conn.WriteJSON(map[string]any{
				"id":     req.ID,
				"result": result,
			})
		}
	})
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockCDPServer) setCookies(cookies []map[string]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cookies = cookies
	m.allowCookie = true
}

func (m *mockCDPServer) setScanned(v bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scanned = v
}

func waitForQRStatus(t *testing.T, mgr *YuanbaoQRLoginManager, sessionID, wantStatus string) YuanbaoQRSession {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := mgr.Poll(sessionID)
		if snap.Status == wantStatus {
			return snap
		}
		time.Sleep(15 * time.Millisecond)
	}
	snap := mgr.Poll(sessionID)
	t.Fatalf("timed out waiting for status %q, last=%+v", wantStatus, snap)
	return snap
}

func TestYuanbaoQRLoginManager_FullFlowConfirmedAndCleanup(t *testing.T) {
	mockCDP := newMockCDPServer(t)
	proc := &fakeCDPBrowserProcess{}
	var capturedUserDataDir string
	var storedCookie string
	var storeMu sync.Mutex

	mgr := NewYuanbaoQRLoginManager()
	mgr.discoverBrowser = func() (string, bool) { return "/mock/chrome", true }
	mgr.launchBrowser = func(browserPath string, port int, userDataDir string, targetURL string) (cdpBrowserProcess, error) {
		require.Equal(t, "/mock/chrome", browserPath)
		require.Equal(t, yuanbaoLoginURL, targetURL)
		capturedUserDataDir = userDataDir
		return proc, nil
	}
	mgr.cdpBaseURLFunc = func(int) string { return mockCDP.srv.URL }
	mgr.storeCookie = func(raw string) error {
		storeMu.Lock()
		defer storeMu.Unlock()
		storedCookie = raw
		return nil
	}
	mgr.pollInterval = 25 * time.Millisecond
	mgr.sessionTimeout = 5 * time.Second
	mgr.cdpReadyTimeout = 2 * time.Second
	mgr.qrWaitTimeout = 2 * time.Second
	t.Cleanup(mgr.Shutdown)

	sess, err := mgr.Start(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, sess.SessionID)

	ready := waitForQRStatus(t, mgr, sess.SessionID, "ready")
	require.Equal(t, "data:image/png;base64,"+mockCDP.qrBase64, ready.QRDataURL)

	// Transition to scanned, then deliver hy_user + hy_token cookies.
	mockCDP.setScanned(true)
	waitForQRStatus(t, mgr, sess.SessionID, "scanned")

	mockCDP.setCookies([]map[string]string{
		{"name": "pgv_pvid", "value": "ignored"},
		{"name": "hy_user", "value": "cdp_user_42"},
		{"name": "hy_token", "value": "cdp_token_99"},
	})
	confirmed := waitForQRStatus(t, mgr, sess.SessionID, "confirmed")
	require.Empty(t, confirmed.QRDataURL)

	storeMu.Lock()
	require.Equal(t, "hy_user=cdp_user_42; hy_token=cdp_token_99; hy_source=web", storedCookie)
	storeMu.Unlock()

	// Wait briefly for deferred cleanup to finish.
	require.Eventually(t, func() bool {
		return proc.stopped.Load()
	}, time.Second, 10*time.Millisecond)
	require.NoDirExists(t, capturedUserDataDir)
}

func TestYuanbaoQRLoginManager_CancelCleansUpBrowserAndTempDir(t *testing.T) {
	mockCDP := newMockCDPServer(t)
	proc := &fakeCDPBrowserProcess{}
	var capturedUserDataDir string

	mgr := NewYuanbaoQRLoginManager()
	mgr.discoverBrowser = func() (string, bool) { return "/mock/chrome", true }
	mgr.launchBrowser = func(_ string, _ int, userDataDir string, _ string) (cdpBrowserProcess, error) {
		capturedUserDataDir = userDataDir
		return proc, nil
	}
	mgr.cdpBaseURLFunc = func(int) string { return mockCDP.srv.URL }
	mgr.storeCookie = func(string) error { return nil }
	mgr.pollInterval = 30 * time.Millisecond
	mgr.sessionTimeout = 10 * time.Second
	t.Cleanup(mgr.Shutdown)

	sess, err := mgr.Start(context.Background())
	require.NoError(t, err)
	waitForQRStatus(t, mgr, sess.SessionID, "ready")

	mgr.Cancel(sess.SessionID)
	require.True(t, proc.stopped.Load(), "browser process must be stopped on Cancel")
	require.NoDirExists(t, capturedUserDataDir, "temporary profile dir must be removed on Cancel")
}

func TestYuanbaoQRLoginManager_TimeoutSetsExpiredAndCleansUp(t *testing.T) {
	mockCDP := newMockCDPServer(t)
	proc := &fakeCDPBrowserProcess{}
	var capturedUserDataDir string

	mgr := NewYuanbaoQRLoginManager()
	mgr.discoverBrowser = func() (string, bool) { return "/mock/chrome", true }
	mgr.launchBrowser = func(_ string, _ int, userDataDir string, _ string) (cdpBrowserProcess, error) {
		capturedUserDataDir = userDataDir
		return proc, nil
	}
	mgr.cdpBaseURLFunc = func(int) string { return mockCDP.srv.URL }
	mgr.storeCookie = func(string) error { return nil }
	mgr.pollInterval = 20 * time.Millisecond
	mgr.sessionTimeout = 150 * time.Millisecond
	mgr.cdpReadyTimeout = 2 * time.Second
	mgr.qrWaitTimeout = 2 * time.Second
	t.Cleanup(mgr.Shutdown)

	sess, err := mgr.Start(context.Background())
	require.NoError(t, err)

	waitForQRStatus(t, mgr, sess.SessionID, "expired")
	require.Eventually(t, func() bool {
		return proc.stopped.Load()
	}, time.Second, 10*time.Millisecond)
	require.NoDirExists(t, capturedUserDataDir)
}

func TestYuanbaoQRLoginManager_SecondStartCancelsPriorSession(t *testing.T) {
	mockCDP := newMockCDPServer(t)
	proc1 := &fakeCDPBrowserProcess{}
	proc2 := &fakeCDPBrowserProcess{}
	var launchCount atomic.Int32
	var dir1 string

	mgr := NewYuanbaoQRLoginManager()
	mgr.discoverBrowser = func() (string, bool) { return "/mock/chrome", true }
	mgr.launchBrowser = func(_ string, _ int, userDataDir string, _ string) (cdpBrowserProcess, error) {
		if launchCount.Add(1) == 1 {
			dir1 = userDataDir
			return proc1, nil
		}
		return proc2, nil
	}
	mgr.cdpBaseURLFunc = func(int) string { return mockCDP.srv.URL }
	mgr.storeCookie = func(string) error { return nil }
	mgr.pollInterval = 25 * time.Millisecond
	mgr.sessionTimeout = 5 * time.Second
	t.Cleanup(mgr.Shutdown)

	sess1, err := mgr.Start(context.Background())
	require.NoError(t, err)
	waitForQRStatus(t, mgr, sess1.SessionID, "ready")

	sess2, err := mgr.Start(context.Background())
	require.NoError(t, err)
	require.NotEqual(t, sess1.SessionID, sess2.SessionID)
	require.True(t, proc1.stopped.Load(), "prior browser session must be torn down before starting a new one")
	require.NoDirExists(t, dir1)
	waitForQRStatus(t, mgr, sess2.SessionID, "ready")
}

func TestYuanbaoQRLoginManager_NoBrowserReturnsClearError(t *testing.T) {
	mgr := NewYuanbaoQRLoginManager()
	mgr.discoverBrowser = func() (string, bool) { return "", false }

	sess, err := mgr.Start(context.Background())
	require.Error(t, err)
	require.Equal(t, "error", sess.Status)
	require.Contains(t, sess.Message, "Chrome")
}

func makeTestPNG(t *testing.T, solid bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			if solid || ((x/4+y/4)%2 == 0) {
				img.Set(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
			} else {
				img.Set(x, y, color.RGBA{R: 0, G: 0, B: 0, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

type fetchMockCDPServer struct {
	srv            *httptest.Server
	mu             sync.Mutex
	wsConn         *websocket.Conn
	wsWriteMu      sync.Mutex
	fetchEnabled   chan struct{}
	fetchOnce      sync.Once
	responseBodies map[string]struct {
		body          string
		base64Encoded bool
	}
	continuedReqs  []string
	allCookies     []cdpCookie
	allowAllCookie bool
}

func newFetchMockCDPServer(t *testing.T) *fetchMockCDPServer {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	m := &fetchMockCDPServer{
		fetchEnabled: make(chan struct{}),
		responseBodies: make(map[string]struct {
			body          string
			base64Encoded bool
		}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/json", func(w http.ResponseWriter, r *http.Request) {
		wsURL := "ws" + strings.TrimPrefix(m.srv.URL, "http") + "/devtools/page/1"
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]cdpTarget{
			{ID: "page-1", Type: "page", URL: "https://yuanbao.tencent.com/", WebSocketDebuggerURL: wsURL},
		})
	})
	mux.HandleFunc("/devtools/page/1", func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		m.mu.Lock()
		m.wsConn = conn
		m.mu.Unlock()

		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID     int64           `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(msg, &req); err != nil {
				continue
			}

			var result any = map[string]any{}
			switch req.Method {
			case "Fetch.enable":
				m.fetchOnce.Do(func() { close(m.fetchEnabled) })
			case "Fetch.getResponseBody":
				var p struct {
					RequestID string `json:"requestId"`
				}
				_ = json.Unmarshal(req.Params, &p)
				m.mu.Lock()
				entry := m.responseBodies[p.RequestID]
				m.mu.Unlock()
				result = map[string]any{
					"body":          entry.body,
					"base64Encoded": entry.base64Encoded,
				}
			case "Fetch.continueResponse", "Fetch.continueRequest":
				var p struct {
					RequestID string `json:"requestId"`
				}
				_ = json.Unmarshal(req.Params, &p)
				m.mu.Lock()
				m.continuedReqs = append(m.continuedReqs, p.RequestID)
				m.mu.Unlock()
			case "Runtime.evaluate":
				// Simulate cross-origin iframe where top-frame DOM has no QR or scan text.
				result = map[string]any{
					"result": map[string]any{
						"value": map[string]any{
							"found":   false,
							"clicked": false,
							"scanned": false,
							"expired": false,
							"dataUrl": "",
							"rect":    map[string]any{"x": 0, "y": 0, "width": 0, "height": 0},
						},
					},
				}
			case "Network.getAllCookies":
				m.mu.Lock()
				var cookies []cdpCookie
				if m.allowAllCookie {
					cookies = append([]cdpCookie(nil), m.allCookies...)
				}
				m.mu.Unlock()
				result = map[string]any{"cookies": cookies}
			case "Network.getCookies":
				result = map[string]any{"cookies": []cdpCookie{}}
			}

			m.wsWriteMu.Lock()
			_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": result})
			m.wsWriteMu.Unlock()
		}
	})
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func (m *fetchMockCDPServer) emitFetchPaused(t *testing.T, requestID, rawURL, contentType, body string, b64 bool) {
	t.Helper()
	m.mu.Lock()
	m.responseBodies[requestID] = struct {
		body          string
		base64Encoded bool
	}{body: body, base64Encoded: b64}
	conn := m.wsConn
	m.mu.Unlock()
	require.NotNil(t, conn)

	m.wsWriteMu.Lock()
	defer m.wsWriteMu.Unlock()
	require.NoError(t, conn.WriteJSON(map[string]any{
		"method": "Fetch.requestPaused",
		"params": map[string]any{
			"requestId":          requestID,
			"request":            map[string]any{"url": rawURL},
			"responseStatusCode": 200,
			"responseHeaders": []map[string]any{
				{"name": "Content-Type", "value": contentType},
			},
		},
	}))
}

func (m *fetchMockCDPServer) wasContinued(requestID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range m.continuedReqs {
		if id == requestID {
			return true
		}
	}
	return false
}

func waitForQRStage(t *testing.T, mgr *YuanbaoQRLoginManager, sessionID, wantStatus, wantStage string) YuanbaoQRSession {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := mgr.Poll(sessionID)
		if snap.Status == wantStatus && snap.Stage == wantStage {
			return snap
		}
		time.Sleep(15 * time.Millisecond)
	}
	snap := mgr.Poll(sessionID)
	t.Fatalf("timed out waiting for status=%q stage=%q, last=%+v", wantStatus, wantStage, snap)
	return snap
}

func TestYuanbaoQRLoginManager_FetchInterceptionQRScanSyncConfirmAndCookies(t *testing.T) {
	mock := newFetchMockCDPServer(t)
	proc := &fakeCDPBrowserProcess{}
	var storedCookie string
	var storeMu sync.Mutex

	mgr := NewYuanbaoQRLoginManager()
	mgr.discoverBrowser = func() (string, bool) { return "/mock/chrome", true }
	mgr.launchBrowser = func(string, int, string, string) (cdpBrowserProcess, error) { return proc, nil }
	mgr.cdpBaseURLFunc = func(int) string { return mock.srv.URL }
	mgr.storeCookie = func(raw string) error {
		storeMu.Lock()
		defer storeMu.Unlock()
		storedCookie = raw
		return nil
	}
	mgr.pollInterval = 5 * time.Second // intentionally long to prove 405 sync triggers immediate cookie check!
	mgr.sessionTimeout = 10 * time.Second
	mgr.cdpReadyTimeout = 2 * time.Second
	mgr.qrWaitTimeout = 5 * time.Second
	t.Cleanup(mgr.Shutdown)

	sess, err := mgr.Start(context.Background())
	require.NoError(t, err)
	<-mock.fetchEnabled

	// 1. Intercept crisp WeChat QR PNG directly from open.weixin.qq.com/connect/qrcode/
	qrPNG := makeTestPNG(t, false)
	qrB64 := base64.StdEncoding.EncodeToString(qrPNG)
	mock.emitFetchPaused(t, "req-qr-1", "https://open.weixin.qq.com/connect/qrcode/071AbCdEf", "image/png", qrB64, true)

	ready := waitForQRStage(t, mgr, sess.SessionID, "ready", "ready")
	require.Equal(t, "data:image/png;base64,"+qrB64, ready.QRDataURL)
	require.Greater(t, ready.ExpiresAt, time.Now().Unix())
	require.Eventually(t, func() bool { return mock.wasContinued("req-qr-1") }, time.Second, 10*time.Millisecond)

	// 2. wx_errcode=404 -> scanned
	mock.emitFetchPaused(t, "req-lp-404", "https://lp.open.weixin.qq.com/connect/l/qrconnect?uuid=071AbCdEf", "text/javascript", "window.wx_errcode=404;window.wx_code='';", false)
	scanned := waitForQRStage(t, mgr, sess.SessionID, "scanned", "scanned")
	require.Contains(t, scanned.Message, "已扫码")
	require.Eventually(t, func() bool { return mock.wasContinued("req-lp-404") }, time.Second, 10*time.Millisecond)

	// 3. wx_errcode=405 -> syncing + immediate cookie poll (before 5s pollInterval!)
	mock.emitFetchPaused(t, "req-lp-405", "https://long.open.weixin.qq.com/connect/l/qrconnect?uuid=071AbCdEf", "text/javascript", "window.wx_errcode=405;window.wx_code='abc';", false)
	syncing := waitForQRStage(t, mgr, sess.SessionID, "scanned", "syncing")
	require.Contains(t, syncing.Message, "同步")
	require.Eventually(t, func() bool { return mock.wasContinued("req-lp-405") }, time.Second, 10*time.Millisecond)

	// Deliver Network.getAllCookies with mixed domains + expired cookie + valid yuanbao cookies.
	nowUnix := float64(time.Now().Unix())
	mock.mu.Lock()
	mock.allCookies = []cdpCookie{
		{Name: "hy_user", Value: "expired_user", Domain: ".yuanbao.tencent.com", Expires: nowUnix - 100},
		{Name: "hy_user", Value: "other_domain_user", Domain: ".tencent.com", Expires: nowUnix + 3600},
		{Name: "hy_token", Value: "other_domain_tok", Domain: ".tencent.com", Expires: nowUnix + 3600},
		{Name: "hy_user", Value: "yb_user_8888", Domain: ".yuanbao.tencent.com", Expires: nowUnix + 3600},
		{Name: "hy_token", Value: "yb_token_secret", Domain: "yuanbao.tencent.com", Expires: -1}, // session cookie
		{Name: "hy_source", Value: "web", Domain: ".yuanbao.tencent.com", Expires: 0},
	}
	mock.allowAllCookie = true
	mock.mu.Unlock()

	confirmed := waitForQRStage(t, mgr, sess.SessionID, "confirmed", "confirmed")
	require.Empty(t, confirmed.QRDataURL)
	require.Zero(t, confirmed.ExpiresAt)

	storeMu.Lock()
	require.Equal(t, "hy_user=yb_user_8888; hy_token=yb_token_secret; hy_source=web", storedCookie)
	storeMu.Unlock()
}

func TestYuanbaoQRLoginManager_FetchErrCode402SetsExpired(t *testing.T) {
	mock := newFetchMockCDPServer(t)
	proc := &fakeCDPBrowserProcess{}

	mgr := NewYuanbaoQRLoginManager()
	mgr.discoverBrowser = func() (string, bool) { return "/mock/chrome", true }
	mgr.launchBrowser = func(string, int, string, string) (cdpBrowserProcess, error) { return proc, nil }
	mgr.cdpBaseURLFunc = func(int) string { return mock.srv.URL }
	mgr.storeCookie = func(string) error { return nil }
	mgr.pollInterval = time.Second
	mgr.sessionTimeout = 10 * time.Second
	t.Cleanup(mgr.Shutdown)

	sess, err := mgr.Start(context.Background())
	require.NoError(t, err)
	<-mock.fetchEnabled

	qrPNG := makeTestPNG(t, false)
	mock.emitFetchPaused(t, "req-qr", "https://open.weixin.qq.com/connect/qrcode/tok1", "image/png", base64.StdEncoding.EncodeToString(qrPNG), true)
	waitForQRStage(t, mgr, sess.SessionID, "ready", "ready")

	mock.emitFetchPaused(t, "req-402", "https://lp.open.weixin.qq.com/connect/l/qrconnect?uuid=tok1", "text/javascript", "window.wx_errcode=402;", false)
	expired := waitForQRStage(t, mgr, sess.SessionID, "expired", "expired")
	require.Empty(t, expired.QRDataURL)
	require.Eventually(t, func() bool { return proc.stopped.Load() }, time.Second, 10*time.Millisecond)
}

func TestYuanbaoQRLoginManager_CancelDoesNotDeadlockUnderHungWS(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	wsConnected := make(chan struct{})
	var connOnce sync.Once
	releaseServer := make(chan struct{})

	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/json", func(w http.ResponseWriter, r *http.Request) {
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/page/hung"
		_ = json.NewEncoder(w).Encode([]cdpTarget{
			{ID: "p1", Type: "page", URL: "https://yuanbao.tencent.com/", WebSocketDebuggerURL: wsURL},
		})
	})
	mux.HandleFunc("/devtools/page/hung", func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		connOnce.Do(func() { close(wsConnected) })
		// Deliberately never respond to any CDP request (simulates frozen Chrome process).
		<-releaseServer
	})
	srv = httptest.NewServer(mux)
	defer func() {
		close(releaseServer)
		srv.Close()
	}()

	proc := &fakeCDPBrowserProcess{}
	var tmpDir string

	mgr := NewYuanbaoQRLoginManager()
	mgr.discoverBrowser = func() (string, bool) { return "/mock/chrome", true }
	mgr.launchBrowser = func(_ string, _ int, userDataDir string, _ string) (cdpBrowserProcess, error) {
		tmpDir = userDataDir
		return proc, nil
	}
	mgr.cdpBaseURLFunc = func(int) string { return srv.URL }
	mgr.storeCookie = func(string) error { return nil }
	mgr.sessionTimeout = 30 * time.Second
	t.Cleanup(mgr.Shutdown)

	sess, err := mgr.Start(context.Background())
	require.NoError(t, err)
	<-wsConnected

	cancelDone := make(chan struct{})
	go func() {
		mgr.Cancel(sess.SessionID)
		close(cancelDone)
	}()

	select {
	case <-cancelDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Cancel deadlocked on hung CDP WebSocket")
	}
	require.True(t, proc.stopped.Load())
	require.NoDirExists(t, tmpDir)
}

func TestYuanbaoCDPHelpers_BlankPNGCleanupStaleProfilesAndChromeBin(t *testing.T) {
	// Blank/solid white PNG is detected; checkerboard/QR PNG is accepted.
	require.True(t, isBlankOrSolidPNG(makeTestPNG(t, true)))
	require.False(t, isBlankOrSolidPNG(makeTestPNG(t, false)))
	require.False(t, isBlankOrSolidPNG([]byte("non-png-placeholder")))

	// CleanupStaleCDPProfiles removes old easydownload-yuanbao-cdp-* dirs and preserves fresh/unrelated ones.
	base := t.TempDir()
	staleDir := filepath.Join(base, staleCDPProfilePrefix+"old123")
	freshDir := filepath.Join(base, staleCDPProfilePrefix+"fresh456")
	otherDir := filepath.Join(base, "other-temp-dir")
	require.NoError(t, os.MkdirAll(staleDir, 0o755))
	require.NoError(t, os.MkdirAll(freshDir, 0o755))
	require.NoError(t, os.MkdirAll(otherDir, 0o755))

	now := time.Now()
	oldTime := now.Add(-45 * time.Minute)
	require.NoError(t, os.Chtimes(staleDir, oldTime, oldTime))
	require.NoError(t, os.Chtimes(otherDir, oldTime, oldTime))

	cleanupStaleCDPProfilesInDir(base, staleCDPProfileMaxAge, now)
	require.NoDirExists(t, staleDir)
	require.DirExists(t, freshDir)
	require.DirExists(t, otherDir)

	// CHROME_BIN override in DiscoverChromiumBrowser.
	fakeChrome := filepath.Join(t.TempDir(), "custom-chrome")
	require.NoError(t, os.WriteFile(fakeChrome, []byte("bin"), 0o755))
	t.Setenv("CHROME_BIN", fakeChrome)
	found, ok := DiscoverChromiumBrowser()
	require.True(t, ok)
	require.Equal(t, fakeChrome, found)

	// Hardened flags verified.
	args := buildChromiumArgs(9222, "/tmp/profile", yuanbaoLoginURL)
	for _, flag := range []string{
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
	} {
		require.Contains(t, args, flag)
	}
}

func TestYuanbaoQRLoginManager_QRBackupTriggerRotationAndConcurrentStartShutdown(t *testing.T) {
	// 1. qrconnect HTML backup trigger extracts /connect/qrcode/<token> and QR rotation refreshes QRDataURL.
	mock := newFetchMockCDPServer(t)
	proc := &fakeCDPBrowserProcess{}
	qr1 := makeTestPNG(t, false)
	img2 := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			if (x/3+y/3)%2 == 0 {
				img2.Set(x, y, color.RGBA{R: 10, G: 10, B: 10, A: 255})
			} else {
				img2.Set(x, y, color.RGBA{R: 245, G: 245, B: 245, A: 255})
			}
		}
	}
	var buf2 bytes.Buffer
	require.NoError(t, png.Encode(&buf2, img2))
	qr2 := buf2.Bytes()

	var backupURLGot string
	var backupMu sync.Mutex

	mgr := NewYuanbaoQRLoginManager()
	mgr.discoverBrowser = func() (string, bool) { return "/mock/chrome", true }
	mgr.launchBrowser = func(string, int, string, string) (cdpBrowserProcess, error) { return proc, nil }
	mgr.cdpBaseURLFunc = func(int) string { return mock.srv.URL }
	mgr.storeCookie = func(string) error { return nil }
	mgr.fetchBackupQR = func(_ context.Context, qrURL string) ([]byte, string, error) {
		backupMu.Lock()
		backupURLGot = qrURL
		backupMu.Unlock()
		return qr1, "image/png", nil
	}
	mgr.pollInterval = 50 * time.Millisecond
	mgr.sessionTimeout = 10 * time.Second
	t.Cleanup(mgr.Shutdown)

	sess, err := mgr.Start(context.Background())
	require.NoError(t, err)
	<-mock.fetchEnabled

	// Emit qrconnect HTML containing /connect/qrcode/<token>.
	mock.emitFetchPaused(
		t,
		"req-html",
		"https://open.weixin.qq.com/connect/qrconnect?appid=wx123",
		"text/html",
		`<html><body><img class="qrcode" src="/connect/qrcode/071BackupToken99" /></body></html>`,
		false,
	)
	ready := waitForQRStage(t, mgr, sess.SessionID, "ready", "ready")
	require.Equal(t, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(qr1), ready.QRDataURL)
	backupMu.Lock()
	require.Equal(t, "https://open.weixin.qq.com/connect/qrcode/071BackupToken99", backupURLGot)
	backupMu.Unlock()

	// Now WeChat rotates QR via /connect/qrcode/071RotatedToken -> QRDataURL refreshes automatically.
	qr2B64 := base64.StdEncoding.EncodeToString(qr2)
	mock.emitFetchPaused(t, "req-rot", "https://open.weixin.qq.com/connect/qrcode/071RotatedToken", "image/png", qr2B64, true)
	require.Eventually(t, func() bool {
		return mgr.Poll(sess.SessionID).QRDataURL == "data:image/png;base64,"+qr2B64
	}, 2*time.Second, 15*time.Millisecond)

	mgr.Shutdown()
	require.True(t, proc.stopped.Load())

	// 2. Concurrent Start + Shutdown serialized by lifecycleMu never leaks a launched browser process.
	var procsMu sync.Mutex
	var launchedProcs []*fakeCDPBrowserProcess
	mock2 := newMockCDPServer(t)

	mgr2 := NewYuanbaoQRLoginManager()
	mgr2.discoverBrowser = func() (string, bool) { return "/mock/chrome", true }
	mgr2.launchBrowser = func(string, int, string, string) (cdpBrowserProcess, error) {
		p := &fakeCDPBrowserProcess{}
		procsMu.Lock()
		launchedProcs = append(launchedProcs, p)
		procsMu.Unlock()
		return p, nil
	}
	mgr2.cdpBaseURLFunc = func(int) string { return mock2.srv.URL }
	mgr2.storeCookie = func(string) error { return nil }
	mgr2.pollInterval = 20 * time.Millisecond
	mgr2.sessionTimeout = 5 * time.Second

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = mgr2.Start(context.Background())
		}()
		go func() {
			defer wg.Done()
			mgr2.Shutdown()
		}()
	}
	wg.Wait()
	mgr2.Shutdown()

	procsMu.Lock()
	defer procsMu.Unlock()
	require.NotEmpty(t, launchedProcs)
	for i, p := range launchedProcs {
		require.True(t, p.stopped.Load(), "launched browser %d must be stopped after Shutdown", i)
	}
}
