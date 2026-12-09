//go:build windows

package updater

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const windowsUninstallRegPath = `Software\Microsoft\Windows\CurrentVersion\Uninstall\BlueOcean223EasyDownload`

// DetectEnvironment inspects the running Windows executable to determine whether
// EasyDownload was installed via NSIS, launched as a portable binary, or must
// fall back to manual installation.
func DetectEnvironment(exePath string) InstallEnvironment {
	env := InstallEnvironment{
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		ExecutablePath: exePath,
		Mode:           InstallModeManual,
	}

	cleaned := strings.TrimSpace(exePath)
	if cleaned == "" {
		env.ManualReason = "无法识别当前程序路径，请使用安装包手动更新"
		return env
	}
	cleaned = filepath.Clean(cleaned)
	env.ExecutablePath = cleaned
	env.InstallDir = filepath.Dir(cleaned)

	lowerPath := strings.ToLower(cleaned)
	if strings.Contains(lowerPath, `\go-build`) || strings.HasSuffix(lowerPath, "-dev.exe") {
		env.ManualReason = "当前处于开发运行环境，请使用安装包手动更新"
		return env
	}

	dirWritable := isDirWritable(env.InstallDir)
	env.DirWritable = dirWritable

	if isNSISInstallation(env.InstallDir) {
		env.Mode = InstallModeWindowsNSIS
		env.RequiresElevation = !dirWritable
		return env
	}

	if dirWritable {
		env.Mode = InstallModeWindowsPortable
		return env
	}

	env.ManualReason = "当前程序目录缺少写入权限，将下载安装程序供您手动更新"
	return env
}

func isNSISInstallation(installDir string) bool {
	if _, err := os.Stat(filepath.Join(installDir, "uninstall.exe")); err == nil {
		return true
	}
	cleanedTarget := strings.ToLower(filepath.Clean(installDir))
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		key, err := registry.OpenKey(root, windowsUninstallRegPath, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if err != nil {
			continue
		}
		loc, _, valErr := key.GetStringValue("InstallLocation")
		_ = key.Close()
		if valErr == nil && strings.ToLower(filepath.Clean(strings.TrimSpace(loc))) == cleanedTarget {
			return true
		}
	}
	return false
}
