//go:build windows

package updater

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFormatNSISSilentArgs(t *testing.T) {
	args, err := formatNSISSilentArgs(`C:\Users\Alice\AppData\Local\Programs\EasyDownload`)
	require.NoError(t, err)
	require.Equal(t, `/S /RELAUNCH /D=C:\Users\Alice\AppData\Local\Programs\EasyDownload`, args)

	// Paths with spaces MUST NOT be quoted after /D= per NSIS specification.
	args, err = formatNSISSilentArgs(`C:\Program Files\BlueOcean223\EasyDownload`)
	require.NoError(t, err)
	require.Equal(t, `/S /RELAUNCH /D=C:\Program Files\BlueOcean223\EasyDownload`, args)

	// Reject relative path or quotes.
	_, err = formatNSISSilentArgs(`relative\dir`)
	require.Error(t, err)
	_, err = formatNSISSilentArgs(`C:\Bad"Dir`)
	require.Error(t, err)
}
