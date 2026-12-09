package updater

import (
	"archive/zip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func generateTestKeypair(t *testing.T) (ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return priv, base64.StdEncoding.EncodeToString(pub)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestSemVerComparison(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2.0.1", "2.0.1", 0},
		{"v2.0.1", "2.0.1", 0},
		{"2.1.0", "2.0.1", 1},
		{"2.0.1", "2.1.0", -1},
		{"2.1.0", "2.1.0-rc.1", 1},
		{"2.1.0-rc.2", "2.1.0-rc.1", 1},
		{"2.1.0-beta.1", "2.1.0-alpha.9", 1},
		{"2.1.0+build1", "2.1.0+build2", 0},
		{"2.10.0", "2.2.0", 1},
	}
	for _, tc := range cases {
		got, err := CompareVersions(tc.a, tc.b)
		require.NoError(t, err, "%s vs %s", tc.a, tc.b)
		require.Equal(t, tc.want, got, "%s vs %s", tc.a, tc.b)
	}

	_, err := ParseSemVer("not-a-version")
	require.Error(t, err)
}

func TestValidateManifestSecurityBoundaries(t *testing.T) {
	validAsset := ManifestAsset{
		Name:   "EasyDownload-macos-universal.zip",
		URL:    "https://github.com/BlueOcean223/EasyDownload/releases/download/v2.1.0/EasyDownload-macos-universal.zip",
		Size:   1024,
		SHA256: strings.Repeat("a", 64),
	}
	base := func() Manifest {
		return Manifest{
			SchemaVersion: ManifestSchemaVersion,
			Version:       "2.1.0",
			Tag:           "v2.1.0",
			ReleaseURL:    "https://github.com/BlueOcean223/EasyDownload/releases/tag/v2.1.0",
			Assets:        map[string]ManifestAsset{AssetDarwinUniversalZip: validAsset},
		}
	}

	m := base()
	require.NoError(t, ValidateManifest(&m, false))

	// Reject HTTP download URL in production mode.
	m = base()
	a := m.Assets[AssetDarwinUniversalZip]
	a.URL = "http://github.com/BlueOcean223/EasyDownload/releases/download/v2.1.0/EasyDownload-macos-universal.zip"
	m.Assets[AssetDarwinUniversalZip] = a
	require.ErrorContains(t, ValidateManifest(&m, false), "must use https")

	// Reject non-allowlisted host.
	m = base()
	a = m.Assets[AssetDarwinUniversalZip]
	a.URL = "https://evil.example.com/EasyDownload-macos-universal.zip"
	m.Assets[AssetDarwinUniversalZip] = a
	require.ErrorContains(t, ValidateManifest(&m, false), "not in allowlist")

	// Reject path traversal filename.
	m = base()
	a = m.Assets[AssetDarwinUniversalZip]
	a.Name = "../evil.zip"
	m.Assets[AssetDarwinUniversalZip] = a
	require.ErrorContains(t, ValidateManifest(&m, false), "path traversal")

	// Reject unknown schema version.
	m = base()
	m.SchemaVersion = 99
	require.ErrorContains(t, ValidateManifest(&m, false), "unsupported manifest schemaVersion")
}

