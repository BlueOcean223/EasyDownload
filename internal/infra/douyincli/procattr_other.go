//go:build !windows

package douyincli

import "os/exec"

func applyNoWindow(cmd *exec.Cmd) {
	// no-op on non-Windows platforms
}
