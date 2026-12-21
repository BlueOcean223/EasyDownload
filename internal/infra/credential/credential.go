package credential

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"EasyDownload/internal/infra/logger"

	"github.com/zalando/go-keyring"
)

const (
	serviceName      = "EasyDownload"
	keyBiliSess      = "bilibili_sessdata"
	keyYuanbaoCookie = "yuanbao_cookie"
	fallbackFileName = ".credentials.enc"
	fallbackDirPerm  = 0700 // Only owner can access
	fallbackFilePerm = 0600 // Only owner can read/write
)

var (
	// ErrKeyringUnavailable indicates system keyring is not available
	ErrKeyringUnavailable = errors.New("system keyring unavailable")
	// ErrInvalidCredential indicates credential format is invalid
	ErrInvalidCredential = errors.New("invalid credential format")

	// Global state for fallback mode
	fallbackMode     bool
	fallbackModeLock sync.RWMutex
)

// credentialStore represents the encrypted credential storage
type credentialStore struct {
	Credentials map[string]string `json:"credentials"`
}

// Store securely stores a credential to system keyring with fallback to encrypted file
func Store(key, value string) error {
	if key == "" || value == "" {
		return ErrInvalidCredential
	}

	// Try system keyring first
	err := keyring.Set(serviceName, key, value)
	if err == nil {
		logger.Debug("Credential [%s] stored securely in system keyring", key)
		return nil
	}

	// Keyring failed, use encrypted file fallback
	logger.Warn("System keyring unavailable (%v), using encrypted file fallback", err)
	setFallbackMode(true)

	if err := storeToEncryptedFile(key, value); err != nil {
		logger.Error("Failed to store credential to encrypted file: %v", err)
		return fmt.Errorf("credential storage failed: %w", err)
	}

	logger.Info("Credential [%s] stored securely in encrypted file", key)
	return nil
}

// Get retrieves a credential from system keyring with fallback to encrypted file
func Get(key string) (string, error) {
	if key == "" {
		return "", ErrInvalidCredential
	}

	// Check if we're in fallback mode
	if isFallbackMode() {
		return getFromEncryptedFile(key)
	}

	// Try system keyring first
	value, err := keyring.Get(serviceName, key)
	if err == nil {
		return value, nil
	}

	// If not found in keyring, it's expected
	if err == keyring.ErrNotFound {
		logger.Debug("Credential [%s] not found in keyring", key)
		// Try fallback file in case it was stored there
		if value, err := getFromEncryptedFile(key); err == nil && value != "" {
			return value, nil
		}
		return "", nil
	}

	// Keyring error, try fallback
	logger.Warn("Keyring error (%v), trying encrypted file fallback", err)
	setFallbackMode(true)
	return getFromEncryptedFile(key)
}

// Delete removes a credential from system keyring and encrypted file
func Delete(key string) error {
	if key == "" {
		return ErrInvalidCredential
	}

	var keyringErr, fileErr error

	// Try to delete from keyring
	keyringErr = keyring.Delete(serviceName, key)
	if keyringErr != nil && keyringErr != keyring.ErrNotFound {
		logger.Warn("Failed to delete from keyring: %v", keyringErr)
	}

	// Also try to delete from encrypted file
	fileErr = deleteFromEncryptedFile(key)
	if fileErr != nil {
		logger.Warn("Failed to delete from encrypted file: %v", fileErr)
	}

	// Success if deleted from at least one location
	if (keyringErr == nil || keyringErr == keyring.ErrNotFound) || fileErr == nil {
		logger.Debug("Credential [%s] deleted", key)
		return nil
	}

	return fmt.Errorf("failed to delete credential from all storages")
}

// StoreBilibiliSessData stores Bilibili SESSDATA securely
func StoreBilibiliSessData(sessData string) error {
	if sessData == "" {
		return ErrInvalidCredential
	}
	return Store(keyBiliSess, sessData)
}

// GetBilibiliSessData retrieves Bilibili SESSDATA from secure storage
func GetBilibiliSessData() (string, error) {
	return Get(keyBiliSess)
}

// DeleteBilibiliSessData removes Bilibili SESSDATA from secure storage
func DeleteBilibiliSessData() error {
	return Delete(keyBiliSess)
}

// HasBilibiliSessData checks if Bilibili SESSDATA exists (without exposing value)
func HasBilibiliSessData() bool {
	value, err := Get(keyBiliSess)
	return err == nil && value != ""
}

