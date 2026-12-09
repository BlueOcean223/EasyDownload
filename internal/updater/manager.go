package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"EasyDownload/internal/utils"
	"EasyDownload/internal/version"
)

// Options configures an updater Manager.
type Options struct {
	CurrentVersion      string
	Repo                string
	PublicKey           string
	AppDataDir          string
	ProxyProvider       ProxyConfigProvider
	Env                 *InstallEnvironment
	ManifestBaseURL     string
	GitHubAPIBaseURL    string
	AllowUnsafeTestURLs bool
	ApplyPlatformFn     func(env InstallEnvironment, stagingBaseDir, downloadedPath, targetVersion string) (bool, error)
	OpenFileFn          func(path string) error
	NowFn               func() time.Time
}

// Manager coordinates update checks, verified package downloads, and platform
// installation handoff.
type Manager struct {
	mu                  sync.Mutex
	currentVersion      string
	repo                string
	publicKey           string
	appDataDir          string
	proxyProvider       ProxyConfigProvider
	env                 InstallEnvironment
	manifestBaseURL     string
	githubAPIBaseURL    string
	allowUnsafeTestURLs bool
	applyPlatformFn     func(env InstallEnvironment, stagingBaseDir, downloadedPath, targetVersion string) (bool, error)
	openFileFn          func(path string) error
	nowFn               func() time.Time

	state           State
	pendingAsset    *ManifestAsset
	pendingVerified bool
	downloadCancel  context.CancelFunc
	onStateChange   func(State)
}

// NewManager creates a new updater Manager with safe production defaults.
func NewManager(opts Options) *Manager {
	currentVer := strings.TrimSpace(opts.CurrentVersion)
	if currentVer == "" {
		currentVer = version.AppVersion()
	}
	repo := strings.Trim(strings.TrimSpace(opts.Repo), "/")
	if repo == "" {
		repo = version.DefaultRepo
	}
	pubKey := strings.TrimSpace(opts.PublicKey)
	if pubKey == "" && !opts.AllowUnsafeTestURLs {
		pubKey = version.EffectiveUpdatePublicKey()
	}
	appDataDir := strings.TrimSpace(opts.AppDataDir)
	if appDataDir == "" {
		appDataDir = utils.GetAppDataDir()
	}

	var env InstallEnvironment
	if opts.Env != nil {
		env = *opts.Env
	} else {
		exe, _ := os.Executable()
		env = DetectEnvironment(exe)
	}

	manifestBase := strings.TrimRight(strings.TrimSpace(opts.ManifestBaseURL), "/")
	if manifestBase == "" {
		manifestBase = fmt.Sprintf("https://github.com/%s/releases/latest/download", repo)
	}
	apiBase := strings.TrimRight(strings.TrimSpace(opts.GitHubAPIBaseURL), "/")
	if apiBase == "" {
		apiBase = fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo)
	}

	applyFn := opts.ApplyPlatformFn
	if applyFn == nil {
		applyFn = applyPreparedUpdatePlatform
	}
	openFn := opts.OpenFileFn
	if openFn == nil {
		openFn = utils.OpenFile
	}
	nowFn := opts.NowFn
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Manager{
		currentVersion:      currentVer,
		repo:                repo,
		publicKey:           pubKey,
		appDataDir:          appDataDir,
		proxyProvider:       opts.ProxyProvider,
		env:                 env,
		manifestBaseURL:     manifestBase,
		githubAPIBaseURL:    apiBase,
		allowUnsafeTestURLs: opts.AllowUnsafeTestURLs,
		applyPlatformFn:     applyFn,
		openFileFn:          openFn,
		nowFn:               nowFn,
		state: State{
			Status:         StatusIdle,
			CurrentVersion: currentVer,
			Revision:       1,
		},
	}
}

// SetOnStateChange registers a callback invoked whenever updater state changes.
func (m *Manager) SetOnStateChange(fn func(State)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onStateChange = fn
}

// State returns a deep copy of the current updater state snapshot.
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneState(m.state)
}

