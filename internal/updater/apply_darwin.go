//go:build darwin

package updater

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"EasyDownload/internal/utils"
)

func applyPreparedUpdatePlatform(env InstallEnvironment, stagingBaseDir, downloadedPath, targetVersion string) (bool, error) {
	switch env.Mode {
	case InstallModeMacOSBundle:
		if strings.TrimSpace(env.BundlePath) == "" {
			return false, fmt.Errorf("missing target macOS application bundle path")
		}
		stagingDir := filepath.Join(stagingBaseDir, sanitizeVersionDir(targetVersion))
		_ = os.RemoveAll(stagingDir)
		if err := os.MkdirAll(stagingDir, 0700); err != nil {
			return false, fmt.Errorf("create staging directory: %w", err)
		}

		cmd := exec.Command("/usr/bin/ditto", "-x", "-k", downloadedPath, stagingDir)
		if output, err := cmd.CombinedOutput(); err != nil {
			_ = os.RemoveAll(stagingDir)
			return false, fmt.Errorf("extract macOS update archive: %w (%s)", err, strings.TrimSpace(string(output)))
		}

		stagedApp, err := locateStagedMacApp(stagingDir)
		if err != nil {
			_ = os.RemoveAll(stagingDir)
			return false, err
		}

		helperBin := filepath.Join(stagedApp, "Contents", "MacOS", "EasyDownload")
		helperCmd := exec.Command(
			helperBin,
			"--apply-update",
			"--mode", string(InstallModeMacOSBundle),
			"--pid", strconv.Itoa(os.Getpid()),
			"--source", stagedApp,
			"--target", env.BundlePath,
			"--relaunch",
		)
		helperCmd.Dir = stagingDir
		helperCmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := helperCmd.Start(); err != nil {
			_ = os.RemoveAll(stagingDir)
			return false, fmt.Errorf("start macOS update helper: %w", err)
		}
		return true, nil

	default:
		if err := utils.OpenFile(downloadedPath); err != nil {
			return false, fmt.Errorf("open downloaded update package: %w", err)
		}
		return false, nil
	}
}

func locateStagedMacApp(stagingDir string) (string, error) {
	direct := filepath.Join(stagingDir, "EasyDownload.app")
	if err := validateMacAppBundle(direct); err == nil {
		return direct, nil
	}
	entries, err := os.ReadDir(stagingDir)
	if err != nil {
		return "", fmt.Errorf("read staging directory: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasSuffix(entry.Name(), ".app") {
			candidate := filepath.Join(stagingDir, entry.Name())
			if err := validateMacAppBundle(candidate); err == nil {
				return candidate, nil
			}
		}
	}
	return "", fmt.Errorf("no valid EasyDownload.app bundle found in update archive")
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

func copyBundleDir(src, dst string) error {
	cmd := exec.Command("/usr/bin/ditto", src, dst)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ditto copy bundle: %w (%s)", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func relaunchMacApp(appPath string) error {
	cmd := exec.Command("/usr/bin/open", "-n", appPath, "--args", "--cleanup-update")
	return cmd.Start()
}

func relaunchWindowsExe(string) error {
	return fmt.Errorf("windows executable relaunch is unsupported on darwin")
}
