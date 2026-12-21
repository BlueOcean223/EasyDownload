package wechat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