func TestManagerFullSignedUpdateFlow(t *testing.T) {
	priv, pubB64 := generateTestKeypair(t)
	payload := []byte("signed-update-archive-payload-for-easydownload-v2.1.0")
	payloadSum := sha256Hex(payload)

	var srv *httptest.Server
	var manifestBytes []byte
	var sigText string

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(manifestBytes)
		case "/latest.json.sig":
			_, _ = w.Write([]byte(sigText))
		case "/EasyDownload-macos-universal.zip":
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	manifest := Manifest{
		SchemaVersion: ManifestSchemaVersion,
		Version:       "2.1.0",
		Tag:           "v2.1.0",
		PublishedAt:   "2026-12-09T12:00:00Z",
		ReleaseURL:    srv.URL + "/releases/tag/v2.1.0",
		ReleaseNotes:  "## Added\n- Auto update",
		Assets: map[string]ManifestAsset{
			AssetDarwinUniversalZip: {
				Name:   "EasyDownload-macos-universal.zip",
				URL:    srv.URL + "/EasyDownload-macos-universal.zip",
				Size:   int64(len(payload)),
				SHA256: payloadSum,
			},
		},
	}
	var err error
	manifestBytes, err = json.Marshal(manifest)
	require.NoError(t, err)
	sigText = SignManifest(manifestBytes, priv)

	appData := t.TempDir()
	applied := false
	var appliedPath string
	mgr := NewManager(Options{
		CurrentVersion:      "2.0.1",
		PublicKey:           pubB64,
		AppDataDir:          appData,
		ManifestBaseURL:     srv.URL,
		AllowUnsafeTestURLs: true,
		Env: &InstallEnvironment{
			OS:          "darwin",
			Arch:        "arm64",
			BundlePath:  "/Applications/EasyDownload.app",
			InstallDir:  "/Applications",
			Mode:        InstallModeMacOSBundle,
			DirWritable: true,
		},
		ApplyPlatformFn: func(env InstallEnvironment, stagingBaseDir, downloadedPath, targetVersion string) (bool, error) {
			applied = true
			appliedPath = downloadedPath
			require.Equal(t, InstallModeMacOSBundle, env.Mode)
			require.Equal(t, "2.1.0", targetVersion)
			return true, nil
		},
	})

	var events []Status
	mgr.SetOnStateChange(func(s State) {
		events = append(events, s.Status)
	})

	// 1. Check
	state, err := mgr.Check(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusAvailable, state.Status)
	require.NotNil(t, state.Update)
	require.True(t, state.Update.SignatureVerified)
	require.True(t, state.Update.CanAutoInstall)
	require.Equal(t, InstallModeMacOSBundle, state.Update.InstallMode)

	// 2. Download
	state, err = mgr.Download(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusReady, state.Status)
	require.FileExists(t, state.DownloadedPath)

	// 3. Re-checking detects cached verified file and jumps directly to Ready.
	mgr2 := NewManager(Options{
		CurrentVersion:      "2.0.1",
		PublicKey:           pubB64,
		AppDataDir:          appData,
		ManifestBaseURL:     srv.URL,
		AllowUnsafeTestURLs: true,
		Env: &InstallEnvironment{
			OS:          "darwin",
			Arch:        "arm64",
			BundlePath:  "/Applications/EasyDownload.app",
			InstallDir:  "/Applications",
			Mode:        InstallModeMacOSBundle,
			DirWritable: true,
		},
	})
	state2, err := mgr2.Check(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusReady, state2.Status)
	require.Equal(t, state.DownloadedPath, state2.DownloadedPath)

	// 4. Apply
	shouldQuit, err := mgr.Apply(context.Background())
	require.NoError(t, err)
	require.True(t, shouldQuit)
	require.True(t, applied)
	require.Equal(t, state.DownloadedPath, appliedPath)
	require.Equal(t, StatusApplying, mgr.State().Status)
	require.Contains(t, events, StatusChecking)
	require.Contains(t, events, StatusAvailable)
	require.Contains(t, events, StatusDownloading)
	require.Contains(t, events, StatusVerifying)
	require.Contains(t, events, StatusReady)
	require.Contains(t, events, StatusApplying)
}

