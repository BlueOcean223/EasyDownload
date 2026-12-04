//go:build windows

package fetch

import (
	"errors"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

func extendedWindowsPath(p string) string {
	clean := filepath.Clean(p)
	if strings.HasPrefix(clean, `\\?\`) || len(clean) < 240 {
		return clean
	}
	abs, err := filepath.Abs(clean)
	if err != nil {
		return clean
	}
	if strings.HasPrefix(abs, `\\?\`) {
		return abs
	}
	if strings.HasPrefix(abs, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(abs, `\\`)
	}
	return `\\?\` + abs
}

func isTransientWindowsReplaceErr(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

func atomicReplace(source, target string) error {
	sourcePtr, err := windows.UTF16PtrFromString(extendedWindowsPath(source))
	if err != nil {
		return err
	}
	targetPtr, err := windows.UTF16PtrFromString(extendedWindowsPath(target))
	if err != nil {
		return err
	}
	flags := uint32(windows.MOVEFILE_REPLACE_EXISTING | windows.MOVEFILE_WRITE_THROUGH)
	backoff := 10 * time.Millisecond
	for attempt := 0; attempt < 5; attempt++ {
		err = windows.MoveFileEx(sourcePtr, targetPtr, flags)
		if err == nil || !isTransientWindowsReplaceErr(err) || attempt == 4 {
			return err
		}
		time.Sleep(backoff)
		backoff *= 2
	}
	return err
}

func syncParentDir(string) error {
	// MoveFileEx with MOVEFILE_WRITE_THROUGH is the durability boundary on
	// Windows. Opening directory handles portably would require broader ACLs.
	return nil
}
