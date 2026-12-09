//go:build windows

package updater

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"EasyDownload/internal/utils"

	"golang.org/x/sys/windows"
)

var (
	modShell32        = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteW = modShell32.NewProc("ShellExecuteW")
)

func applyPreparedUpdatePlatform(env InstallEnvironment, stagingBaseDir, downloadedPath, targetVersion string) (bool, error) {
	switch env.Mode {
	case InstallModeWindowsNSIS:
		if err := launchNSISInstaller(downloadedPath, env.InstallDir, env.RequiresElevation); err != nil {
			return false, err
		}
		return true, nil

	case InstallModeWindowsPortable:
		stagingDir := filepath.Join(stagingBaseDir, sanitizeVersionDir(targetVersion))
		_ = os.RemoveAll(stagingDir)
		if err := os.MkdirAll(stagingDir, 0700); err != nil {
			return false, fmt.Errorf("create staging directory: %w", err)
		}
		stagedExe := filepath.Join(stagingDir, "EasyDownload.exe")
		if err := extractSingleBinaryFromZip(downloadedPath, "EasyDownload.exe", stagedExe); err != nil {
			_ = os.RemoveAll(stagingDir)
			return false, fmt.Errorf("extract portable binary: %w", err)
		}

		helperCmd := exec.Command(
			stagedExe,
			"--apply-update",
			"--mode", string(InstallModeWindowsPortable),
			"--pid", strconv.Itoa(os.Getpid()),
			"--source", stagedExe,
			"--target", env.ExecutablePath,
			"--relaunch",
		)
		helperCmd.Dir = stagingDir
		helperCmd.SysProcAttr = &syscall.SysProcAttr{
			CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
		}
		if err := helperCmd.Start(); err != nil {
			_ = os.RemoveAll(stagingDir)
			return false, fmt.Errorf("start portable update helper: %w", err)
		}
		return true, nil

	default:
		if err := utils.OpenFile(downloadedPath); err != nil {
			return false, fmt.Errorf("open downloaded update package: %w", err)
		}
		return false, nil
	}
}

func formatNSISSilentArgs(installDir string) (string, error) {
	cleanDir := filepath.Clean(strings.TrimSpace(installDir))
	if cleanDir == "" || !filepath.IsAbs(cleanDir) {
		return "", fmt.Errorf("invalid NSIS install directory: %q", installDir)
	}
	if strings.ContainsAny(cleanDir, "\"\r\n\x00") {
		return "", fmt.Errorf("NSIS install directory contains unsafe characters")
	}
	// Per NSIS specification, /D= MUST be the final argument and MUST NOT be quoted.
	return fmt.Sprintf("/S /RELAUNCH /D=%s", cleanDir), nil
}

func launchNSISInstaller(setupPath, installDir string, elevate bool) error {
	cleanSetup := filepath.Clean(strings.TrimSpace(setupPath))
	if cleanSetup == "" || strings.ContainsAny(cleanSetup, "\"\r\n\x00") {
		return fmt.Errorf("invalid installer path")
	}
	args, err := formatNSISSilentArgs(installDir)
	if err != nil {
		return err
	}

	if elevate {
		return shellExecuteNSIS("runas", cleanSetup, args, filepath.Dir(cleanSetup))
	}

	cmd := exec.Command(cleanSetup)
	cmd.Dir = filepath.Dir(cleanSetup)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:       fmt.Sprintf(`"%s" %s`, cleanSetup, args),
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch NSIS installer: %w", err)
	}
	return nil
}

func shellExecuteNSIS(verb, file, params, dir string) error {
	verbPtr, err := syscall.UTF16PtrFromString(verb)
	if err != nil {
		return err
	}
	filePtr, err := syscall.UTF16PtrFromString(file)
	if err != nil {
		return err
	}
	paramsPtr, err := syscall.UTF16PtrFromString(params)
	if err != nil {
		return err
	}
	dirPtr, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	ret, _, _ := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(filePtr)),
		uintptr(unsafe.Pointer(paramsPtr)),
		uintptr(unsafe.Pointer(dirPtr)),
		windows.SW_SHOWNORMAL,
	)
	if ret <= 32 {
		return fmt.Errorf("launch elevated NSIS installer failed (ShellExecuteW=%d)", ret)
	}
	return nil
}

func waitForPIDExit(pid int, timeout time.Duration) error {
	if pid <= 0 {
		return nil
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		// Process likely already exited.
		return nil
	}
	defer windows.CloseHandle(handle)

	ms := uint32(timeout.Milliseconds())
	if ms == 0 {
		ms = 30000
	}
	event, err := windows.WaitForSingleObject(handle, ms)
	if err != nil {
		return fmt.Errorf("wait for process %d: %w", pid, err)
	}
	if event == uint32(windows.WAIT_TIMEOUT) {
		return fmt.Errorf("timed out waiting for process %d to exit", pid)
	}
	return nil
}

func relaunchWindowsExe(exePath string) error {
	cmd := exec.Command(exePath, "--cleanup-update")
	cmd.Dir = filepath.Dir(exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
	return cmd.Start()
}

func copyBundleDir(string, string) error {
	return fmt.Errorf("macOS bundle copy is unsupported on windows")
}

func relaunchMacApp(string) error {
	return fmt.Errorf("macOS bundle relaunch is unsupported on windows")
}