func TestManagerRejectsForgedSignatureAndTamperedAsset(t *testing.T) {
	priv, pubB64 := generateTestKeypair(t)
	_, wrongPubB64 := generateTestKeypair(t)

	goodPayload := []byte("real-payload")
	badPayload := []byte("evil-payload") // same size, different hash

	var srv *httptest.Server
	var manifestBytes []byte
	var sigText string
	serveBadPayload := false

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_, _ = w.Write(manifestBytes)
		case "/latest.json.sig":
			_, _ = w.Write([]byte(sigText))
		case "/EasyDownload-windows-amd64-setup.exe":
			if serveBadPayload {
				_, _ = w.Write(badPayload)
			} else {
				_, _ = w.Write(goodPayload)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	manifest := Manifest{
		SchemaVersion: ManifestSchemaVersion,
		Version:       "2.1.0",
		Tag:           "v2.1.0",
		Assets: map[string]ManifestAsset{
			AssetWindowsAMD64Setup: {
				Name:   "EasyDownload-windows-amd64-setup.exe",
				URL:    srv.URL + "/EasyDownload-windows-amd64-setup.exe",
				Size:   int64(len(goodPayload)),
				SHA256: sha256Hex(goodPayload),
			},
		},
	}
	var err error
	manifestBytes, err = json.Marshal(manifest)
	require.NoError(t, err)
	sigText = SignManifest(manifestBytes, priv)

	// Case 1: Wrong public key must fail-closed on Check.
	mgrWrongKey := NewManager(Options{
		CurrentVersion:      "2.0.1",
		PublicKey:           wrongPubB64,
		AppDataDir:          t.TempDir(),
		ManifestBaseURL:     srv.URL,
		AllowUnsafeTestURLs: true,
		Env:                 &InstallEnvironment{OS: "windows", Mode: InstallModeWindowsNSIS, DirWritable: true},
	})
	st, err := mgrWrongKey.Check(context.Background())
	require.Error(t, err)
	require.Equal(t, StatusError, st.Status)
	require.Contains(t, st.Error, "签名校验失败")

	// Case 2: Valid signature, but tampered download body must be rejected & deleted.
	serveBadPayload = true
	appData := t.TempDir()
	mgrTampered := NewManager(Options{
		CurrentVersion:      "2.0.1",
		PublicKey:           pubB64,
		AppDataDir:          appData,
		ManifestBaseURL:     srv.URL,
		AllowUnsafeTestURLs: true,
		Env:                 &InstallEnvironment{OS: "windows", Mode: InstallModeWindowsNSIS, DirWritable: true},
	})
	_, err = mgrTampered.Check(context.Background())
	require.NoError(t, err)
	st, err = mgrTampered.Download(context.Background())
	require.Error(t, err)
	require.Equal(t, StatusError, st.Status)
	require.Contains(t, st.Error, "SHA-256")
	require.NoFileExists(t, filepath.Join(appData, "updates", "downloads", "2.1.0", "EasyDownload-windows-amd64-setup.exe"))
	require.NoFileExists(t, filepath.Join(appData, "updates", "downloads", "2.1.0", "EasyDownload-windows-amd64-setup.exe.part"))

	// Case 3: Local file tampered after download must fail Apply before executing!
	serveBadPayload = false
	st, err = mgrTampered.Download(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusReady, st.Status)
	require.NoError(t, os.WriteFile(st.DownloadedPath, badPayload, 0600))
	shouldQuit, err := mgrTampered.Apply(context.Background())
	require.Error(t, err)
	require.False(t, shouldQuit)
	require.NoFileExists(t, st.DownloadedPath)
}

func TestManagerCancelDownloadReturnsToAvailable(t *testing.T) {
	priv, pubB64 := generateTestKeypair(t)
	firstChunkSent := make(chan struct{})
	releaseServer := make(chan struct{})

	var srv *httptest.Server
	var manifestBytes []byte
	var sigText string

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_, _ = w.Write(manifestBytes)
		case "/latest.json.sig":
			_, _ = w.Write([]byte(sigText))
		case "/asset.zip":
			w.Header().Set("Content-Length", "1024")
			_, _ = w.Write(make([]byte, 128))
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			close(firstChunkSent)
			select {
			case <-r.Context().Done():
			case <-releaseServer:
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer func() {
		close(releaseServer)
		srv.Close()
	}()

	manifest := Manifest{
		SchemaVersion: ManifestSchemaVersion,
		Version:       "2.2.0",
		Tag:           "v2.2.0",
		Assets: map[string]ManifestAsset{
			AssetDarwinUniversalZip: {
				Name:   "asset.zip",
				URL:    srv.URL + "/asset.zip",
				Size:   1024,
				SHA256: strings.Repeat("b", 64),
			},
		},
	}
	var err error
	manifestBytes, err = json.Marshal(manifest)
	require.NoError(t, err)
	sigText = SignManifest(manifestBytes, priv)

	mgr := NewManager(Options{
		CurrentVersion:      "2.0.1",
		PublicKey:           pubB64,
		AppDataDir:          t.TempDir(),
		ManifestBaseURL:     srv.URL,
		AllowUnsafeTestURLs: true,
		Env:                 &InstallEnvironment{OS: "darwin", Mode: InstallModeMacOSBundle, DirWritable: true},
	})
	_, err = mgr.Check(context.Background())
	require.NoError(t, err)

	done := make(chan State, 1)
	go func() {
		st, _ := mgr.Download(context.Background())
		done <- st
	}()

	<-firstChunkSent
	mgr.CancelDownload()
	finalState := <-done
	require.Equal(t, StatusAvailable, finalState.Status)
}

func TestManagerFallbackWhenManifest404(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/download/latest.json":
			http.NotFound(w, r)
		case "/api/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v2.5.0",
				"html_url":     "https://github.com/BlueOcean223/EasyDownload/releases/tag/v2.5.0",
				"published_at": "2026-12-10T00:00:00Z",
				"body":         "Fallback release notes",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr := NewManager(Options{
		CurrentVersion:      "2.0.1",
		PublicKey:           "",
		AppDataDir:          t.TempDir(),
		ManifestBaseURL:     srv.URL + "/download",
		GitHubAPIBaseURL:    srv.URL + "/api/latest",
		AllowUnsafeTestURLs: true,
		Env:                 &InstallEnvironment{OS: "darwin", Mode: InstallModeMacOSBundle, DirWritable: true},
	})
	st, err := mgr.Check(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusAvailable, st.Status)
	require.NotNil(t, st.Update)
	require.Equal(t, "2.5.0", st.Update.Version)
	require.False(t, st.Update.SignatureVerified)
	require.False(t, st.Update.CanAutoInstall)
	require.Equal(t, InstallModeManual, st.Update.InstallMode)

	// Unsigned fallback must refuse automatic download.
	_, err = mgr.Download(context.Background())
	require.Error(t, err)
}

func TestExtractSingleBinaryFromZipAndRejectZipSlip(t *testing.T) {
	// Good archive
	goodZip := filepath.Join(t.TempDir(), "good.zip")
	f, err := os.Create(goodZip)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	w, err := zw.Create("EasyDownload.exe")
	require.NoError(t, err)
	_, err = w.Write([]byte("MZ-fake-pe-binary"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())

	dest := filepath.Join(t.TempDir(), "EasyDownload.exe")
	require.NoError(t, extractSingleBinaryFromZip(goodZip, "EasyDownload.exe", dest))
	content, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "MZ-fake-pe-binary", string(content))

	// Zip Slip archive
	evilZip := filepath.Join(t.TempDir(), "evil.zip")
	ef, err := os.Create(evilZip)
	require.NoError(t, err)
	ezw := zip.NewWriter(ef)
	ew, err := ezw.Create("../EasyDownload.exe")
	require.NoError(t, err)
	_, err = ew.Write([]byte("evil"))
	require.NoError(t, err)
	require.NoError(t, ezw.Close())
	require.NoError(t, ef.Close())

	err = extractSingleBinaryFromZip(evilZip, "EasyDownload.exe", filepath.Join(t.TempDir(), "out.exe"))
	require.ErrorContains(t, err, "path traversal")
}

func makeFakeMacBundle(t *testing.T, root, versionMarker string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "Contents", "MacOS"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "Contents", "Info.plist"), []byte(versionMarker), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "Contents", "MacOS", "EasyDownload"), []byte("bin-"+versionMarker), 0755))
	return root
}

