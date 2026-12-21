//go:build windows

package proxy

import (
	"EasyDownload/internal/infra/logger"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	internetSettingsRegPath       = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	internetOptionSettingsChanged = 39
	internetOptionRefresh         = 37
	windowsDefaultProxyOverride   = "localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;192.168.*;<local>"
)

var (
	modWininet            = windows.NewLazySystemDLL("wininet.dll")
	procInternetSetOption = modWininet.NewProc("InternetSetOptionW")
)

type windowsProxySnapshot struct {
	Enabled          uint64 `json:"enabled"`
	Server           string `json:"server"`
	HadServer        bool   `json:"hadServer"`
	Override         string `json:"override"`
	HadOverride      bool   `json:"hadOverride"`
	AutoConfigURL    string `json:"autoConfigUrl"`
	HadAutoConfigURL bool   `json:"hadAutoConfigUrl"`
}

// SystemProxy manages Windows system proxy settings via HKCU Internet Settings,
// with AutoConfigURL (PAC) support, coexistence checks, and durable crash recovery.
type SystemProxy struct {
	mu            sync.Mutex
	backupPath    string
	original      windowsProxySnapshot
	currentProxy  string
	currentPACURL string
	isSet         bool
}

// NewSystemProxy creates a new SystemProxy instance without durable backup persistence.
func NewSystemProxy() *SystemProxy {
	return NewSystemProxyWithBackupPath("")
}

// NewSystemProxyWithBackupPath creates a SystemProxy instance that persists pre-change
// Windows registry proxy state to backupPath for crash recovery.
func NewSystemProxyWithBackupPath(backupPath string) *SystemProxy {
	return &SystemProxy{
		backupPath: strings.TrimSpace(backupPath),
	}
}

func readWindowsProxySnapshot(key registry.Key) windowsProxySnapshot {
	enabled, _, _ := key.GetIntegerValue("ProxyEnable")
	server, _, srvErr := key.GetStringValue("ProxyServer")
	override, _, ovrErr := key.GetStringValue("ProxyOverride")
	autoURL, _, pacErr := key.GetStringValue("AutoConfigURL")
	return windowsProxySnapshot{
		Enabled:          enabled,
		Server:           server,
		HadServer:        srvErr == nil,
		Override:         override,
		HadOverride:      ovrErr == nil,
		AutoConfigURL:    autoURL,
		HadAutoConfigURL: pacErr == nil,
	}
}

func sanitizeWindowsSnapshot(snap windowsProxySnapshot, selfProxy, selfPAC string) windowsProxySnapshot {
	if selfProxy != "" && isSameLocalProxyEndpoint(snap.Server, selfProxy) {
		snap.Enabled = 0
		snap.Server = ""
		snap.HadServer = false
	}
	if isSameLocalPACURL(snap.AutoConfigURL, selfProxy, selfPAC) {
		snap.AutoConfigURL = ""
		snap.HadAutoConfigURL = false
	}
	return snap
}

func windowsSnapshotPointsToEasyDownload(snap windowsProxySnapshot, selfProxy, selfPAC string) bool {
	if selfProxy != "" && snap.Enabled == 1 && isSameLocalProxyEndpoint(snap.Server, selfProxy) {
		return true
	}
	if snap.HadAutoConfigURL && isSameLocalPACURL(snap.AutoConfigURL, selfProxy, selfPAC) {
		return true
	}
	return false
}

func restoreWindowsSnapshot(key registry.Key, snap windowsProxySnapshot) error {
	if err := key.SetDWordValue("ProxyEnable", uint32(snap.Enabled)); err != nil {
		return fmt.Errorf("failed to restore proxy enable: %w", err)
	}
	if snap.HadServer {
		if err := key.SetStringValue("ProxyServer", snap.Server); err != nil {
			return fmt.Errorf("failed to restore proxy server: %w", err)
		}
	} else {
		_ = key.DeleteValue("ProxyServer")
	}
	if snap.HadOverride {
		if err := key.SetStringValue("ProxyOverride", snap.Override); err != nil {
			return fmt.Errorf("failed to restore proxy override: %w", err)
		}
	} else {
		_ = key.DeleteValue("ProxyOverride")
	}
	if snap.HadAutoConfigURL {
		if err := key.SetStringValue("AutoConfigURL", snap.AutoConfigURL); err != nil {
			return fmt.Errorf("failed to restore AutoConfigURL: %w", err)
		}
	} else {
		_ = key.DeleteValue("AutoConfigURL")
	}
	return nil
}

