// Package douyincli wraps the official douyin-open-cli binary.
//
// 临时短路说明（有待观察）：抖音官方 douyin-open-cli 在 v1.0.12 版本中移除了
// comment list、comment reply-list、video get、user profile 等核心命令并将默认授权范围收紧至 3 项，
// 桌面端前端与 App 入口已暂时隐藏/短路该功能，本包实现暂予保留以便后续观察官方是否恢复。
package douyincli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultBinaryName  = "douyin-open-cli"
	commentListScope   = "user.video.list.info"
	defaultCmdTimeout  = 45 * time.Second
	maxQRImageReadSize = 4 * 1024 * 1024
)

var (
	// ErrNotInstalled indicates the douyin-open-cli executable could not be found.
	ErrNotInstalled = errors.New("douyin-open-cli 未安装")
	// ErrAuthRequired indicates the user needs to sign in via QR code or re-authorize.
	ErrAuthRequired = errors.New("抖音 CLI 未登录或登录已过期，请扫码授权")
)

// AuthStatus describes CLI availability and authorization state for the UI.
type AuthStatus struct {
	CLIAvailable     bool     `json:"cliAvailable"`
	CLIPath          string   `json:"cliPath,omitempty"`
	LoggedIn         bool     `json:"loggedIn"`
	CommentsReady    bool     `json:"commentsReady"`
	CredentialStatus string   `json:"credentialStatus,omitempty"`
	ExpiresAt        string   `json:"expiresAt,omitempty"`
	OpenID           string   `json:"openId,omitempty"`
	Nickname         string   `json:"nickname,omitempty"`
	Avatar           string   `json:"avatar,omitempty"`
	UniqueID         string   `json:"uniqueId,omitempty"`
	MissingScopes    []string `json:"missingScopes,omitempty"`
}

// QRLoginSession describes a pending (or already logged in) QR login session.
type QRLoginSession struct {
	Status            string `json:"status"`
	LoggedIn          bool   `json:"loggedIn"`
	VerificationURL   string `json:"verificationUrl,omitempty"`
	QRImageDataURL    string `json:"qrImageDataUrl,omitempty"`
	ExpiresAt         string `json:"expiresAt,omitempty"`
	RetryAfterSeconds int    `json:"retryAfterSeconds,omitempty"`
}

