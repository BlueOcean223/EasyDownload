//go:build windows

package downloader

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/windows"
)

func commitNoReplace(source, destination string) (bool, error) {
	sourcePtr, err := windows.UTF16PtrFromString(extendedWindowsPath(source))
	if err != nil {
		return false, err
	}
	destinationPtr, err := windows.UTF16PtrFromString(extendedWindowsPath(destination))
	if err != nil {
		return false, err
	}
	backoff := 10 * time.Millisecond
	for attempt := 0; attempt < 5; attempt++ {
		err = windows.MoveFileEx(sourcePtr, destinationPtr, windows.MOVEFILE_WRITE_THROUGH)
		if err == nil {
			return true, nil
		}
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS) {
			return false, fmt.Errorf("%w: %s", ErrOutputExists, destination)
		}
		if !isTransientWindowsMoveErr(err) || attempt == 4 {
			return false, fmt.Errorf("publish final file: %w", err)
		}
		time.Sleep(backoff)
		backoff *= 2
	}
	return false, fmt.Errorf("publish final file: %w", err)
}