// Check queries GitHub Releases for the latest version, verifies the Ed25519
// manifest signature when a public key is configured, and updates state.
func (m *Manager) Check(ctx context.Context) (State, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	m.mu.Lock()
	switch m.state.Status {
	case StatusChecking, StatusDownloading, StatusVerifying, StatusApplying:
		snap := cloneState(m.state)
		m.mu.Unlock()
		return snap, nil
	}
	m.state.Status = StatusChecking
	m.state.Error = ""
	cb, snap := m.nextSnapshotLocked()
	m.mu.Unlock()
	dispatchState(cb, snap)

	client := NewHTTPClient(m.proxyProvider, 30*time.Second, m.allowUnsafeTestURLs)

	manifestURL := m.manifestBaseURL + "/latest.json"
	rawManifest, statusCode, err := fetchBounded(ctx, client, manifestURL, maxManifestBytes, "application/json")
	if err != nil {
		return m.failCheck(fmt.Sprintf("检查更新失败: %v", err), err)
	}

	checkedAt := m.nowFn().UTC().Format(time.RFC3339)

	// Older releases published before latest.json existed return 404 on latest.json;
	// fall back to the GitHub Releases API for read-only version notice only.
	if statusCode == http.StatusNotFound {
		return m.checkViaGitHubAPIFallback(ctx, client, checkedAt)
	}
	if statusCode != http.StatusOK {
		err := fmt.Errorf("unexpected HTTP status %d fetching latest.json", statusCode)
		return m.failCheck(fmt.Sprintf("检查更新失败: 服务端返回 HTTP %d", statusCode), err)
	}

	manifest, err := ParseAndValidateManifest(rawManifest, m.allowUnsafeTestURLs)
	if err != nil {
		return m.failCheck(fmt.Sprintf("更新清单格式无效: %v", err), err)
	}

	sigVerified := false
	manualReason := ""
	if m.publicKey != "" {
		sigURL := m.manifestBaseURL + "/latest.json.sig"
		rawSig, sigStatus, sigErr := fetchBounded(ctx, client, sigURL, maxSignatureBytes, "text/plain")
		if sigErr != nil {
			return m.failCheck(fmt.Sprintf("获取更新签名失败: %v", sigErr), sigErr)
		}
		if sigStatus != http.StatusOK {
			err := fmt.Errorf("missing manifest signature (HTTP %d)", sigStatus)
			return m.failCheck("更新清单缺少 Ed25519 签名，已拒绝本次更新", err)
		}
		if err := VerifyManifestSignature(rawManifest, string(rawSig), m.publicKey); err != nil {
			return m.failCheck("更新清单签名校验失败，已中止更新", err)
		}
		sigVerified = true
	} else {
		manualReason = "当前构建未配置更新验签公钥，为确保安全暂不支持应用内自动替换，请前往发布页手动下载"
	}

	cmp, err := CompareVersions(manifest.Version, m.currentVersion)
	if err != nil {
		return m.failCheck(fmt.Sprintf("版本号解析失败: %v", err), err)
	}

	if cmp <= 0 {
		m.mu.Lock()
		m.pendingAsset = nil
		m.pendingVerified = false
		m.state.Status = StatusUpToDate
		m.state.Update = nil
		m.state.Progress = nil
		m.state.DownloadedPath = ""
		m.state.Error = ""
		m.state.CheckedAt = checkedAt
		cb, snap := m.nextSnapshotLocked()
		m.mu.Unlock()
		dispatchState(cb, snap)
		return snap, nil
	}

	asset, effectiveMode, assetManualReason := selectAssetForEnvironment(manifest, m.env)
	if manualReason == "" {
		manualReason = assetManualReason
	}
	if !sigVerified {
		effectiveMode = InstallModeManual
	}

	canAutoInstall := sigVerified && asset != nil && effectiveMode != InstallModeManual
	releaseURL := manifest.ReleaseURL
	if releaseURL == "" {
		releaseURL = fmt.Sprintf("https://github.com/%s/releases/tag/%s", m.repo, manifest.Tag)
	}

	info := &UpdateInfo{
		Version:           manifest.Version,
		Tag:               manifest.Tag,
		CurrentVersion:    m.currentVersion,
		PublishedAt:       manifest.PublishedAt,
		ReleaseURL:        releaseURL,
		ReleaseNotes:      manifest.ReleaseNotes,
		CanAutoInstall:    canAutoInstall,
		InstallMode:       effectiveMode,
		SignatureVerified: sigVerified,
		ManualReason:      manualReason,
	}
	if asset != nil {
		info.AssetName = asset.Name
		info.AssetSize = asset.Size
	}

	// Reuse an already downloaded and verified artifact for the exact same version & SHA-256.
	var readyPath string
	if sigVerified && asset != nil {
		candidatePath := m.downloadFilePath(manifest.Version, asset.Name)
		if sum, size, hashErr := ComputeFileSHA256(candidatePath); hashErr == nil && size == asset.Size && strings.EqualFold(sum, asset.SHA256) {
			readyPath = candidatePath
		}
	}

	m.mu.Lock()
	if asset != nil {
		assetCopy := *asset
		m.pendingAsset = &assetCopy
	} else {
		m.pendingAsset = nil
	}
	m.pendingVerified = sigVerified
	m.state.Update = info
	m.state.CheckedAt = checkedAt
	m.state.Error = ""
	if readyPath != "" {
		m.state.Status = StatusReady
		m.state.DownloadedPath = readyPath
		m.state.Progress = &DownloadProgress{
			BytesLoaded: asset.Size,
			BytesTotal:  asset.Size,
			Percent:     100,
		}
	} else {
		m.state.Status = StatusAvailable
		m.state.DownloadedPath = ""
		m.state.Progress = nil
	}
	cb, snap = m.nextSnapshotLocked()
	m.mu.Unlock()
	dispatchState(cb, snap)
	return snap, nil
}