// Enable enables the Windows Global system proxy and clears AutoConfigURL while active.
func (sp *SystemProxy) Enable(proxyAddress string) error {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsRegPath, registry.ALL_ACCESS)
	if err != nil {
		return fmt.Errorf("failed to open registry: %w", err)
	}
	defer key.Close()

	prevRec, loadedBackup, backupExists, loadErr := sp.loadBackupRecordLocked()
	hadValidBackup := backupExists && loadErr == nil
	if backupExists && loadErr != nil {
		logger.Warn("Corrupted Windows proxy restore backup at %s (%v); overwriting with fresh snapshot", sp.backupPath, loadErr)
	}

	var baseline windowsProxySnapshot
	switch {
	case sp.isSet:
		baseline = sp.original
	case hadValidBackup:
		baseline = loadedBackup.snapshot
	default:
		baseline = readWindowsProxySnapshot(key)
	}
	baseline = sanitizeWindowsSnapshot(baseline, proxyAddress, "")
	if hadValidBackup {
		baseline = sanitizeWindowsSnapshot(baseline, loadedBackup.selfProxy, loadedBackup.selfPAC)
	}

	wroteBackup := false
	if sp.backupPath != "" {
		if saveErr := sp.saveBackupLocked(ProxyModeGlobal, proxyAddress, "", baseline); saveErr != nil {
			logger.Warn("Failed to persist Windows proxy restore backup: %v", saveErr)
		} else {
			wroteBackup = true
		}
	}

	rollbackRegistry := func() {
		restoreErr := restoreWindowsSnapshot(key, baseline)
		sp.isSet = false
		sp.currentProxy = ""
		sp.currentPACURL = ""
		if restoreErr == nil {
			_ = clearProxyRestoreRecord(sp.backupPath)
		} else if wroteBackup {
			if hadValidBackup && prevRec != nil {
				_ = saveProxyRestoreRecord(sp.backupPath, *prevRec)
			} else {
				_ = clearProxyRestoreRecord(sp.backupPath)
			}
		}
		sp.notifyProxyChange()
	}

	// Remove AutoConfigURL during Global mode so pre-existing PAC scripts do not override ProxyServer.
	_ = key.DeleteValue("AutoConfigURL")

	// Set Server & Override before flipping ProxyEnable to 1 so clients never see a half-configured proxy.
	if err := key.SetStringValue("ProxyServer", proxyAddress); err != nil {
		rollbackRegistry()
		return fmt.Errorf("failed to set proxy server: %w", err)
	}
	if err := key.SetStringValue("ProxyOverride", windowsDefaultProxyOverride); err != nil {
		rollbackRegistry()
		return fmt.Errorf("failed to set proxy override: %w", err)
	}
	if err := key.SetDWordValue("ProxyEnable", 1); err != nil {
		rollbackRegistry()
		return fmt.Errorf("failed to enable proxy: %w", err)
	}

	sp.original = baseline
	sp.isSet = true
	sp.currentProxy = proxyAddress
	sp.currentPACURL = ""

	sp.notifyProxyChange()
	return nil
}

