//go:build windows

package wechat

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

func configureBrowserCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
	}
}

func terminateBrowserProcessTree(cmd *exec.Cmd, done <-chan struct{}) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return nil
	}

	var killErr error
	killCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	tk := exec.CommandContext(killCtx, "taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	tk.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := tk.Run(); err != nil {
		if fallbackErr := cmd.Process.Kill(); fallbackErr != nil && !errors.Is(fallbackErr, os.ErrProcessDone) {
			killErr = fallbackErr
		}
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	return killErr
}