func (m *Manager) checkViaGitHubAPIFallback(ctx context.Context, client *http.Client, checkedAt string) (State, error) {
	raw, statusCode, err := fetchBounded(ctx, client, m.githubAPIBaseURL, maxManifestBytes, "application/vnd.github+json")
	if err != nil {
		return m.failCheck(fmt.Sprintf("检查更新失败: %v", err), err)
	}
	if statusCode != http.StatusOK {
		err := fmt.Errorf("GitHub API returned HTTP %d", statusCode)
		return m.failCheck(fmt.Sprintf("检查更新失败: GitHub 返回 HTTP %d", statusCode), err)
	}
	var release struct {
		TagName     string `json:"tag_name"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
		Body        string `json:"body"`
	}
	if err := json.Unmarshal(raw, &release); err != nil {
		return m.failCheck(fmt.Sprintf("解析发布信息失败: %v", err), err)
	}
	remoteVer := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(release.TagName), "v"), "V")
	cmp, err := CompareVersions(remoteVer, m.currentVersion)
	if err != nil {
		return m.failCheck(fmt.Sprintf("版本号解析失败: %v", err), err)
	}

	m.mu.Lock()
	m.pendingAsset = nil
	m.pendingVerified = false
	m.state.CheckedAt = checkedAt
	m.state.Progress = nil
	m.state.DownloadedPath = ""
	m.state.Error = ""
	if cmp <= 0 {
		m.state.Status = StatusUpToDate
		m.state.Update = nil
	} else {
		releaseURL := strings.TrimSpace(release.HTMLURL)
		if releaseURL == "" {
			releaseURL = fmt.Sprintf("https://github.com/%s/releases/tag/%s", m.repo, release.TagName)
		}
		m.state.Status = StatusAvailable
		m.state.Update = &UpdateInfo{
			Version:           remoteVer,
			Tag:               release.TagName,
			CurrentVersion:    m.currentVersion,
			PublishedAt:       release.PublishedAt,
			ReleaseURL:        releaseURL,
			ReleaseNotes:      strings.TrimSpace(release.Body),
			CanAutoInstall:    false,
			InstallMode:       InstallModeManual,
			SignatureVerified: false,
			ManualReason:      "该发布版本未提供签名更新清单，请前往 GitHub Release 页面手动下载安装",
		}
	}
	cb, snap := m.nextSnapshotLocked()
	m.mu.Unlock()
	dispatchState(cb, snap)
	return snap, nil
}

// Download fetches the selected update package, verifies its exact byte size
// and SHA-256 digest against the signed manifest, and marks it ready to apply.
func (m *Manager) Download(ctx context.Context) (State, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	m.mu.Lock()
	switch m.state.Status {
	case StatusDownloading, StatusVerifying, StatusApplying:
		snap := cloneState(m.state)
		m.mu.Unlock()
		return snap, nil
	case StatusReady:
		snap := cloneState(m.state)
		m.mu.Unlock()
		return snap, nil
	}
	if m.state.Update == nil || m.pendingAsset == nil {
		m.mu.Unlock()
		return m.State(), fmt.Errorf("没有可下载的更新包，请先检查更新")
	}
	if !m.pendingVerified {
		m.mu.Unlock()
		return m.State(), fmt.Errorf("当前更新清单未通过 Ed25519 签名验证，已拒绝自动下载，请前往发布页手动下载")
	}

	asset := *m.pendingAsset
	targetVersion := m.state.Update.Version
	dlCtx, cancel := context.WithCancel(ctx)
	m.downloadCancel = cancel
	m.state.Status = StatusDownloading
	m.state.Error = ""
	m.state.DownloadedPath = ""
	m.state.Progress = &DownloadProgress{
		BytesLoaded: 0,
		BytesTotal:  asset.Size,
		Percent:     0,
		Speed:       0,
	}
	cb, snap := m.nextSnapshotLocked()
	m.mu.Unlock()
	dispatchState(cb, snap)

	defer func() {
		cancel()
		m.mu.Lock()
		m.downloadCancel = nil
		m.mu.Unlock()
	}()

	finalPath := m.downloadFilePath(targetVersion, asset.Name)
	partPath := finalPath + ".part"
	if err := os.MkdirAll(filepath.Dir(finalPath), 0700); err != nil {
		return m.failDownload(fmt.Sprintf("创建更新缓存目录失败: %v", err), err)
	}

	client := NewHTTPClient(m.proxyProvider, 0, m.allowUnsafeTestURLs)
	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, asset.URL, nil)
	if err != nil {
		return m.failDownload(fmt.Sprintf("构造下载请求失败: %v", err), err)
	}
	req.Header.Set("User-Agent", "EasyDownload/"+m.currentVersion)

	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || dlCtx.Err() != nil {
			return m.cancelToAvailable(), nil
		}
		return m.failDownload(fmt.Sprintf("下载更新包失败: %v", err), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("download returned HTTP %d", resp.StatusCode)
		return m.failDownload(fmt.Sprintf("下载更新包失败: 服务端返回 HTTP %d", resp.StatusCode), err)
	}
	if resp.ContentLength > 0 && resp.ContentLength != asset.Size {
		err := fmt.Errorf("content-length %d does not match manifest size %d", resp.ContentLength, asset.Size)
		return m.failDownload("更新包大小与签名清单不一致，已中止下载", err)
	}

	out, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return m.failDownload(fmt.Sprintf("创建临时更新文件失败: %v", err), err)
	}

	hasher := sha256.New()
	writer := io.MultiWriter(out, hasher)
	buf := make([]byte, 64*1024)

	var loaded int64
	lastEmit := time.Now()
	lastSpeedAt := lastEmit
	var lastSpeedBytes int64
	var smoothedSpeed float64

	limitedBody := io.LimitReader(resp.Body, asset.Size+1)
	for {
		n, readErr := limitedBody.Read(buf)
		if n > 0 {
			if _, writeErr := writer.Write(buf[:n]); writeErr != nil {
				_ = out.Close()
				_ = os.Remove(partPath)
				return m.failDownload(fmt.Sprintf("写入更新文件失败: %v", writeErr), writeErr)
			}
			loaded += int64(n)
			if loaded > asset.Size {
				_ = out.Close()
				_ = os.Remove(partPath)
				err := fmt.Errorf("downloaded payload exceeded expected size %d", asset.Size)
				return m.failDownload("更新包体积超出清单声明大小，已中止下载", err)
			}

			now := time.Now()
			if now.Sub(lastEmit) >= 150*time.Millisecond {
				if elapsed := now.Sub(lastSpeedAt).Seconds(); elapsed >= 0.25 {
					inst := float64(loaded-lastSpeedBytes) / elapsed
					if smoothedSpeed == 0 {
						smoothedSpeed = inst
					} else {
						smoothedSpeed = 0.35*inst + 0.65*smoothedSpeed
					}
					lastSpeedAt = now
					lastSpeedBytes = loaded
				}
				percent := float64(loaded) * 100 / float64(asset.Size)
				var progressCB func(State)
				var progressSnap State
				m.mu.Lock()
				if m.state.Status == StatusDownloading {
					m.state.Progress = &DownloadProgress{
						BytesLoaded: loaded,
						BytesTotal:  asset.Size,
						Percent:     percent,
						Speed:       smoothedSpeed,
					}
					progressCB, progressSnap = m.nextSnapshotLocked()
				}
				m.mu.Unlock()
				dispatchState(progressCB, progressSnap)
				lastEmit = now
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = out.Close()
			_ = os.Remove(partPath)
			if errors.Is(readErr, context.Canceled) || dlCtx.Err() != nil {
				return m.cancelToAvailable(), nil
			}
			return m.failDownload(fmt.Sprintf("下载更新包中断: %v", readErr), readErr)
		}
	}

	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(partPath)
		return m.failDownload(fmt.Sprintf("刷盘更新文件失败: %v", err), err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(partPath)
		return m.failDownload(fmt.Sprintf("关闭更新文件失败: %v", err), err)
	}

	m.mu.Lock()
	m.state.Status = StatusVerifying
	m.state.Progress = &DownloadProgress{
		BytesLoaded: loaded,
		BytesTotal:  asset.Size,
		Percent:     100,
		Speed:       0,
	}
	cb, snap = m.nextSnapshotLocked()
	m.mu.Unlock()
	dispatchState(cb, snap)

	if loaded != asset.Size {
		_ = os.Remove(partPath)
		err := fmt.Errorf("downloaded size %d != expected %d", loaded, asset.Size)
		return m.failDownload("更新包下载不完整，请重试", err)
	}
	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(gotSHA, asset.SHA256) {
		_ = os.Remove(partPath)
		err := fmt.Errorf("sha256 mismatch: got %s want %s", gotSHA, asset.SHA256)
		return m.failDownload("更新包 SHA-256 校验不匹配，文件可能已损坏，已删除", err)
	}

	if err := os.Rename(partPath, finalPath); err != nil {
		_ = os.Remove(partPath)
		return m.failDownload(fmt.Sprintf("保存已校验更新包失败: %v", err), err)
	}

	m.cleanupOldDownloads(targetVersion)

	m.mu.Lock()
	m.state.Status = StatusReady
	m.state.DownloadedPath = finalPath
	m.state.Error = ""
	m.state.Progress = &DownloadProgress{
		BytesLoaded: asset.Size,
		BytesTotal:  asset.Size,
		Percent:     100,
		Speed:       0,
	}
	cb, snap = m.nextSnapshotLocked()
	m.mu.Unlock()
	dispatchState(cb, snap)
	return snap, nil
}

// CancelDownload cancels an active update package download.
func (m *Manager) CancelDownload() State {
	m.mu.Lock()
	cancel := m.downloadCancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return m.State()
}

// Apply re-verifies the downloaded package on disk and hands off installation
// to the platform updater (or opens the verified installer in manual mode).
// When shouldQuit is true, the caller must initiate a clean application shutdown.
func (m *Manager) Apply(ctx context.Context) (shouldQuit bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	m.mu.Lock()
	if m.state.Status != StatusReady || m.state.Update == nil || m.pendingAsset == nil || !m.pendingVerified {
		m.mu.Unlock()
		return false, fmt.Errorf("更新包尚未下载完成或未通过校验")
	}
	downloadedPath := m.state.DownloadedPath
	asset := *m.pendingAsset
	targetVersion := m.state.Update.Version
	effectiveEnv := m.env
	effectiveEnv.Mode = m.state.Update.InstallMode
	m.state.Status = StatusApplying
	m.state.Error = ""
	cb, snap := m.nextSnapshotLocked()
	m.mu.Unlock()
	dispatchState(cb, snap)

	// Re-verify SHA-256 and exact size right before launching/extracting.
	gotSHA, gotSize, hashErr := ComputeFileSHA256(downloadedPath)
	if hashErr != nil {
		m.setReadyOrError(StatusError, fmt.Sprintf("读取已下载更新包失败: %v", hashErr))
		return false, fmt.Errorf("read downloaded update: %w", hashErr)
	}
	if gotSize != asset.Size || !strings.EqualFold(gotSHA, asset.SHA256) {
		_ = os.Remove(downloadedPath)
		m.setReadyOrError(StatusError, "更新包完整性二次校验失败，请重新下载")
		return false, fmt.Errorf("downloaded update integrity check failed before apply")
	}

	stagingBase := filepath.Join(m.appDataDir, "updates", "staging")
	shouldQuit, applyErr := m.applyPlatformFn(effectiveEnv, stagingBase, downloadedPath, targetVersion)
	if applyErr != nil {
		m.setReadyOrError(StatusError, fmt.Sprintf("启动更新安装失败: %v", applyErr))
		return false, applyErr
	}
	if !shouldQuit {
		// Manual installer / DMG was opened externally; keep state Ready so user can reopen if needed.
		m.setReadyOrError(StatusReady, "")
	}
	return shouldQuit, nil
}

// OpenDownloaded opens the verified downloaded installer/archive in the OS default handler.
func (m *Manager) OpenDownloaded() error {
	m.mu.Lock()
	path := m.state.DownloadedPath
	verified := m.pendingVerified
	asset := m.pendingAsset
	m.mu.Unlock()

	if path == "" || !verified || asset == nil {
		return fmt.Errorf("没有已校验的本地更新安装包")
	}
	gotSHA, gotSize, err := ComputeFileSHA256(path)
	if err != nil || gotSize != asset.Size || !strings.EqualFold(gotSHA, asset.SHA256) {
		return fmt.Errorf("本地更新包校验失败，请重新下载")
	}
	return m.openFileFn(path)
}

func selectAssetForEnvironment(m *Manifest, env InstallEnvironment) (*ManifestAsset, InstallMode, string) {
	if m == nil {
		return nil, InstallModeManual, ""
	}
	get := func(key string) *ManifestAsset {
		a, ok := m.Assets[key]
		if !ok {
			return nil
		}
		cp := a
		return &cp
	}

	switch env.OS {
	case "darwin":
		if env.Mode == InstallModeMacOSBundle {
			if a := get(AssetDarwinUniversalZip); a != nil {
				return a, InstallModeMacOSBundle, ""
			}
			if a := get(AssetDarwinUniversalDMG); a != nil {
				return a, InstallModeManual, "当前版本仅提供 macOS DMG 安装包，下载完成后可打开手动拖拽覆盖"
			}
			return nil, InstallModeManual, "当前版本未包含 macOS 安装包"
		}
		if a := get(AssetDarwinUniversalDMG); a != nil {
			return a, InstallModeManual, env.ManualReason
		}
		if a := get(AssetDarwinUniversalZip); a != nil {
			return a, InstallModeManual, env.ManualReason
		}
		return nil, InstallModeManual, env.ManualReason

	case "windows":
		switch env.Mode {
		case InstallModeWindowsNSIS:
			if a := get(AssetWindowsAMD64Setup); a != nil {
				return a, InstallModeWindowsNSIS, ""
			}
			if a := get(AssetWindowsAMD64Zip); a != nil {
				return a, InstallModeManual, "当前版本未提供 Windows 安装程序，请下载便携包手动替换"
			}
			return nil, InstallModeManual, "当前版本未包含 Windows 更新包"
		case InstallModeWindowsPortable:
			if a := get(AssetWindowsAMD64Zip); a != nil {
				return a, InstallModeWindowsPortable, ""
			}
			if a := get(AssetWindowsAMD64Setup); a != nil {
				return a, InstallModeManual, "当前版本仅提供 Windows 安装程序，下载完成后可点击打开安装"
			}
			return nil, InstallModeManual, "当前版本未包含 Windows 更新包"
		default:
			if a := get(AssetWindowsAMD64Setup); a != nil {
				return a, InstallModeManual, env.ManualReason
			}
			if a := get(AssetWindowsAMD64Zip); a != nil {
				return a, InstallModeManual, env.ManualReason
			}
			return nil, InstallModeManual, env.ManualReason
		}

	default:
		return nil, InstallModeManual, env.ManualReason
	}
}

func (m *Manager) downloadFilePath(ver, fileName string) string {
	return filepath.Join(m.appDataDir, "updates", "downloads", sanitizeVersionDir(ver), fileName)
}

func (m *Manager) cleanupOldDownloads(keepVersion string) {
	base := filepath.Join(m.appDataDir, "updates", "downloads")
	keepDir := sanitizeVersionDir(keepVersion)
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.Name() != keepDir {
			_ = os.RemoveAll(filepath.Join(base, entry.Name()))
		}
	}
}

func (m *Manager) failCheck(msg string, err error) (State, error) {
	m.mu.Lock()
	m.state.Status = StatusError
	m.state.Error = msg
	m.state.CheckedAt = m.nowFn().UTC().Format(time.RFC3339)
	cb, snap := m.nextSnapshotLocked()
	m.mu.Unlock()
	dispatchState(cb, snap)
	return snap, err
}

func (m *Manager) failDownload(msg string, err error) (State, error) {
	m.mu.Lock()
	m.state.Status = StatusError
	m.state.Error = msg
	m.state.Progress = nil
	cb, snap := m.nextSnapshotLocked()
	m.mu.Unlock()
	dispatchState(cb, snap)
	return snap, err
}

func (m *Manager) cancelToAvailable() State {
	m.mu.Lock()
	if m.state.Update != nil {
		m.state.Status = StatusAvailable
	} else {
		m.state.Status = StatusIdle
	}
	m.state.Progress = nil
	m.state.Error = ""
	cb, snap := m.nextSnapshotLocked()
	m.mu.Unlock()
	dispatchState(cb, snap)
	return snap
}

func (m *Manager) setReadyOrError(status Status, errMsg string) {
	m.mu.Lock()
	m.state.Status = status
	m.state.Error = errMsg
	if status == StatusError {
		m.state.Progress = nil
	}
	cb, snap := m.nextSnapshotLocked()
	m.mu.Unlock()
	dispatchState(cb, snap)
}

func (m *Manager) nextSnapshotLocked() (func(State), State) {
	m.state.Revision++
	return m.onStateChange, cloneState(m.state)
}

func dispatchState(cb func(State), snap State) {
	if cb != nil {
		cb(snap)
	}
}

func cloneState(s State) State {
	cp := s
	if s.Update != nil {
		u := *s.Update
		cp.Update = &u
	}
	if s.Progress != nil {
		p := *s.Progress
		cp.Progress = &p
	}
	return cp
}

func fetchBounded(ctx context.Context, client *http.Client, rawURL string, maxBytes int64, accept string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	req.Header.Set("User-Agent", "EasyDownload/"+version.AppVersion())

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if int64(len(data)) > maxBytes {
		return nil, resp.StatusCode, fmt.Errorf("response exceeded limit (%d bytes)", maxBytes)
	}
	return data, resp.StatusCode, nil
}