func TestMacOSBundleSwapAndRollback(t *testing.T) {
	base := t.TempDir()
	target := makeFakeMacBundle(t, filepath.Join(base, "EasyDownload.app"), "2.0.1")
	staged := makeFakeMacBundle(t, filepath.Join(t.TempDir(), "EasyDownload.app"), "2.1.0")

	copyTree := func(src, dst string) error {
		return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(src, path)
			if err != nil {
				return err
			}
			outPath := filepath.Join(dst, rel)
			if info.IsDir() {
				return os.MkdirAll(outPath, info.Mode())
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(outPath, data, info.Mode())
		})
	}

	relaunched := ""
	err := applyMacOSBundleSwap(staged, target, true, copyTree, func(appPath string) error {
		relaunched = appPath
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, target, relaunched)

	plist, err := os.ReadFile(filepath.Join(target, "Contents", "Info.plist"))
	require.NoError(t, err)
	require.Equal(t, "2.1.0", string(plist))

	// Simulated copy failure must leave target completely untouched.
	err = applyMacOSBundleSwap(staged, target, false, func(src, dst string) error {
		return errors.New("disk full")
	}, nil)
	require.Error(t, err)
	plistAfter, err := os.ReadFile(filepath.Join(target, "Contents", "Info.plist"))
	require.NoError(t, err)
	require.Equal(t, "2.1.0", string(plistAfter))
}

