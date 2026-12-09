//go:build !darwin && !windows

package updater

import (
	"path/filepath"
	"runtime"
	"strings"
)

// DetectEnvironment reports manual update mode on unsupported desktop targets.
func DetectEnvironment(exePath string) InstallEnvironment {
	cleaned := strings.TrimSpace(exePath)
	installDir := ""
	if cleaned != "" {
		installDir = filepath.Dir(cleaned)
	}
	return InstallEnvironment{
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		ExecutablePath: cleaned,
		InstallDir:     installDir,
		Mode:           InstallModeManual,
		ManualReason:   "当前系统暂不支持应用内自动替换，请前往发布页手动下载更新",
	}
}