// ParseYuanbaoCookieInput validates and normalizes user-supplied Tencent Yuanbao
// cookie input. It accepts:
//   - raw cookie string ("hy_user=...; hy_token=...")
//   - a "Cookie: ..." header line (or multi-line HTTP request headers)
//   - a full "Copy as cURL" command (macOS/Linux bash or Windows cmd, using -H/--header or -b/--cookie)
//
// Only hy_user, hy_token, and optional hy_source (defaulting to "web") are
// retained so unrelated browser cookies are never stored or forwarded.
func ParseYuanbaoCookieInput(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("元宝 Cookie 不能为空，请粘贴 Cookie 或 Copy as cURL")
	}

	cookieSegments := extractYuanbaoCookieSegments(trimmed)
	var hyUser, hyToken, hySource string
	for _, segment := range cookieSegments {
		parts := strings.Split(segment, ";")
		for _, part := range parts {
			part = strings.Trim(part, " \t")
			if part == "" {
				continue
			}
			k, v, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			key := strings.Trim(k, " \t")
			val := strings.Trim(v, " \t")
			switch key {
			case "hy_user", "hy_token", "hy_source":
				if val == "" {
					continue
				}
				if !isValidCookieValue(val) {
					return "", fmt.Errorf("元宝 Cookie 字段 %s 包含非法字符，请重新复制", key)
				}
				switch key {
				case "hy_user":
					hyUser = val
				case "hy_token":
					hyToken = val
				case "hy_source":
					hySource = val
				}
			}
		}
	}

	if hyUser == "" && hyToken == "" {
		return "", errors.New("缺少必需的元宝 Cookie 字段（hy_user 和 hy_token），请从 yuanbao.tencent.com 复制完整 Cookie 或 Copy as cURL")
	}
	if hyUser == "" {
		return "", errors.New("缺少必需的元宝 Cookie 字段 hy_user，请从 yuanbao.tencent.com 复制完整 Cookie 或 Copy as cURL")
	}
	if hyToken == "" {
		return "", errors.New("缺少必需的元宝 Cookie 字段 hy_token，请从 yuanbao.tencent.com 复制完整 Cookie 或 Copy as cURL")
	}
	if hySource == "" {
		hySource = "web"
	}
	return fmt.Sprintf("hy_user=%s; hy_token=%s; hy_source=%s", hyUser, hyToken, hySource), nil
}

// StoreYuanbaoCookie validates, normalizes, and securely stores Tencent Yuanbao
// cookies without logging raw secret values.
func StoreYuanbaoCookie(raw string) error {
	normalized, err := ParseYuanbaoCookieInput(raw)
	if err != nil {
		return err
	}
	return Store(keyYuanbaoCookie, normalized)
}

// GetYuanbaoCookie retrieves the normalized Tencent Yuanbao cookie from secure storage.
func GetYuanbaoCookie() (string, error) {
	return Get(keyYuanbaoCookie)
}

// DeleteYuanbaoCookie removes the stored Tencent Yuanbao cookie from secure storage.
func DeleteYuanbaoCookie() error {
	return Delete(keyYuanbaoCookie)
}

// HasYuanbaoCookie reports whether a Tencent Yuanbao cookie is stored (without exposing its value).
func HasYuanbaoCookie() bool {
	value, err := Get(keyYuanbaoCookie)
	return err == nil && value != ""
}

func isValidCookieValue(val string) bool {
	if val == "" {
		return false
	}
	for i := 0; i < len(val); i++ {
		b := val[i]
		if b <= 0x20 || b >= 0x7f || b == ';' || b == '"' || b == '\\' {
			return false
		}
	}
	return true
}

func extractYuanbaoCookieSegments(input string) []string {
	if isCurlCommand(input) {
		if extracted := extractCookiesFromCurl(input); len(extracted) > 0 {
			return extracted
		}
	}

	// Check for single-line or multi-line HTTP headers containing a Cookie: header.
	lines := strings.Split(strings.ReplaceAll(input, "\r\n", "\n"), "\n")
	var headerValues []string
	for _, line := range lines {
		trimmedLine := strings.TrimSpace(line)
		if val, ok := stripCookieHeaderPrefix(trimmedLine); ok {
			headerValues = append(headerValues, val)
		}
	}
	if len(headerValues) > 0 {
		return headerValues
	}

	return []string{input}
}

