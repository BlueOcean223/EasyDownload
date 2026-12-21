//go:build !windows

package wechat

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func configureBrowserCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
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

	// Send SIGTERM to the entire process group first so renderer/GPU helpers exit cleanly.
	termErr := syscall.Kill(-pid, syscall.SIGTERM)
	if termErr != nil && !errors.Is(termErr, syscall.ESRCH) {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}

	select {
	case <-done:
		return nil
	case <-time.After(800 * time.Millisecond):
	}

	// Escalate to SIGKILL on the whole process group to prevent orphan helpers.
	killErr := syscall.Kill(-pid, syscall.SIGKILL)
	if killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
		if fallbackErr := cmd.Process.Kill(); fallbackErr != nil && !errors.Is(fallbackErr, os.ErrProcessDone) {
			killErr = fallbackErr
		} else {
			killErr = nil
		}
	} else {
		killErr = nil
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	return killErr
}
