//go:build windows

package douyincli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const windowsInstallerURL = "https://lf-aihub.douyinpic.com/obj/developer/douyin-open-cli/install.ps1"

func (m *Manager) installPlatformCLI(ctx context.Context) (string, error) {
	if path := m.GetPath(); path != "" {
		return path, nil
	}

	tmpDir, err := os.MkdirTemp("", "easydownload-douyin-cli-*")
	if err != nil {
		return "", fmt.Errorf("创建临时安装目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	scriptPath := filepath.Join(tmpDir, "install.ps1")
	if err := downloadInstallerScript(ctx, windowsInstallerURL, scriptPath); err != nil {
		return "", err
	}

	installCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(
		installCtx,
		"powershell.exe",
		"-NoProfile",
		"-ExecutionPolicy", "Bypass",
		"-File", scriptPath,
	)
	applyNoWindow(cmd)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("安装 douyin-open-cli 失败: %s", strings.TrimSpace(string(output)))
	}

	m.SetPath("")
	if path := m.GetPath(); path != "" {
		return path, nil
	}
	return "", fmt.Errorf("douyin-open-cli 安装脚本已执行，但未检测到可执行文件")
}

func downloadInstallerScript(ctx context.Context, rawURL, dest string) error {
	reqCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fmt.Errorf("构造安装脚本请求失败: %w", err)
	}
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载 douyin-open-cli 安装脚本失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载 douyin-open-cli 安装脚本返回异常状态: %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return fmt.Errorf("读取安装脚本失败: %w", err)
	}
	if err := os.WriteFile(dest, data, 0600); err != nil {
		return fmt.Errorf("写入临时安装脚本失败: %w", err)
	}
	return nil
}