func isCurlCommand(input string) bool {
	lower := strings.ToLower(strings.TrimSpace(input))
	return strings.HasPrefix(lower, "curl ") ||
		strings.HasPrefix(lower, "curl\t") ||
		strings.HasPrefix(lower, "curl\n") ||
		strings.HasPrefix(lower, "curl\r") ||
		strings.HasPrefix(lower, "curl.exe ") ||
		strings.HasPrefix(lower, "curl.exe\t")
}

func stripCookieHeaderPrefix(line string) (string, bool) {
	lower := strings.ToLower(line)
	if !strings.HasPrefix(lower, "cookie:") {
		return "", false
	}
	return strings.TrimSpace(line[len("cookie:"):]), true
}

func extractCookiesFromCurl(raw string) []string {
	isWinCmd := strings.Contains(raw, `^"`) || strings.Contains(raw, "^\r\n") || strings.Contains(raw, "^\n")
	normalized := normalizeCurlContinuations(raw, isWinCmd)
	tokens := tokenizeCurlArgs(normalized, isWinCmd)

	var cookies []string
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		switch {
		case tok == "-b" || tok == "--cookie":
			if i+1 < len(tokens) {
				i++
				if val := strings.TrimSpace(tokens[i]); val != "" && strings.Contains(val, "=") {
					cookies = append(cookies, val)
				}
			}
		case strings.HasPrefix(tok, "--cookie="):
			if val := strings.TrimSpace(strings.TrimPrefix(tok, "--cookie=")); val != "" && strings.Contains(val, "=") {
				cookies = append(cookies, val)
			}
		case tok == "-H" || tok == "--header":
			if i+1 < len(tokens) {
				i++
				if val, ok := stripCookieHeaderPrefix(strings.TrimSpace(tokens[i])); ok && val != "" {
					cookies = append(cookies, val)
				}
			}
		case strings.HasPrefix(tok, "--header="):
			hdr := strings.TrimSpace(strings.TrimPrefix(tok, "--header="))
			if val, ok := stripCookieHeaderPrefix(hdr); ok && val != "" {
				cookies = append(cookies, val)
			}
		}
	}
	return cookies
}

func normalizeCurlContinuations(raw string, isWinCmd bool) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	// Unix bash line continuations: \<newline>
	s = strings.ReplaceAll(s, "\\\n", " ")
	// PowerShell line continuations: `<newline>
	s = strings.ReplaceAll(s, "`\n", " ")
	if isWinCmd {
		// Windows cmd line continuations: ^<newline>
		s = strings.ReplaceAll(s, "^\n", " ")
	}
	return s
}

func tokenizeCurlArgs(s string, isWinCmd bool) []string {
	var tokens []string
	var cur strings.Builder
	inToken := false
	quote := byte(0) // 0, '\'', or '"'

	flush := func() {
		if inToken {
			tokens = append(tokens, cur.String())
			cur.Reset()
			inToken = false
		}
	}

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote == 0 {
			if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
				flush()
				continue
			}
			// Handle ANSI-C quoting $'...'
			if ch == '$' && i+1 < len(s) && s[i+1] == '\'' {
				quote = '\''
				inToken = true
				i++
				continue
			}
			// Handle Windows cmd escaped quote ^" as double quote delimiter
			if isWinCmd && ch == '^' && i+1 < len(s) {
				next := s[i+1]
				if next == '"' {
					quote = '"'
					inToken = true
					i++
					continue
				}
				inToken = true
				cur.WriteByte(next)
				i++
				continue
			}
			if ch == '\'' || ch == '"' {
				quote = ch
				inToken = true
				continue
			}
			if ch == '\\' && !isWinCmd && i+1 < len(s) {
				inToken = true
				cur.WriteByte(s[i+1])
				i++
				continue
			}
			inToken = true
			cur.WriteByte(ch)
			continue
		}

		// Inside quoted string
		if quote == '\'' {
			if ch == '\'' {
				quote = 0
				continue
			}
			cur.WriteByte(ch)
			continue
		}

		// Inside double-quoted string
		if isWinCmd && ch == '^' && i+1 < len(s) {
			next := s[i+1]
			if next == '"' {
				quote = 0
				i++
				continue
			}
			cur.WriteByte(next)
			i++
			continue
		}
		if !isWinCmd && ch == '\\' && i+1 < len(s) {
			next := s[i+1]
			if next == '"' || next == '\\' || next == '$' || next == '`' {
				cur.WriteByte(next)
				i++
				continue
			}
		}
		if ch == '"' {
			quote = 0
			continue
		}
		cur.WriteByte(ch)
	}
	flush()
	return tokens
}

