//go:build !windows

package utils

import (
	"os/exec"
	"runtime"
)

func openFolderPlatform(path string) error {
	return startAndReapOpenCommand(path)
}

func openFilePlatform(path string) error {
	return startAndReapOpenCommand(path)
}

func startAndReapOpenCommand(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}
