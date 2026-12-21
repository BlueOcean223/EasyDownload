//go:build !windows && !darwin

package proxy

// SystemProxy is a no-op implementation for unsupported platforms.
type SystemProxy struct{}

// NewSystemProxy creates a new no-op SystemProxy instance.
func NewSystemProxy() *SystemProxy {
	return NewSystemProxyWithBackupPath("")
}

// NewSystemProxyWithBackupPath creates a new no-op SystemProxy instance.
func NewSystemProxyWithBackupPath(backupPath string) *SystemProxy {
	return &SystemProxy{}
}

// Enable is a no-op on unsupported platforms.
func (sp *SystemProxy) Enable(proxyAddress string) error {
	return nil
}

// EnablePAC is a no-op on unsupported platforms.
func (sp *SystemProxy) EnablePAC(pacURL string) error {
	return nil
}

// Disable is a no-op on unsupported platforms.
func (sp *SystemProxy) Disable() error {
	return nil
}

// IsEnabled always reports false on unsupported platforms.
func (sp *SystemProxy) IsEnabled() bool {
	return false
}

// GetCurrentProxy is unsupported on non-Windows/non-macOS platforms.
func (sp *SystemProxy) GetCurrentProxy() string {
	return ""
}

// DetectPreExistingProxy is unsupported on non-Windows/non-macOS platforms.
func (sp *SystemProxy) DetectPreExistingProxy(selfProxyAddr string) string {
	return ""
}

// RecoverStaleProxy is a no-op on non-Windows/non-macOS platforms.
func (sp *SystemProxy) RecoverStaleProxy(selfProxyAddr string) (bool, error) {
	return false, nil
}