func TestWindowsExecutableSwap(t *testing.T) {
	targetDir := t.TempDir()
	targetExe := filepath.Join(targetDir, "EasyDownload.exe")
	require.NoError(t, os.WriteFile(targetExe, []byte("old-binary"), 0755))

	stagedExe := filepath.Join(t.TempDir(), "EasyDownload.exe")
	require.NoError(t, os.WriteFile(stagedExe, []byte("new-binary"), 0755))

	relaunched := ""
	err := applyWindowsExecutableSwap(stagedExe, targetExe, true, func(exePath string) error {
		relaunched = exePath
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, targetExe, relaunched)

	got, err := os.ReadFile(targetExe)
	require.NoError(t, err)
	require.Equal(t, "new-binary", string(got))

	oldBackup, err := os.ReadFile(targetExe + ".old")
	require.NoError(t, err)
	require.Equal(t, "old-binary", string(oldBackup))
}

func TestDetectEnvironmentDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only environment detection test")
	}

	// Writable .app bundle -> macos_bundle
	appDir := makeFakeMacBundle(t, filepath.Join(t.TempDir(), "EasyDownload.app"), "2.0.1")
	env := DetectEnvironment(filepath.Join(appDir, "Contents", "MacOS", "EasyDownload"))
	require.Equal(t, InstallModeMacOSBundle, env.Mode)
	require.True(t, env.DirWritable)

	// Non-bundle binary -> manual
	plainBin := filepath.Join(t.TempDir(), "EasyDownload")
	require.NoError(t, os.WriteFile(plainBin, []byte("dev"), 0755))
	env = DetectEnvironment(plainBin)
	require.Equal(t, InstallModeManual, env.Mode)
	require.NotEmpty(t, env.ManualReason)
}

func TestManagerTimestampAndUpToDate(t *testing.T) {
	priv, pubB64 := generateTestKeypair(t)
	var manifestBytes []byte
	var sigText string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_, _ = w.Write(manifestBytes)
		case "/latest.json.sig":
			_, _ = w.Write([]byte(sigText))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	manifest := Manifest{
		SchemaVersion: ManifestSchemaVersion,
		Version:       "2.0.1",
		Tag:           "v2.0.1",
		Assets: map[string]ManifestAsset{
			AssetDarwinUniversalZip: {
				Name:   "EasyDownload-macos-universal.zip",
				URL:    srv.URL + "/EasyDownload-macos-universal.zip",
				Size:   10,
				SHA256: strings.Repeat("c", 64),
			},
		},
	}
	var err error
	manifestBytes, err = json.Marshal(manifest)
	require.NoError(t, err)
	sigText = SignManifest(manifestBytes, priv)

	fixedNow := time.Date(2026, 12, 9, 12, 30, 0, 0, time.UTC)
	mgr := NewManager(Options{
		CurrentVersion:      "2.0.1",
		PublicKey:           pubB64,
		AppDataDir:          t.TempDir(),
		ManifestBaseURL:     srv.URL,
		AllowUnsafeTestURLs: true,
		NowFn:               func() time.Time { return fixedNow },
	})
	st, err := mgr.Check(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusUpToDate, st.Status)
	require.Nil(t, st.Update)
	require.Equal(t, "2026-12-09T12:30:00Z", st.CheckedAt)
}
