package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"EasyDownload/internal/updater"

	"github.com/stretchr/testify/require"
)

func TestUpdateToolEndToEndLifecycle(t *testing.T) {
	// 1. keygen
	var out, errBuf bytes.Buffer
	require.NoError(t, run([]string{"keygen", "--json"}, &out, &errBuf))
	var keys struct {
		PrivateKey string `json:"privateKey"`
		PublicKey  string `json:"publicKey"`
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &keys))
	require.NotEmpty(t, keys.PrivateKey)
	require.NotEmpty(t, keys.PublicKey)

	// 2. pubkey derivation & expected match
	out.Reset()
	require.NoError(t, run([]string{"pubkey", "--key", keys.PrivateKey, "--expected", keys.PublicKey}, &out, &errBuf))
	require.Equal(t, keys.PublicKey, strings.TrimSpace(out.String()))

	// Mismatched expected pubkey must fail.
	out.Reset()
	require.Error(t, run([]string{"pubkey", "--key", keys.PrivateKey, "--expected", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}, &out, &errBuf))

	// 3. manifest generation
	assetsDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(assetsDir, "EasyDownload-macos-universal.zip"), []byte("mac-zip-payload"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(assetsDir, "EasyDownload-macos-universal.dmg"), []byte("mac-dmg-payload"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(assetsDir, "EasyDownload-windows-amd64-setup.exe"), []byte("win-setup-payload"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(assetsDir, "EasyDownload-windows-amd64.zip"), []byte("win-zip-payload"), 0644))

	notesPath := filepath.Join(t.TempDir(), "release-notes.md")
	require.NoError(t, os.WriteFile(notesPath, []byte("## Added\n- Installer & auto-update\n"), 0644))

	out.Reset()
	require.NoError(t, run([]string{
		"manifest",
		"--tag", "v2.1.0",
		"--assets-dir", assetsDir,
		"--notes-file", notesPath,
	}, &out, &errBuf))

	manifestPath := filepath.Join(assetsDir, "latest.json")
	checksumsPath := filepath.Join(assetsDir, "SHA256SUMS.txt")
	require.FileExists(t, manifestPath)
	require.FileExists(t, checksumsPath)

	rawManifest, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	parsed, err := updater.ParseAndValidateManifest(rawManifest, false)
	require.NoError(t, err)
	require.Equal(t, "2.1.0", parsed.Version)
	require.Equal(t, "v2.1.0", parsed.Tag)
	require.Len(t, parsed.Assets, 4)
	require.Contains(t, parsed.ReleaseNotes, "Installer & auto-update")

	checksumsRaw, err := os.ReadFile(checksumsPath)
	require.NoError(t, err)
	require.Contains(t, string(checksumsRaw), "EasyDownload-windows-amd64-setup.exe")
	require.Contains(t, string(checksumsRaw), "EasyDownload-macos-universal.dmg")

	// 4. sign & verify
	out.Reset()
	require.NoError(t, run([]string{"sign", "--in", manifestPath, "--key", keys.PrivateKey}, &out, &errBuf))
	sigPath := manifestPath + ".sig"
	require.FileExists(t, sigPath)

	out.Reset()
	require.NoError(t, run([]string{"verify", "--in", manifestPath, "--sig", sigPath, "--pubkey", keys.PublicKey}, &out, &errBuf))
	require.Contains(t, out.String(), "verified")

	// Tampering manifest invalidates signature.
	tampered := bytes.Replace(rawManifest, []byte("2.1.0"), []byte("2.1.1"), 1)
	tamperedPath := filepath.Join(assetsDir, "tampered.json")
	require.NoError(t, os.WriteFile(tamperedPath, tampered, 0644))
	require.Error(t, run([]string{"verify", "--in", tamperedPath, "--sig", sigPath, "--pubkey", keys.PublicKey}, &out, &errBuf))
}