// LoginPollResult describes a single poll of `auth login --complete`.
type LoginPollResult struct {
	Status    string `json:"status"`
	LoggedIn  bool   `json:"loggedIn"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	Message   string `json:"message"`
}

// VideoMeta contains basic video metadata retrieved via `video get`.
type VideoMeta struct {
	Title         string
	Cover         string
	AuthorOpenUID string
	CommentCount  int64
}

// RawCommentImage holds watermark-free origin URLs and thumbnail URL from comment image_list.
type RawCommentImage struct {
	URI        string
	Width      int
	Height     int
	ThumbURL   string
	OriginURLs []string
}

// RawComment represents a single parsed Douyin comment or reply. Stickers are intentionally ignored.
type RawComment struct {
	CID           string
	Text          string
	DiggCount     int64
	CreateTime    int64
	UserNickname  string
	UserOpenUID   string
	Images        []RawCommentImage
	InlineReplies []RawComment
}

// CommentPage represents one page returned by `comment list` or `comment reply-list`.
type CommentPage struct {
	Total    int64
	Cursor   int64
	HasMore  bool
	Comments []RawComment
}

// Client abstracts douyin-open-cli calls for testing and loose coupling.
type Client interface {
	IsAvailable() bool
	GetPath() string
	Status(ctx context.Context) (*AuthStatus, error)
	BeginLogin(ctx context.Context) (*QRLoginSession, error)
	CompleteLogin(ctx context.Context) (*LoginPollResult, error)
	Logout(ctx context.Context) error
	GetVideoMeta(ctx context.Context, videoID string) (*VideoMeta, error)
	CommentList(ctx context.Context, videoID string, pageSize int, cursor string) (*CommentPage, error)
	CommentReplyList(ctx context.Context, videoID, commentID string, pageSize int, cursor string) (*CommentPage, error)
}

type commandRunner func(ctx context.Context, binary string, args []string) (stdout, stderr []byte, err error)

type cachedProfile struct {
	openID    string
	nickname  string
	avatar    string
	uniqueID  string
	fetchedAt time.Time
}

// Manager discovers, installs, and invokes the official douyin-open-cli binary.
type Manager struct {
	mu      sync.RWMutex
	cliPath string
	runner  commandRunner
	profile *cachedProfile
}

// NewManager creates a new Manager with default OS execution.
func NewManager() *Manager {
	return &Manager{runner: defaultRunCommand}
}

// SetPath explicitly overrides or clears the cached binary path.
func (m *Manager) SetPath(path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cliPath = strings.TrimSpace(path)
}

// IsAvailable reports whether a usable douyin-open-cli binary is detected.
func (m *Manager) IsAvailable() bool {
	return m.GetPath() != ""
}

// GetPath returns the path to a verified douyin-open-cli executable, or empty if absent.
func (m *Manager) GetPath() string {
	m.mu.RLock()
	cached := m.cliPath
	m.mu.RUnlock()
	if cached != "" {
		if m.verifyBinary(cached) {
			return cached
		}
		m.mu.Lock()
		if m.cliPath == cached {
			m.cliPath = ""
		}
		m.mu.Unlock()
	}

	found := m.findBinary()
	if found != "" {
		m.mu.Lock()
		m.cliPath = found
		m.mu.Unlock()
	}
	return found
}

// EnsureAvailable locates or installs douyin-open-cli via the official installer.
func (m *Manager) EnsureAvailable(ctx context.Context) (string, error) {
	if path := m.GetPath(); path != "" {
		return path, nil
	}
	return m.installPlatformCLI(ctx)
}

func (m *Manager) findBinary() string {
	candidates := make([]string, 0, 8)
	if envPath := strings.TrimSpace(os.Getenv("EASYDOWNLOAD_DOUYIN_CLI")); envPath != "" {
		candidates = append(candidates, envPath)
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates, defaultBinaryName+".exe", defaultBinaryName)
		if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
			candidates = append(candidates, filepath.Join(localAppData, "douyin-open-cli", "bin", "douyin-open-cli.exe"))
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			candidates = append(candidates, filepath.Join(home, ".local", "bin", "douyin-open-cli.exe"))
		}
	} else {
		candidates = append(candidates, defaultBinaryName)
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			candidates = append(candidates, filepath.Join(home, ".local", "bin", defaultBinaryName))
		}
		candidates = append(candidates,
			"/usr/local/bin/"+defaultBinaryName,
			"/opt/homebrew/bin/"+defaultBinaryName,
		)
	}

	for _, candidate := range candidates {
		if resolved, err := exec.LookPath(candidate); err == nil {
			if m.verifyBinary(resolved) {
				return resolved
			}
		}
		if filepath.IsAbs(candidate) && m.verifyBinary(candidate) {
			return candidate
		}
	}
	return ""
}

func (m *Manager) verifyBinary(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	applyNoWindow(cmd)
	return cmd.Run() == nil
}

func defaultRunCommand(ctx context.Context, binary string, args []string) ([]byte, []byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmdCtx, cancel := context.WithTimeout(ctx, defaultCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, binary, args...)
	applyNoWindow(cmd)
	env := os.Environ()
	if os.Getenv("METRICS_LOG_LEVEL") == "" {
		env = append(env, "METRICS_LOG_LEVEL=none")
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func (m *Manager) runJSON(ctx context.Context, args ...string) (map[string]any, error) {
	return m.runJSONWithAttempts(ctx, 3, args...)
}

func (m *Manager) runJSONNoRetry(ctx context.Context, args ...string) (map[string]any, error) {
	return m.runJSONWithAttempts(ctx, 1, args...)
}

func (m *Manager) runJSONWithAttempts(ctx context.Context, maxAttempts int, args ...string) (map[string]any, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	binary := m.GetPath()
	if binary == "" {
		return nil, ErrNotInstalled
	}
	runner := m.runner
	if runner == nil {
		runner = defaultRunCommand
	}
	var lastPayload map[string]any
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		stdout, stderr, err := runner(ctx, binary, args)
		if parsed, ok := ParseCLIJSON(stdout); ok {
			if isTransientCLIPayload(parsed) && attempt < maxAttempts-1 {
				lastPayload = parsed
				if sleepErr := sleepWithContext(ctx, time.Duration(attempt+1)*500*time.Millisecond); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return parsed, nil
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			detail := strings.TrimSpace(string(stderr))
			if detail == "" {
				detail = strings.TrimSpace(string(stdout))
			}
			if detail != "" {
				lastErr = fmt.Errorf("douyin-open-cli 执行失败: %s", detail)
			} else {
				lastErr = fmt.Errorf("douyin-open-cli 执行失败: %w", err)
			}
		} else {
			lastErr = errors.New("douyin-open-cli 未返回有效 JSON")
		}
		if attempt < maxAttempts-1 {
			if sleepErr := sleepWithContext(ctx, time.Duration(attempt+1)*500*time.Millisecond); sleepErr != nil {
				return nil, sleepErr
			}
		}
	}
	if lastPayload != nil {
		return lastPayload, nil
	}
	return nil, lastErr
}

func validateCLIParam(name, value string, required bool) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		if required {
			return "", fmt.Errorf("invalid %s: empty", name)
		}
		return "", nil
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("invalid %s: must not start with '-'", name)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			return "", fmt.Errorf("invalid %s: contains illegal characters", name)
		}
	}
	return trimmed, nil
}

func isTransientCLIPayload(payload map[string]any) bool {
	if boolField(payload, "ok") {
		return false
	}
	errObj := mapField(payload, "error")
	code := stringField(errObj, "code")
	msg := stringField(errObj, "message")
	switch code {
	case "REQUEST_TIMEOUT", "RATE_LIMITED", "TOO_MANY_REQUESTS":
		return true
	case "HTTP_ERROR":
		return strings.Contains(msg, "HTTP 500") ||
			strings.Contains(msg, "HTTP 502") ||
			strings.Contains(msg, "HTTP 503") ||
			strings.Contains(msg, "HTTP 504") ||
			strings.Contains(msg, "HTTP 429")
	default:
		return false
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if ctx == nil {
		time.Sleep(d)
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Status returns CLI availability and Douyin account login state.
func (m *Manager) Status(ctx context.Context) (*AuthStatus, error) {
	binary := m.GetPath()
	if binary == "" {
		return &AuthStatus{CLIAvailable: false}, nil
	}
	payload, err := m.runJSON(ctx, "auth", "status")
	if err != nil {
		return nil, err
	}
	data := mapField(payload, "data")
	loggedIn := boolField(data, "logged_in")
	credStatus := stringField(data, "credential_status")
	expiresAt := stringField(data, "expires_at")
	openID := stringField(data, "open_id")
	missingScopes := stringSliceField(data, "missing_scopes")
	tokenExpired := boolField(data, "token_expired")

	hasCommentScope := true
	for _, s := range missingScopes {
		if s == commentListScope {
			hasCommentScope = false
			break
		}
	}
	commentsReady := loggedIn && hasCommentScope &&
		credStatus != "missing" &&
		credStatus != "credentials_missing" &&
		credStatus != "token_missing" &&
		credStatus != "invalid" &&
		!(tokenExpired && credStatus == "expired")

	status := &AuthStatus{
		CLIAvailable:     true,
		CLIPath:          binary,
		LoggedIn:         loggedIn,
		CommentsReady:    commentsReady,
		CredentialStatus: credStatus,
		ExpiresAt:        expiresAt,
		OpenID:           openID,
		MissingScopes:    missingScopes,
	}
	if loggedIn {
		if nick, avatar, uniqueID, ok := m.resolveUserProfile(ctx, openID); ok {
			status.Nickname = nick
			status.Avatar = avatar
			status.UniqueID = uniqueID
		}
	} else {
		m.clearCachedProfile()
	}
	return status, nil
}

func (m *Manager) clearCachedProfile() {
	m.mu.Lock()
	m.profile = nil
	m.mu.Unlock()
}

func (m *Manager) resolveUserProfile(ctx context.Context, openID string) (nickname, avatar, uniqueID string, ok bool) {
	m.mu.RLock()
	cached := m.profile
	m.mu.RUnlock()
	if cached != nil && cached.openID == openID && time.Since(cached.fetchedAt) < 5*time.Minute {
		return cached.nickname, cached.avatar, cached.uniqueID, true
	}

	payload, err := m.runJSON(ctx, "user", "profile")
	if err != nil || !boolField(payload, "ok") {
		return "", "", "", false
	}
	nick, av, uid, parsed := parseUserProfile(payload)
	if !parsed {
		return "", "", "", false
	}
	m.mu.Lock()
	m.profile = &cachedProfile{
		openID:    openID,
		nickname:  nick,
		avatar:    av,
		uniqueID:  uid,
		fetchedAt: time.Now(),
	}
	m.mu.Unlock()
	return nick, av, uid, true
}

func parseUserProfile(payload map[string]any) (nickname, avatar, uniqueID string, ok bool) {
	outer := mapField(payload, "data")
	inner := mapField(outer, "data")
	if inner == nil {
		inner = outer
	}
	ui := mapField(inner, "UserInfo")
	if ui == nil {
		ui = mapField(inner, "user_info")
	}
	if ui == nil {
		return "", "", "", false
	}
	nickname = stringField(ui, "Nickname")
	if nickname == "" {
		nickname = stringField(ui, "nickname")
	}
	uniqueID = stringField(ui, "UniqueId")
	if uniqueID == "" {
		uniqueID = stringField(ui, "ShortId")
	}
	if uniqueID == "" {
		uniqueID = stringField(ui, "unique_id")
	}
	for _, key := range []string{"AvatarThumb", "AvatarMedium", "AvatarLarger", "avatar_thumb"} {
		if thumb := mapField(ui, key); thumb != nil {
			urls := filterHTTPURLs(stringSliceField(thumb, "url_list"))
			if len(urls) == 0 {
				urls = filterHTTPURLs(stringSliceField(thumb, "UrlList"))
			}
			if len(urls) > 0 {
				avatar = urls[0]
				break
			}
		}
	}
	return nickname, avatar, uniqueID, nickname != "" || avatar != "" || uniqueID != ""
}

// BeginLogin starts or reuses a pending QR code login session.
func (m *Manager) BeginLogin(ctx context.Context) (*QRLoginSession, error) {
	payload, err := m.runJSONNoRetry(ctx, "auth", "login", "--begin")
	if err != nil {
		return nil, err
	}
	if err := checkOK(payload, "发起抖音扫码登录失败"); err != nil {
		return nil, err
	}
	data := mapField(payload, "data")
	status := stringField(data, "status")
	if status == "" {
		status = "pending"
	}
	loggedIn := boolField(data, "logged_in") || status == "success"
	session := &QRLoginSession{
		Status:            status,
		LoggedIn:          loggedIn,
		VerificationURL:   stringField(data, "verification_url"),
		ExpiresAt:         stringField(data, "expires_at"),
		RetryAfterSeconds: int(int64Field(data, "retry_after_seconds")),
	}
	if qrPath := stringField(data, "qr_image_path"); qrPath != "" {
		if pngData, readErr := readSmallFile(qrPath, maxQRImageReadSize); readErr == nil && len(pngData) > 0 {
			session.QRImageDataURL = "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngData)
		}
	}
	return session, nil
}

// CompleteLogin checks the pending QR code scan state once.
func (m *Manager) CompleteLogin(ctx context.Context) (*LoginPollResult, error) {
	payload, err := m.runJSON(ctx, "auth", "login", "--complete")
	if err != nil {
		return nil, err
	}
	if !boolField(payload, "ok") {
		errObj := mapField(payload, "error")
		code := stringField(errObj, "code")
		if code == "AUTH_PENDING" || code == "PENDING" {
			return &LoginPollResult{
				Status:   "pending",
				LoggedIn: false,
				Message:  "等待抖音 App 扫码确认",
			}, nil
		}
		if code == "AUTH_EXPIRED" || code == "EXPIRED" {
			return &LoginPollResult{
				Status:   "expired",
				LoggedIn: false,
				Message:  "二维码已过期，请刷新重试",
			}, nil
		}
		return nil, mapCLIError(payload, "检查抖音扫码状态失败")
	}
	data := mapField(payload, "data")
	status := stringField(data, "status")
	if status == "" {
		status = "pending"
	}
	loggedIn := boolField(data, "logged_in") || status == "success"
	msg := "等待抖音 App 扫码确认"
	if loggedIn {
		msg = "登录成功"
	} else if status == "expired" {
		msg = "二维码已过期，请刷新重试"
	}
	return &LoginPollResult{
		Status:    status,
		LoggedIn:  loggedIn,
		ExpiresAt: stringField(data, "expires_at"),
		Message:   msg,
	}, nil
}

// Logout clears the local douyin-open-cli login state.
func (m *Manager) Logout(ctx context.Context) error {
	payload, err := m.runJSONNoRetry(ctx, "auth", "logout")
	if err != nil {
		return err
	}
	if err := checkOK(payload, "退出抖音登录失败"); err != nil {
		return err
	}
	m.clearCachedProfile()
	return nil
}

// GetVideoMeta fetches video title, cover, author OpenUserId, and comment count.
func (m *Manager) GetVideoMeta(ctx context.Context, videoID string) (*VideoMeta, error) {
	videoID, err := validateCLIParam("videoID", videoID, true)
	if err != nil {
		return nil, err
	}
	payload, err := m.runJSON(ctx, "video", "get", "--video-id", videoID)
	if err != nil {
		return nil, err
	}
	if err := checkOK(payload, "获取抖音作品元数据失败"); err != nil {
		return nil, err
	}
	meta := &VideoMeta{}
	outer := mapField(payload, "data")
	inner := mapField(outer, "data")
	videoInfoMap := mapField(inner, "VideoInfo")
	var item map[string]any
	if v, ok := videoInfoMap[videoID].(map[string]any); ok {
		item = mapField(v, "ItemInfo")
	} else {
		for _, v := range videoInfoMap {
			if vm, ok := v.(map[string]any); ok {
				item = mapField(vm, "ItemInfo")
				break
			}
		}
	}
	if item == nil {
		return meta, nil
	}
	base := mapField(item, "BaseInfo")
	for _, key := range []string{"Desc", "Caption", "ItemTitle"} {
		if v := stringField(base, key); v != "" {
			meta.Title = v
			break
		}
	}
	meta.AuthorOpenUID = stringField(base, "OpenUserId")
	cover := mapField(mapField(item, "VideoInfo"), "Cover")
	if urls := stringSliceField(cover, "UrlList"); len(urls) > 0 {
		meta.Cover = urls[0]
	}
	stats := mapField(item, "StatisticsInfo")
	meta.CommentCount = int64Field(stats, "CommentCountI64")
	return meta, nil
}

// CommentList fetches one page of top-level comments for a video.
func (m *Manager) CommentList(ctx context.Context, videoID string, pageSize int, cursor string) (*CommentPage, error) {
	videoID, err := validateCLIParam("videoID", videoID, true)
	if err != nil {
		return nil, err
	}
	if pageSize <= 0 || pageSize > 50 {
		pageSize = 50
	}
	cursor, err = validateCLIParam("cursor", cursor, false)
	if err != nil {
		return nil, err
	}
	if cursor == "" {
		cursor = "0"
	}
	payload, err := m.runJSON(
		ctx,
		"comment", "list",
		"--video-id", videoID,
		"--page-size", strconv.Itoa(pageSize),
		"--page-token", cursor,
	)
	if err != nil {
		return nil, err
	}
	return parseCommentPage(payload, "获取评论列表失败")
}

// CommentReplyList fetches one page of replies for a parent comment.
func (m *Manager) CommentReplyList(ctx context.Context, videoID, commentID string, pageSize int, cursor string) (*CommentPage, error) {
	videoID, err := validateCLIParam("videoID", videoID, true)
	if err != nil {
		return nil, err
	}
	commentID, err = validateCLIParam("commentID", commentID, true)
	if err != nil {
		return nil, err
	}
	if pageSize <= 0 || pageSize > 50 {
		pageSize = 50
	}
	cursor, err = validateCLIParam("cursor", cursor, false)
	if err != nil {
		return nil, err
	}
	if cursor == "" {
		cursor = "0"
	}
	payload, err := m.runJSON(
		ctx,
		"comment", "reply-list",
		"--video-id", videoID,
		"--comment-id", commentID,
		"--page-size", strconv.Itoa(pageSize),
		"--page-token", cursor,
	)
	if err != nil {
		return nil, err
	}
	return parseCommentPage(payload, "获取楼中楼回复失败")
}

// ParseCLIJSON extracts the JSON object envelope from douyin-open-cli stdout,
// tolerating human QR text lines printed before the final JSON line.
func ParseCLIJSON(stdout []byte) (map[string]any, bool) {
	trimmed := strings.TrimSpace(string(stdout))
	if trimmed == "" {
		return nil, false
	}
	if m, ok := decodeJSONMap(trimmed); ok {
		return m, true
	}
	lines := strings.Split(trimmed, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "{") && strings.HasSuffix(line, "}") {
			if m, ok := decodeJSONMap(line); ok {
				return m, true
			}
		}
	}
	if idx := strings.LastIndex(trimmed, "\n{"); idx >= 0 {
		if m, ok := decodeJSONMap(trimmed[idx+1:]); ok {
			return m, true
		}
	}
	return nil, false
}

func decodeJSONMap(raw string) (map[string]any, bool) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

func checkOK(payload map[string]any, fallback string) error {
	if boolField(payload, "ok") {
		return nil
	}
	return mapCLIError(payload, fallback)
}

func mapCLIError(payload map[string]any, fallback string) error {
	errObj := mapField(payload, "error")
	code := stringField(errObj, "code")
	msg := stringField(errObj, "message")
	switch code {
	case "AUTH_REQUIRED", "AUTH_REFRESH_FAILED", "SCOPE_INSUFFICIENT":
		if msg != "" {
			return fmt.Errorf("%w: %s", ErrAuthRequired, msg)
		}
		return ErrAuthRequired
	}
	if msg != "" {
		return fmt.Errorf("%s: %s", fallback, msg)
	}
	return errors.New(fallback)
}

func parseCommentPage(payload map[string]any, fallback string) (*CommentPage, error) {
	if err := checkOK(payload, fallback); err != nil {
		return nil, err
	}
	outer := mapField(payload, "data")
	var data map[string]any
	if resps, ok := outer["http_responses"].([]any); ok && len(resps) > 0 {
		if first, ok := resps[0].(map[string]any); ok {
			body := mapField(first, "body")
			if errNo := int64Field(body, "err_no"); errNo != 0 {
				errMsg := stringField(body, "err_msg")
				if errMsg == "" {
					errMsg = fmt.Sprintf("错误码 %d", errNo)
				}
				return nil, fmt.Errorf("%s: %s", fallback, errMsg)
			}
			data = mapField(body, "data")
		}
	}
	if data == nil {
		if inner := mapField(outer, "data"); inner != nil {
			data = inner
		} else {
			data = outer
		}
	}
	if data == nil {
		return &CommentPage{}, nil
	}

	page := &CommentPage{
		Total:   int64Field(data, "total"),
		Cursor:  int64Field(data, "cursor"),
		HasMore: boolOrNonZeroField(data, "has_more"),
	}
	if rawList, ok := data["comments"].([]any); ok {
		page.Comments = make([]RawComment, 0, len(rawList))
		for _, item := range rawList {
			if cm, ok := item.(map[string]any); ok {
				if parsed, valid := parseRawComment(cm); valid {
					page.Comments = append(page.Comments, parsed)
				}
			}
		}
	}
	return page, nil
}

func parseRawComment(obj map[string]any) (RawComment, bool) {
	cid := stringOrIntField(obj, "cid")
	if cid == "" {
		return RawComment{}, false
	}
	user := mapField(obj, "user")
	comment := RawComment{
		CID:          cid,
		Text:         stringField(obj, "text"),
		DiggCount:    int64Field(obj, "digg_count"),
		CreateTime:   int64Field(obj, "create_time"),
		UserNickname: stringField(user, "nickname"),
		UserOpenUID:  stringField(user, "open_uid"),
	}
	// Only inspect image_list (strictly ignore stickers).
	if rawImages, ok := obj["image_list"].([]any); ok {
		for _, entry := range rawImages {
			if im, ok := entry.(map[string]any); ok {
				if parsed, valid := parseRawCommentImage(im); valid {
					comment.Images = append(comment.Images, parsed)
				}
			}
		}
	}
	if rawReplies, ok := obj["reply_comment"].([]any); ok {
		for _, entry := range rawReplies {
			if rm, ok := entry.(map[string]any); ok {
				if parsed, valid := parseRawComment(rm); valid {
					comment.InlineReplies = append(comment.InlineReplies, parsed)
				}
			}
		}
	}
	return comment, true
}

func parseRawCommentImage(obj map[string]any) (RawCommentImage, bool) {
	// Always use origin_url for watermark-free full resolution; never use download_url.
	origin := mapField(obj, "origin_url")
	if origin == nil {
		return RawCommentImage{}, false
	}
	urls := PrioritizeImageURLs(filterHTTPURLs(stringSliceField(origin, "url_list")))
	if len(urls) == 0 {
		return RawCommentImage{}, false
	}
	thumb := urls[0]
	if crop := mapField(obj, "crop_url"); crop != nil {
		if cropURLs := PrioritizeImageURLs(filterHTTPURLs(stringSliceField(crop, "url_list"))); len(cropURLs) > 0 {
			thumb = cropURLs[0]
		}
	}
	return RawCommentImage{
		URI:        stringField(origin, "uri"),
		Width:      int(int64Field(origin, "width")),
		Height:     int(int64Field(origin, "height")),
		ThumbURL:   thumb,
		OriginURLs: urls,
	}, true
}

// PrioritizeImageURLs puts standard JPEG/PNG/WebP URLs first while keeping all fallback URLs.
func PrioritizeImageURLs(urls []string) []string {
	preferred := make([]string, 0, len(urls))
	secondary := make([]string, 0, len(urls))
	seen := make(map[string]struct{}, len(urls))
	for _, raw := range urls {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if _, ok := seen[raw]; ok {
			continue
		}
		seen[raw] = struct{}{}
		if isPreferredImageURL(raw) {
			preferred = append(preferred, raw)
		} else {
			secondary = append(secondary, raw)
		}
	}
	return append(preferred, secondary...)
}

func isPreferredImageURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	p := strings.ToLower(u.Path)
	return strings.HasSuffix(p, ".jpeg") ||
		strings.HasSuffix(p, ".jpg") ||
		strings.HasSuffix(p, ".png") ||
		strings.HasSuffix(p, ".webp")
}

func filterHTTPURLs(urls []string) []string {
	out := make([]string, 0, len(urls))
	for _, raw := range urls {
		raw = strings.TrimSpace(raw)
		if strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://") {
			out = append(out, raw)
		}
	}
	return out
}

func readSmallFile(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() || info.Size() <= 0 || info.Size() > maxBytes {
		return nil, fmt.Errorf("invalid file size")
	}
	return os.ReadFile(path)
}

func mapField(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, _ := m[key].(map[string]any)
	return v
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

func stringOrIntField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	switch v := m[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatInt(int64(v), 10)
	case int64:
		return strconv.FormatInt(v, 10)
	default:
		return ""
	}
}

func boolField(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	b, _ := m[key].(bool)
	return b
}

func boolOrNonZeroField(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	switch v := m[key].(type) {
	case bool:
		return v
	case json.Number:
		n, err := v.Int64()
		return err == nil && n != 0
	case float64:
		return v != 0
	case int64:
		return v != 0
	default:
		return false
	}
}

func int64Field(m map[string]any, key string) int64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		if f, err := v.Float64(); err == nil {
			return int64(f)
		}
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return n
		}
	}
	return 0
}

func stringSliceField(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}
