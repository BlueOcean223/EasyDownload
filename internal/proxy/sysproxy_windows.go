//go:build windows

package proxy

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	internetOptionSettingsChanged = 39
	internetOptionRefresh         = 37
)

var (
	modWininet            = windows.NewLazySystemDLL("wininet.dll")
	procInternetSetOption = modWininet.NewProc("InternetSetOptionW")
)

// SystemProxy manages Windows system proxy settings
type SystemProxy struct {
	mu                  sync.Mutex
	originalEnabled     uint64
	originalServer      string
	originalOverride    string
	hadOriginalServer   bool
	hadOriginalOverride bool
	currentProxy        string
	isSet               bool
}

// NewSystemProxy creates a new SystemProxy instance
func NewSystemProxy() *SystemProxy {
	return &SystemProxy{}
}

// Enable enables the system proxy with the given address
func (sp *SystemProxy) Enable(proxyAddress string) error {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	// Open the Internet Settings registry key
	key, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.ALL_ACCESS)
	if err != nil {
		return fmt.Errorf("failed to open registry: %w", err)
	}
	defer key.Close()

	// Snapshot original settings only on the first transition from unset -> set
	// so re-enabling does not clobber the user's pre-existing proxy configuration.
	if !sp.isSet {
		sp.originalEnabled, _, _ = key.GetIntegerValue("ProxyEnable")
		origServer, _, srvErr := key.GetStringValue("ProxyServer")
		sp.originalServer = origServer
		sp.hadOriginalServer = srvErr == nil
		origOverride, _, ovrErr := key.GetStringValue("ProxyOverride")
		sp.originalOverride = origOverride
		sp.hadOriginalOverride = ovrErr == nil
	}

	rollbackRegistry := func() {
		_ = key.SetDWordValue("ProxyEnable", uint32(sp.originalEnabled))
		if sp.hadOriginalServer {
			_ = key.SetStringValue("ProxyServer", sp.originalServer)
		} else {
			_ = key.DeleteValue("ProxyServer")
		}
		if sp.hadOriginalOverride {
			_ = key.SetStringValue("ProxyOverride", sp.originalOverride)
		} else {
			_ = key.DeleteValue("ProxyOverride")
		}
		sp.notifyProxyChange()
	}

	// Set Server & Override before flipping ProxyEnable to 1 so clients never see a half-configured proxy.
	if err := key.SetStringValue("ProxyServer", proxyAddress); err != nil {
		rollbackRegistry()
		return fmt.Errorf("failed to set proxy server: %w", err)
	}

	// Set bypass list (localhost should not go through proxy)
	if err := key.SetStringValue("ProxyOverride", "localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;192.168.*;<local>"); err != nil {
		rollbackRegistry()
		return fmt.Errorf("failed to set proxy override: %w", err)
	}

	if err := key.SetDWordValue("ProxyEnable", 1); err != nil {
		rollbackRegistry()
		return fmt.Errorf("failed to enable proxy: %w", err)
	}

	sp.isSet = true
	sp.currentProxy = proxyAddress

	// Notify the system of the change
	sp.notifyProxyChange()

	return nil
}

// Disable disables the system proxy and restores original settings when EasyDownload enabled it.
func (sp *SystemProxy) Disable() error {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	// Do not clobber unrelated system proxy configurations if we never enabled ours.
	if !sp.isSet {
		return nil
	}

	key, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.ALL_ACCESS)
	if err != nil {
		return fmt.Errorf("failed to open registry: %w", err)
	}
	defer key.Close()

	if err := key.SetDWordValue("ProxyEnable", uint32(sp.originalEnabled)); err != nil {
		return fmt.Errorf("failed to restore proxy enable: %w", err)
	}

	if sp.hadOriginalServer {
		if err := key.SetStringValue("ProxyServer", sp.originalServer); err != nil {
			return fmt.Errorf("failed to restore proxy server: %w", err)
		}
	} else {
		_ = key.DeleteValue("ProxyServer")
	}

	if sp.hadOriginalOverride {
		if err := key.SetStringValue("ProxyOverride", sp.originalOverride); err != nil {
			return fmt.Errorf("failed to restore proxy override: %w", err)
		}
	} else {
		_ = key.DeleteValue("ProxyOverride")
	}

	sp.isSet = false
	sp.currentProxy = ""

	// Notify the system of the change
	sp.notifyProxyChange()

	return nil
}

// IsEnabled checks if system proxy is currently enabled
func (sp *SystemProxy) IsEnabled() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()

	enabled, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil {
		return false
	}

	return enabled == 1
}

// GetCurrentProxy returns the current system proxy address
func (sp *SystemProxy) GetCurrentProxy() string {
	key, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()

	server, _, _ := key.GetStringValue("ProxyServer")
	return server
}

// notifyProxyChange notifies Windows WinINet (WebView/WeChat) and WinHTTP
// immediately after registry proxy updates.
func (sp *SystemProxy) notifyProxyChange() {
	if procInternetSetOption.Find() == nil {
		_, _, _ = procInternetSetOption.Call(0, internetOptionSettingsChanged, 0, 0)
		_, _, _ = procInternetSetOption.Call(0, internetOptionRefresh, 0, 0)
	}

	cmd := exec.Command("netsh", "winhttp", "import", "proxy", "source=ie")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
}