// EnablePAC configures Windows Internet Settings to use EasyDownload's local PAC URL.
func (sp *SystemProxy) EnablePAC(pacURL string) error {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	validatedPAC, err := validateLocalPACURL(pacURL)
	if err != nil {
		return err
	}
	selfProxyAddr := proxyAddrFromPACURL(validatedPAC)

	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsRegPath, registry.ALL_ACCESS)
	if err != nil {
		return fmt.Errorf("failed to open registry: %w", err)
	}
	defer key.Close()

	prevRec, loadedBackup, backupExists, loadErr := sp.loadBackupRecordLocked()
	hadValidBackup := backupExists && loadErr == nil
	if backupExists && loadErr != nil {
		logger.Warn("Corrupted Windows proxy restore backup at %s (%v); overwriting with fresh snapshot", sp.backupPath, loadErr)
	}

	var baseline windowsProxySnapshot
	switch {
	case sp.isSet:
		baseline = sp.original
	case hadValidBackup:
		baseline = loadedBackup.snapshot
	default:
		baseline = readWindowsProxySnapshot(key)
	}
	baseline = sanitizeWindowsSnapshot(baseline, selfProxyAddr, validatedPAC)
	if hadValidBackup {
		baseline = sanitizeWindowsSnapshot(baseline, loadedBackup.selfProxy, loadedBackup.selfPAC)
	}

	wroteBackup := false
	if sp.backupPath != "" {
		if saveErr := sp.saveBackupLocked(ProxyModePAC, selfProxyAddr, validatedPAC, baseline); saveErr != nil {
			logger.Warn("Failed to persist Windows PAC proxy restore backup: %v", saveErr)
		} else {
			wroteBackup = true
		}
	}

	rollbackRegistry := func() {
		restoreErr := restoreWindowsSnapshot(key, baseline)
		sp.isSet = false
		sp.currentProxy = ""
		sp.currentPACURL = ""
		if restoreErr == nil {
			_ = clearProxyRestoreRecord(sp.backupPath)
		} else if wroteBackup {
			if hadValidBackup && prevRec != nil {
				_ = saveProxyRestoreRecord(sp.backupPath, *prevRec)
			} else {
				_ = clearProxyRestoreRecord(sp.backupPath)
			}
		}
		sp.notifyProxyChange()
	}

	if err := key.SetStringValue("AutoConfigURL", validatedPAC); err != nil {
		rollbackRegistry()
		return fmt.Errorf("failed to set AutoConfigURL: %w", err)
	}
	if err := key.SetDWordValue("ProxyEnable", 0); err != nil {
		rollbackRegistry()
		return fmt.Errorf("failed to disable manual proxy for PAC mode: %w", err)
	}

	sp.original = baseline
	sp.isSet = true
	sp.currentProxy = selfProxyAddr
	sp.currentPACURL = validatedPAC

	sp.notifyProxyChange()
	return nil
}

// Disable disables the system proxy and restores original settings (including AutoConfigURL)
// only if Windows still points to EasyDownload's proxy or PAC URL.
func (sp *SystemProxy) Disable() error {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	selfProxy := sp.currentProxy
	selfPAC := sp.currentPACURL
	if !sp.isSet {
		if loaded, ok := sp.loadBackupLocked(); ok {
			sp.original = loaded.snapshot
			sp.isSet = true
			if selfProxy == "" {
				selfProxy = loaded.selfProxy
			}
			if selfPAC == "" {
				selfPAC = loaded.selfPAC
			}
		}
	}

	if !sp.isSet {
		sp.currentProxy = ""
		sp.currentPACURL = ""
		_ = clearProxyRestoreRecord(sp.backupPath)
		return nil
	}

	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsRegPath, registry.ALL_ACCESS)
	if err != nil {
		return fmt.Errorf("failed to open registry: %w", err)
	}
	defer key.Close()

	currentSnap := readWindowsProxySnapshot(key)
	if !windowsSnapshotPointsToEasyDownload(currentSnap, selfProxy, selfPAC) {
		sp.isSet = false
		sp.currentProxy = ""
		sp.currentPACURL = ""
		_ = clearProxyRestoreRecord(sp.backupPath)
		return nil
	}

	if err := restoreWindowsSnapshot(key, sanitizeWindowsSnapshot(sp.original, selfProxy, selfPAC)); err != nil {
		return err
	}

	sp.isSet = false
	sp.currentProxy = ""
	sp.currentPACURL = ""
	_ = clearProxyRestoreRecord(sp.backupPath)

	sp.notifyProxyChange()
	return nil
}

// IsEnabled checks if Windows system proxy currently points to EasyDownload's
// active proxy address or PAC URL.
func (sp *SystemProxy) IsEnabled() bool {
	sp.mu.Lock()
	currentProxy := sp.currentProxy
	currentPAC := sp.currentPACURL
	sp.mu.Unlock()

	if currentProxy == "" && currentPAC == "" {
		return false
	}

	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsRegPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()

	snap := readWindowsProxySnapshot(key)
	return windowsSnapshotPointsToEasyDownload(snap, currentProxy, currentPAC)
}

// GetCurrentProxy returns the current Windows ProxyServer registry value.
func (sp *SystemProxy) GetCurrentProxy() string {
	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsRegPath, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()

	server, _, _ := key.GetStringValue("ProxyServer")
	return server
}

// DetectPreExistingProxy inspects Windows Internet Settings for an active non-EasyDownload
// system proxy and returns a full URL suitable for auto-chaining as an upstream proxy.
func (sp *SystemProxy) DetectPreExistingProxy(selfProxyAddr string) string {
	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsRegPath, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()

	snap := readWindowsProxySnapshot(key)
	if snap.Enabled != 1 || strings.TrimSpace(snap.Server) == "" {
		return ""
	}
	return parseWindowsProxyServerURL(snap.Server, selfProxyAddr)
}

