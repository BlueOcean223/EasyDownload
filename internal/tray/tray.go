//go:build !darwin

package tray

import (
	"EasyDownload/internal/infra/logger"
	"runtime"
	"sync"

	"github.com/getlantern/systray"
)

// TrayManager manages the system tray icon and menu
type TrayManager struct {
	icon          []byte
	activeIcon    []byte
	tooltip       string
	running       bool
	ready         bool
	stopRequested bool
	stopCh        chan struct{}
	mu            sync.RWMutex

	// Menu items
	mShow    *systray.MenuItem
	mSetting *systray.MenuItem
	mQuit    *systray.MenuItem

	// Callbacks
	onShow    func()
	onSetting func()
	onExit    func()

	// State
}

// NewTrayManager creates a new TrayManager instance
func NewTrayManager() *TrayManager {
	return &TrayManager{
		tooltip: "EasyDownload",
	}
}

// IsSupported reports whether this platform has a working tray implementation.
func (tm *TrayManager) IsSupported() bool {
	return true
}

// SetIcon sets the default tray icon
func (tm *TrayManager) SetIcon(icon []byte) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.icon = icon
}

// SetActiveIcon sets the icon shown when proxy is running
func (tm *TrayManager) SetActiveIcon(activeIcon []byte) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.activeIcon = activeIcon
}

// SetOnShow sets the callback for showing the window
func (tm *TrayManager) SetOnShow(callback func()) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.onShow = callback
}

// SetOnSetting sets the callback for opening settings
func (tm *TrayManager) SetOnSetting(callback func()) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.onSetting = callback
}

// SetOnExit sets the callback for exiting the application
func (tm *TrayManager) SetOnExit(callback func()) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.onExit = callback
}

// Start starts the system tray
// Note: This should be called from the main goroutine on some platforms
func (tm *TrayManager) Start() {
	tm.mu.Lock()
	if tm.running {
		tm.mu.Unlock()
		return
	}
	tm.running = true
	tm.ready = false
	tm.stopRequested = false
	tm.stopCh = make(chan struct{})
	tm.mu.Unlock()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	logger.Debug("Starting system tray...")
	systray.Run(tm.onReady, tm.onQuit)
}

// StartAsync starts the system tray in a separate goroutine
func (tm *TrayManager) StartAsync() {
	go tm.Start()
}

// Stop stops the system tray
func (tm *TrayManager) Stop() {
	tm.mu.Lock()
	if !tm.running {
		tm.mu.Unlock()
		return
	}
	tm.stopRequested = true
	ready := tm.ready
	tm.mu.Unlock()

	if ready {
		systray.Quit()
	}
}

// onReady is called when the systray is ready
func (tm *TrayManager) onReady() {
	logger.Debug("System tray ready, initializing menu...")

	tm.mu.Lock()
	if tm.stopRequested {
		tm.mu.Unlock()
		systray.Quit()
		return
	}
	icon := tm.icon
	tooltip := tm.tooltip
	stopCh := tm.stopCh
	tm.ready = true
	tm.mu.Unlock()

	// Set initial icon and tooltip
	if len(icon) > 0 {
		systray.SetIcon(icon)
		logger.Debug("Tray icon set, size: %d bytes", len(icon))
	} else {
		logger.Warn("No tray icon provided")
	}
	systray.SetTitle("")
	systray.SetTooltip(tooltip)

	// Create simple menu: Show Window, Settings, Exit
	tm.mShow = systray.AddMenuItem("📺 显示窗口", "显示主窗口")
	tm.mSetting = systray.AddMenuItem("⚙️ 设置", "打开设置页面")
	systray.AddSeparator()
	tm.mQuit = systray.AddMenuItem("❌ 退出", "退出应用程序")

	logger.Debug("Tray menu created successfully")

	// Handle menu clicks
	go tm.handleMenuClicks(stopCh)
}

// onQuit is called when the systray is quitting
func (tm *TrayManager) onQuit() {
	tm.mu.Lock()
	tm.running = false
	tm.ready = false
	tm.stopRequested = false
	if tm.stopCh != nil {
		close(tm.stopCh)
		tm.stopCh = nil
	}
	tm.mu.Unlock()
	logger.Debug("System tray stopped")
}

// handleMenuClicks handles menu item clicks
func (tm *TrayManager) handleMenuClicks(stopCh <-chan struct{}) {
	for {
		select {
		case <-stopCh:
			return
		case _, ok := <-tm.mShow.ClickedCh:
			if !ok {
				return
			}
			logger.Debug("Tray menu: Show window clicked")
			tm.showWindow()
		case _, ok := <-tm.mSetting.ClickedCh:
			if !ok {
				return
			}
			logger.Debug("Tray menu: Settings clicked")
			tm.openSetting()
		case _, ok := <-tm.mQuit.ClickedCh:
			if !ok {
				return
			}
			logger.Debug("Tray menu: Quit clicked")
			tm.quit()
			return
		}
	}
}

// showWindow shows the main window
func (tm *TrayManager) showWindow() {
	tm.mu.Lock()
	callback := tm.onShow
	tm.mu.Unlock()

	if callback != nil {
		callback()
	}
}

// openSetting opens the settings page
func (tm *TrayManager) openSetting() {
	tm.mu.Lock()
	callback := tm.onSetting
	tm.mu.Unlock()

	// First show the window
	tm.showWindow()

	// Then trigger settings callback
	if callback != nil {
		callback()
	}
}

// quit exits the application
func (tm *TrayManager) quit() {
	tm.mu.RLock()
	callback := tm.onExit
	tm.mu.RUnlock()

	// First quit systray to release resources
	systray.Quit()

	// Then call the exit callback to perform cleanup and quit the app
	if callback != nil {
		callback()
	}
}

// SetProxyStatus updates the tray icon based on proxy status
func (tm *TrayManager) SetProxyStatus(running bool) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	if !tm.ready || tm.stopRequested {
		return
	}

	// Update icon based on proxy status
	if running {
		if len(tm.activeIcon) > 0 {
			systray.SetIcon(tm.activeIcon)
		}
		systray.SetTooltip("EasyDownload - 代理运行中")
	} else {
		if len(tm.icon) > 0 {
			systray.SetIcon(tm.icon)
		}
		systray.SetTooltip("EasyDownload")
	}
}

// ShowNotification displays a system notification
func (tm *TrayManager) ShowNotification(title, message string) {
	showNotification(title, message)
}
