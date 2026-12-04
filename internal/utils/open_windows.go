//go:build windows

package utils

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openFolderPlatform(path string) error {
	return shellExecuteOpen(path)
}

func openFilePlatform(path string) error {
	return shellExecuteOpen(path)
}

func shellExecuteOpen(target string) error {
	verbPtr, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	targetPtr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	ret, _, _ := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(targetPtr)),
		0,
		0,
		uintptr(windows.SW_SHOWNORMAL),
	)
	// ShellExecuteW returns a value > 32 on success.
	if ret <= 32 {
		if msg, ok := shellExecuteWErrorMessage(ret); ok {
			return fmt.Errorf("failed to open %q: %s (ShellExecuteW=%d)", target, msg, ret)
		}
		return fmt.Errorf("failed to open %q (ShellExecuteW=%d)", target, ret)
	}
	return nil
}
