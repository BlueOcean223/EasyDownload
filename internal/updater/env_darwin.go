//go:build darwin

package updater

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DetectEnvironment inspects the running macOS executable to determine whether
// EasyDownload can perform an in-place .app bundle swap or must fall back to
// manual DMG installation.
func DetectEnvironment(exePath string) InstallEnvironment {
	env := InstallEnvironment{
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		ExecutablePath: exePath,
		Mode:           InstallModeManual,
	}

	cleaned := strings.TrimSpace(exePath)
	if cleaned == "" {
		env.ManualReason = "无法识别当前应用路径，请使用新版本 DMG 手动安装"
		return env
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && resolved != "" {
		cleaned = resolved
	}
	env.ExecutablePath = cleaned

	bundlePath, ok := resolveMacAppBundle(cleaned)
	if !ok {
		env.InstallDir = filepath.Dir(cleaned)
		env.ManualReason = "当前处于开发或非 .app 应用包运行环境，请使用安装包手动更新"
		return env
	}

	env.BundlePath = bundlePath
	env.InstallDir = filepath.Dir(bundlePath)

	if strings.Contains(bundlePath, "/AppTranslocation/") || strings.HasPrefix(bundlePath, "/Volumes/") {
		env.ManualReason = "应用正在只读镜像或系统临时隔离目录中运行，请先将其移入「应用程序」文件夹，或打开新版本 DMG 手动安装"
		return env
	}

	writable := isDirWritable(env.InstallDir) && isDirWritable(bundlePath)
	env.DirWritable = writable
	if !writable {
		env.ManualReason = "当前应用目录缺少写入权限，将下载新版本 DMG 安装包供您手动替换"
		return env
	}

	env.Mode = InstallModeMacOSBundle
	return env
}

// resolveMacAppBundle extracts "/path/to/EasyDownload.app" from
// "/path/to/EasyDownload.app/Contents/MacOS/EasyDownload".
func resolveMacAppBundle(exePath string) (string, bool) {
	clean := filepath.Clean(exePath)
	macosDir := filepath.Dir(clean)
	if filepath.Base(macosDir) != "MacOS" {
		return "", false
	}
	contentsDir := filepath.Dir(macosDir)
	if filepath.Base(contentsDir) != "Contents" {
		return "", false
	}
	bundleDir := filepath.Dir(contentsDir)
	if !strings.HasSuffix(bundleDir, ".app") {
		return "", false
	}
	info, err := os.Stat(bundleDir)
	if err != nil || !info.IsDir() {
		return "", false
	}
	return bundleDir, true
}
