//go:build !darwin && !windows

package updater

import (
	"errors"
	"fmt"
	"syscall"
	"time"

	"EasyDownload/internal/utils"
)

func applyPreparedUpdatePlatform(_ InstallEnvironment, _, downloadedPath, _ string) (bool, error) {
	if err := utils.OpenFile(downloadedPath); err != nil {
		return false, fmt.Errorf("open downloaded update package: %w", err)
	}
	return false, nil
}

func waitForPIDExit(pid int, timeout time.Duration) error {
	if pid <= 0 {
		return nil
	}
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for process %d to exit", pid)
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func copyBundleDir(string, string) error {
	return fmt.Errorf("macOS bundle copy is unsupported on this platform")
}

func relaunchMacApp(string) error {
	return fmt.Errorf("macOS bundle relaunch is unsupported on this platform")
}

func relaunchWindowsExe(string) error {
	return fmt.Errorf("windows executable relaunch is unsupported on this platform")
}