// RecoverStaleProxy checks on startup whether a prior crash left Windows pointing
// at EasyDownload's proxy or PAC URL and restores the saved original settings.
func (sp *SystemProxy) RecoverStaleProxy(selfProxyAddr string) (bool, error) {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	selfProxyAddr = strings.TrimSpace(selfProxyAddr)

	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsRegPath, registry.ALL_ACCESS)
	if err != nil {
		return false, fmt.Errorf("failed to open registry: %w", err)
	}
	defer key.Close()

	currentSnap := readWindowsProxySnapshot(key)

	_, loaded, backupExists, loadErr := sp.loadBackupRecordLocked()
	if backupExists && loadErr != nil {
		logger.Warn("Corrupted Windows proxy restore backup at %s (%v); removing and falling back to direct stale proxy check", sp.backupPath, loadErr)
		_ = clearProxyRestoreRecord(sp.backupPath)
	} else if backupExists && loadErr == nil {
		targetProxy := loaded.selfProxy
		if targetProxy == "" {
			targetProxy = selfProxyAddr
		}
		targetPAC := loaded.selfPAC

		matchesSaved := windowsSnapshotPointsToEasyDownload(currentSnap, targetProxy, targetPAC)
		matchesSelf := selfProxyAddr != "" && windowsSnapshotPointsToEasyDownload(currentSnap, selfProxyAddr, "")
		if !matchesSaved && !matchesSelf {
			_ = clearProxyRestoreRecord(sp.backupPath)
			return false, nil
		}

		restored := sanitizeWindowsSnapshot(loaded.snapshot, targetProxy, targetPAC)
		if selfProxyAddr != "" {
			restored = sanitizeWindowsSnapshot(restored, selfProxyAddr, "")
		}
		if err := restoreWindowsSnapshot(key, restored); err != nil {
			return false, err
		}
		_ = clearProxyRestoreRecord(sp.backupPath)
		sp.notifyProxyChange()
		return true, nil
	}

	if selfProxyAddr == "" {
		return false, nil
	}
	changed := false
	if currentSnap.Enabled == 1 && isSameLocalProxyEndpoint(currentSnap.Server, selfProxyAddr) {
		if err := key.SetDWordValue("ProxyEnable", 0); err != nil {
			return false, fmt.Errorf("failed to disable stale proxy: %w", err)
		}
		changed = true
	}
	if currentSnap.HadAutoConfigURL && isSameLocalPACURL(currentSnap.AutoConfigURL, selfProxyAddr, "") {
		_ = key.DeleteValue("AutoConfigURL")
		changed = true
	}
	if changed {
		sp.notifyProxyChange()
	}
	return changed, nil
}

type loadedWindowsBackup struct {
	selfProxy string
	selfPAC   string
	snapshot  windowsProxySnapshot
}

func (sp *SystemProxy) saveBackupLocked(mode, selfProxy, selfPAC string, snap windowsProxySnapshot) error {
	if sp.backupPath == "" {
		return nil
	}
	rawState, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	return saveProxyRestoreRecord(sp.backupPath, proxyRestoreRecord{
		Version:   proxyRestoreSchemaVersion,
		Mode:      mode,
		SelfProxy: selfProxy,
		SelfPAC:   selfPAC,
		State:     rawState,
	})
}

func (sp *SystemProxy) loadBackupRecordLocked() (*proxyRestoreRecord, loadedWindowsBackup, bool, error) {
	if sp.backupPath == "" {
		return nil, loadedWindowsBackup{}, false, nil
	}
	rec, exists, err := loadProxyRestoreRecord(sp.backupPath)
	if err != nil {
		return nil, loadedWindowsBackup{}, exists, err
	}
	if !exists || rec == nil {
		return nil, loadedWindowsBackup{}, false, nil
	}
	var snap windowsProxySnapshot
	if err := json.Unmarshal(rec.State, &snap); err != nil {
		return nil, loadedWindowsBackup{}, true, fmt.Errorf("parse windows proxy restore state: %w", err)
	}
	return rec, loadedWindowsBackup{
		selfProxy: rec.SelfProxy,
		selfPAC:   rec.SelfPAC,
		snapshot:  snap,
	}, true, nil
}

func (sp *SystemProxy) loadBackupLocked() (loadedWindowsBackup, bool) {
	_, loaded, exists, err := sp.loadBackupRecordLocked()
	if err != nil || !exists {
		return loadedWindowsBackup{}, false
	}
	return loaded, true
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