// Fallback mode management
func setFallbackMode(enabled bool) {
	fallbackModeLock.Lock()
	defer fallbackModeLock.Unlock()
	fallbackMode = enabled
}

func isFallbackMode() bool {
	fallbackModeLock.RLock()
	defer fallbackModeLock.RUnlock()
	return fallbackMode
}

// getFallbackFilePath returns the path to the encrypted credentials file
func getFallbackFilePath() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get home directory: %w", err)
	}

	credDir := filepath.Join(homeDir, ".easydownload")

	// Ensure directory exists with secure permissions
	if err := os.MkdirAll(credDir, fallbackDirPerm); err != nil {
		return "", fmt.Errorf("failed to create credential directory: %w", err)
	}

	return filepath.Join(credDir, fallbackFileName), nil
}

// deriveEncryptionKey derives an encryption key from machine-specific data
func deriveEncryptionKey() ([]byte, error) {
	// Use hostname as part of the key derivation
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "default-host"
	}

	// Get user home directory as additional entropy
	homeDir, err := os.UserHomeDir()
	if err != nil {
		homeDir = "default-home"
	}

	// Combine machine-specific data
	keyMaterial := fmt.Sprintf("%s:%s:%s", serviceName, hostname, homeDir)

	// Derive 32-byte key using SHA-256
	hash := sha256.Sum256([]byte(keyMaterial))
	return hash[:], nil
}

// encrypt encrypts plaintext using AES-256-GCM
func encrypt(plaintext string) (string, error) {
	key, err := deriveEncryptionKey()
	if err != nil {
		return "", err
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}

	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

// decrypt decrypts ciphertext using AES-256-GCM
func decrypt(ciphertext string) (string, error) {
	key, err := deriveEncryptionKey()
	if err != nil {
		return "", err
	}

	data, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return "", err
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return "", errors.New("ciphertext too short")
	}

	nonce, ciphertextBytes := data[:nonceSize], data[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertextBytes, nil)
	if err != nil {
		return "", err
	}

	return string(plaintext), nil
}

// loadCredentialStore loads the credential store from encrypted file
func loadCredentialStore() (*credentialStore, error) {
	filePath, err := getFallbackFilePath()
	if err != nil {
		return nil, err
	}

	// Check if file exists
	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		return &credentialStore{Credentials: make(map[string]string)}, nil
	}

	// Read encrypted file
	encryptedData, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read credential file: %w", err)
	}

	// Decrypt
	decryptedData, err := decrypt(string(encryptedData))
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt credentials: %w", err)
	}

	// Parse JSON
	var store credentialStore
	if err := json.Unmarshal([]byte(decryptedData), &store); err != nil {
		return nil, fmt.Errorf("failed to parse credentials: %w", err)
	}

	if store.Credentials == nil {
		store.Credentials = make(map[string]string)
	}

	return &store, nil
}

// saveCredentialStore saves the credential store to encrypted file
func saveCredentialStore(store *credentialStore) error {
	filePath, err := getFallbackFilePath()
	if err != nil {
		return err
	}

	// Marshal to JSON
	jsonData, err := json.Marshal(store)
	if err != nil {
		return fmt.Errorf("failed to marshal credentials: %w", err)
	}

	// Encrypt
	encryptedData, err := encrypt(string(jsonData))
	if err != nil {
		return fmt.Errorf("failed to encrypt credentials: %w", err)
	}

	// Write to file with secure permissions
	if err := os.WriteFile(filePath, []byte(encryptedData), fallbackFilePerm); err != nil {
		return fmt.Errorf("failed to write credential file: %w", err)
	}

	return nil
}

// storeToEncryptedFile stores a credential to encrypted file
func storeToEncryptedFile(key, value string) error {
	store, err := loadCredentialStore()
	if err != nil {
		return err
	}

	store.Credentials[key] = value

	return saveCredentialStore(store)
}

// getFromEncryptedFile retrieves a credential from encrypted file
func getFromEncryptedFile(key string) (string, error) {
	store, err := loadCredentialStore()
	if err != nil {
		// If file doesn't exist or can't be read, return empty
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}

	value, exists := store.Credentials[key]
	if !exists {
		return "", nil
	}

	return value, nil
}

// deleteFromEncryptedFile removes a credential from encrypted file
func deleteFromEncryptedFile(key string) error {
	store, err := loadCredentialStore()
	if err != nil {
		// If file doesn't exist, consider it deleted
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	delete(store.Credentials, key)

	return saveCredentialStore(store)
}
