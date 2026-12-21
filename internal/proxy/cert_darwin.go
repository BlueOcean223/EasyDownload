//go:build darwin

package proxy

import (
	"EasyDownload/internal/infra/logger"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	darwinSystemKeychainPath  = "/Library/Keychains/System.keychain"
	darwinVerifySSLTestHost   = "channels.weixin.qq.com"
	darwinUserCanceledErrText = "已取消系统钥匙串授权"
)

var darwinUserHomeDir = os.UserHomeDir

// IsCertInstalled checks whether the generated certificate is trusted by macOS.
func (cm *CertManager) IsCertInstalled() bool {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return cm.isCertInstalledLocked()
}

// CertStatus reports detailed trust, orphan, and trust-domain status on macOS.
func (cm *CertManager) CertStatus() CertStatus {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	installed := cm.isCertInstalledLocked()
	localCert, localErr := cm.loadCertificate()
	localSHA1 := ""
	localCN := easyDownloadCACommonName
	if localErr == nil && localCert != nil {
		sum := sha1.Sum(localCert.Raw)
		localSHA1 = strings.ToUpper(hex.EncodeToString(sum[:]))
		if cn := strings.TrimSpace(localCert.Subject.CommonName); cn != "" {
			localCN = cn
		}
	}

	loginKeychain := resolveDarwinLoginKeychain()
	loginHashes := findDarwinCertSHA1s(loginKeychain, easyDownloadCACommonName)
	if localCN != easyDownloadCACommonName {
		loginHashes = mergeUniqueStrings(loginHashes, findDarwinCertSHA1s(loginKeychain, localCN))
	}
	systemHashes := findDarwinCertSHA1s(darwinSystemKeychainPath, easyDownloadCACommonName)
	if localCN != easyDownloadCACommonName {
		systemHashes = mergeUniqueStrings(systemHashes, findDarwinCertSHA1s(darwinSystemKeychainPath, localCN))
	}

	inLogin := len(loginHashes) > 0 || (localSHA1 != "" && containsString(loginHashes, localSHA1))
	inSystem := len(systemHashes) > 0 || (localSHA1 != "" && containsString(systemHashes, localSHA1))

	trustDomain := ""
	if installed {
		switch {
		case hasDarwinTrustSettings("user", localCN):
			trustDomain = "user"
		case hasDarwinTrustSettings("admin", localCN):
			trustDomain = "admin"
		case inLogin:
			trustDomain = "user"
		case inSystem:
			trustDomain = "admin"
		}
	}

	return CertStatus{
		Installed:   installed,
		HasOrphan:   !installed && (inLogin || inSystem),
		TrustDomain: trustDomain,
		CertPath:    cm.CertPath,
	}
}

func (cm *CertManager) isCertInstalledLocked() bool {
	if _, err := cm.loadCertificate(); err != nil {
		return false
	}

	command := buildDarwinCertTrustCommand(cm.CertPath)
	_, err := darwinRunCommand(command[0], command[1:]...)
	return err == nil
}

func buildDarwinCertTrustCommand(certPath string) []string {
	return []string{"/usr/bin/security", "verify-cert", "-c", certPath, "-p", "basic", "-l", "-L", "-q"}
}

// verifyCertSSLChainLocked signs a short-lived 7-day leaf certificate for
// channels.weixin.qq.com and validates it against macOS SSL trust policy.
// It only falls back to basic CA trust verification if generating or writing
// the ephemeral leaf itself fails unexpectedly; an explicit SSL verification
// failure is always surfaced as an error.
func (cm *CertManager) verifyCertSSLChainLocked() error {
	fallbackBasic := func(stage string, cause error) error {
		logger.Warn("Falling back to basic CA trust verification (%s failed): %v", stage, cause)
		if cm.isCertInstalledLocked() {
			return nil
		}
		return fmt.Errorf("证书已写入但系统信任校验未通过，请在钥匙串访问中确认已信任 EasyDownload Root CA")
	}

	caCert, caKey, err := cm.loadCACertLocked()
	if err != nil {
		return fallbackBasic("load CA cert", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fallbackBasic("generate ephemeral leaf key", err)
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil || serial.Sign() <= 0 {
		serial = big.NewInt(1)
	}

	now := time.Now()
	leafTemplate := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			Organization: []string{"EasyDownload Local Proxy"},
			CommonName:   darwinVerifySSLTestHost,
		},
		NotBefore:             now.Add(-1 * time.Hour),
		NotAfter:              now.Add(7 * 24 * time.Hour),
		BasicConstraintsValid: true,
		IsCA:                  false,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:              []string{darwinVerifySSLTestHost},
		AuthorityKeyId:        caCert.SubjectKeyId,
	}

	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return fallbackBasic("create ephemeral leaf cert", err)
	}

	tmpFile, err := os.CreateTemp("", "easydownload-verify-leaf-*.crt")
	if err != nil {
		return fallbackBasic("create temp leaf file", err)
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	if _, err := tmpFile.Write(leafPEM); err != nil {
		_ = tmpFile.Close()
		return fallbackBasic("write temp leaf file", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fallbackBasic("close temp leaf file", err)
	}

	_, err = darwinRunCommand(
		"/usr/bin/security",
		"verify-cert",
		"-c", tmpPath,
		"-p", "ssl",
		"-n", darwinVerifySSLTestHost,
		"-L",
		"-q",
	)
	if err != nil {
		return fmt.Errorf("证书已写入但 SSL 信任链校验未通过，请在钥匙串访问中将 EasyDownload Root CA 的 SSL 信任设为“始终信任”: %w", err)
	}

	return nil
}

// InstallCert installs the CA certificate into the macOS User trust domain
// (login.keychain-db) by default, avoiding osascript/-60007 errors. When MDM
// explicitly disables user-level trust settings, it falls back to a split-step
// Admin domain installation with automatic rollback on Step 2 failure.
func (cm *CertManager) InstallCert() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	if cm.isCertInstalledLocked() {
		return nil
	}
	if !cm.certExistsLocked() {
		return fmt.Errorf("certificate file does not exist")
	}

	if isDarwinUserTrustSettingsEnabled() {
		loginKeychain := resolveDarwinLoginKeychain()
		if _, err := darwinRunCommand(
			"/usr/bin/security",
			"add-trusted-cert",
			"-r", "trustRoot",
			"-k", loginKeychain,
			cm.CertPath,
		); err != nil {
			if isDarwinUserCanceledError(err) {
				return fmt.Errorf(darwinUserCanceledErrText)
			}
			return fmt.Errorf("安装 CA 证书到用户钥匙串失败: %w", err)
		}

		if err := cm.verifyCertSSLChainLocked(); err != nil {
			return err
		}
		return nil
	}

	// MDM disabled user-level trust settings: use split-step Admin domain install.
	// Step 1: privileged add-certificates into System.keychain (no trust API).
	if err := darwinRunPrivilegedCommands(
		[]string{
			"/usr/bin/security",
			"add-certificates",
			"-k", darwinSystemKeychainPath,
			cm.CertPath,
		},
	); err != nil {
		if isDarwinUserCanceledError(err) {
			return fmt.Errorf(darwinUserCanceledErrText)
		}
		return fmt.Errorf("写入证书到系统钥匙串失败: %w", err)
	}

	// Step 2: non-root GUI session trust settings update (never inside osascript).
	if _, err := darwinRunCommand(
		"/usr/bin/security",
		"add-trusted-cert",
		"-d",
		"-r", "trustRoot",
		cm.CertPath,
	); err != nil {
		// Best-effort rollback so System.keychain does not retain an untrusted orphan.
		if sha1Hex := cm.localCertSHA1Locked(); sha1Hex != "" {
			if rbErr := darwinRunPrivilegedCommands(
				[]string{
					"/usr/bin/security",
					"delete-certificate",
					"-Z", sha1Hex,
					darwinSystemKeychainPath,
				},
			); rbErr != nil {
				logger.Warn("Failed to roll back System.keychain certificate %s: %v", sha1Hex, rbErr)
			}
		}
		if isDarwinUserCanceledError(err) {
			return fmt.Errorf(darwinUserCanceledErrText)
		}
		return fmt.Errorf("设置系统证书信任失败: %w", err)
	}

	if err := cm.verifyCertSSLChainLocked(); err != nil {
		return err
	}
	return nil
}

// UninstallCert removes the CA certificate trust settings and keychain entries
// from both the User domain (login keychain) and any legacy/orphaned entries in
// the Admin/System domain without ever invoking remove-trusted-cert via osascript.
func (cm *CertManager) UninstallCert() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	localCert, localErr := cm.loadCertificate()
	hasLocalCert := localErr == nil && localCert != nil
	localCN := easyDownloadCACommonName
	localSHA1 := ""
	if hasLocalCert {
		sum := sha1.Sum(localCert.Raw)
		localSHA1 = strings.ToUpper(hex.EncodeToString(sum[:]))
		if cn := strings.TrimSpace(localCert.Subject.CommonName); cn != "" {
			localCN = cn
		}
	}

	loginKeychain := resolveDarwinLoginKeychain()
	userHasTrust := hasDarwinTrustSettings("user", localCN)
	loginHashes := findDarwinCertSHA1s(loginKeychain, easyDownloadCACommonName)
	if localCN != easyDownloadCACommonName {
		loginHashes = mergeUniqueStrings(loginHashes, findDarwinCertSHA1s(loginKeychain, localCN))
	}

	adminHasTrust := hasDarwinTrustSettings("admin", localCN)
	systemHashes := findDarwinCertSHA1s(darwinSystemKeychainPath, easyDownloadCACommonName)
	if localCN != easyDownloadCACommonName {
		systemHashes = mergeUniqueStrings(systemHashes, findDarwinCertSHA1s(darwinSystemKeychainPath, localCN))
	}

	if !userHasTrust && len(loginHashes) == 0 && !adminHasTrust && len(systemHashes) == 0 {
		return nil
	}

	// 1. Clean User domain directly (no osascript).
	if userHasTrust {
		if err := removeDarwinTrustCerts(false, hasLocalCert, localSHA1, cm.CertPath, loginKeychain, localCN); err != nil {
			if isDarwinUserCanceledError(err) {
				return fmt.Errorf(darwinUserCanceledErrText)
			}
			return fmt.Errorf("移除用户证书信任设置失败: %w", err)
		}
	}
	for _, sha1Hex := range loginHashes {
		if _, err := darwinRunCommand(
			"/usr/bin/security",
			"delete-certificate",
			"-Z", sha1Hex,
			loginKeychain,
		); err != nil {
			if isDarwinUserCanceledError(err) {
				return fmt.Errorf(darwinUserCanceledErrText)
			}
			return fmt.Errorf("从用户钥匙串删除证书失败: %w", err)
		}
	}

	// 2. Clean legacy / orphan System domain.
	// Step 2a: ALWAYS run remove-trusted-cert -d directly in the GUI session (NEVER in osascript).
	if adminHasTrust {
		if err := removeDarwinTrustCerts(true, hasLocalCert, localSHA1, cm.CertPath, darwinSystemKeychainPath, localCN); err != nil {
			if isDarwinUserCanceledError(err) {
				return fmt.Errorf(darwinUserCanceledErrText)
			}
			return fmt.Errorf("移除系统证书信任设置失败: %w", err)
		}
	}

	// Step 2b: privileged delete-certificate ONLY (no -t, no trust settings API -> never -60007).
	if len(systemHashes) > 0 {
		commands := make([][]string, 0, len(systemHashes))
		for _, sha1Hex := range systemHashes {
			commands = append(commands, []string{
				"/usr/bin/security",
				"delete-certificate",
				"-Z", sha1Hex,
				darwinSystemKeychainPath,
			})
		}
		if err := darwinRunPrivilegedCommands(commands...); err != nil {
			if isDarwinUserCanceledError(err) {
				return fmt.Errorf(darwinUserCanceledErrText)
			}
			return fmt.Errorf("从系统钥匙串删除残留证书失败: %w", err)
		}
	}

	return nil
}

func removeDarwinTrustCerts(adminDomain, hasLocalCert bool, localSHA1, certPath, keychainPath, commonName string) error {
	runRemove := func(path string) error {
		args := []string{"remove-trusted-cert"}
		if adminDomain {
			args = append(args, "-d")
		}
		args = append(args, path)
		_, err := darwinRunCommand("/usr/bin/security", args...)
		return err
	}

	searchCNs := []string{easyDownloadCACommonName}
	if commonName != "" && commonName != easyDownloadCACommonName {
		searchCNs = append(searchCNs, commonName)
	}

	// Always export matching certificates from the keychain so orphaned or
	// previously generated CA certs whose SHA-1 differs from local ca.crt
	// also have their trust settings removed cleanly.
	type exportedCert struct {
		sha1  string
		block *pem.Block
	}
	seenSHA1 := make(map[string]struct{})
	var exported []exportedCert
	for _, cn := range searchCNs {
		pemOutput, err := darwinRunCommand(
			"/usr/bin/security",
			"find-certificate",
			"-a",
			"-c", cn,
			"-p",
			keychainPath,
		)
		if err != nil || strings.TrimSpace(pemOutput) == "" {
			continue
		}
		rest := []byte(pemOutput)
		for {
			block, remaining := pem.Decode(rest)
			if block == nil {
				break
			}
			rest = remaining
			if block.Type != "CERTIFICATE" {
				continue
			}
			sum := sha1.Sum(block.Bytes)
			sha1Hex := strings.ToUpper(hex.EncodeToString(sum[:]))
			if _, dup := seenSHA1[sha1Hex]; dup {
				continue
			}
			seenSHA1[sha1Hex] = struct{}{}
			exported = append(exported, exportedCert{sha1: sha1Hex, block: block})
		}
	}

	succeeded := 0
	triedLocal := false
	var firstErr error
	var notFoundErr error

	recordResult := func(err error) bool {
		if err == nil {
			succeeded++
			return false
		}
		if isDarwinUserCanceledError(err) {
			firstErr = err
			return true
		}
		if isDarwinTrustSettingNotFoundError(err) {
			if notFoundErr == nil {
				notFoundErr = err
			}
			return false
		}
		if firstErr == nil {
			firstErr = err
		}
		return false
	}

	for _, cert := range exported {
		if hasLocalCert && localSHA1 != "" && cert.sha1 == localSHA1 {
			triedLocal = true
			if recordResult(runRemove(certPath)) {
				return firstErr
			}
			continue
		}

		tmp, tmpErr := os.CreateTemp("", "easydownload-remove-trust-*.crt")
		if tmpErr != nil {
			return tmpErr
		}
		tmpPath := tmp.Name()
		_, wErr := tmp.Write(pem.EncodeToMemory(cert.block))
		cErr := tmp.Close()
		if wErr != nil {
			_ = os.Remove(tmpPath)
			return wErr
		}
		if cErr != nil {
			_ = os.Remove(tmpPath)
			return cErr
		}
		rmErr := runRemove(tmpPath)
		_ = os.Remove(tmpPath)
		if recordResult(rmErr) {
			return firstErr
		}
	}

	// If no exported certs matched (e.g. dangling trust setting after manual
	// keychain deletion) or none succeeded yet, also try removing local ca.crt.
	if hasLocalCert && !triedLocal && succeeded == 0 {
		if recordResult(runRemove(certPath)) {
			return firstErr
		}
	}

	if firstErr != nil {
		return firstErr
	}
	if succeeded > 0 {
		return nil
	}
	if notFoundErr != nil {
		return notFoundErr
	}
	return nil
}

func isDarwinTrustSettingNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "could not be found") ||
		strings.Contains(lower, "no trust settings were found") ||
		strings.Contains(lower, "item not found")
}

func resolveDarwinLoginKeychain() string {
	if out, err := darwinRunCommand("/usr/bin/security", "login-keychain"); err == nil {
		if parsed := parseDarwinKeychainPath(out); parsed != "" {
			return parsed
		}
	}
	if out, err := darwinRunCommand("/usr/bin/security", "default-keychain", "-d", "user"); err == nil {
		if parsed := parseDarwinKeychainPath(out); parsed != "" {
			return parsed
		}
	}
	if home, err := darwinUserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, "Library", "Keychains", "login.keychain-db")
	}
	return filepath.Join("Library", "Keychains", "login.keychain-db")
}

func parseDarwinKeychainPath(output string) string {
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		trimmed = strings.Trim(trimmed, `"`)
		trimmed = strings.TrimSpace(trimmed)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func isDarwinUserTrustSettingsEnabled() bool {
	output, err := darwinRunCommand("/usr/bin/security", "user-trust-settings-enable")
	if err != nil {
		return true
	}
	return !strings.Contains(strings.ToLower(output), "disabled")
}

func hasDarwinTrustSettings(domain, commonName string) bool {
	args := []string{"dump-trust-settings"}
	if domain == "admin" {
		args = append(args, "-d")
	}
	output, err := darwinRunCommand("/usr/bin/security", args...)
	if err != nil || strings.TrimSpace(output) == "" {
		return false
	}
	lowerOut := strings.ToLower(output)
	if strings.Contains(lowerOut, strings.ToLower(easyDownloadCACommonName)) {
		return true
	}
	if commonName != "" && commonName != easyDownloadCACommonName {
		return strings.Contains(lowerOut, strings.ToLower(commonName))
	}
	return false
}

func findDarwinCertSHA1s(keychainPath, commonName string) []string {
	if strings.TrimSpace(keychainPath) == "" || strings.TrimSpace(commonName) == "" {
		return nil
	}
	output, err := darwinRunCommand(
		"/usr/bin/security",
		"find-certificate",
		"-a",
		"-Z",
		"-c", commonName,
		keychainPath,
	)
	if err != nil || strings.TrimSpace(output) == "" {
		return nil
	}
	return parseDarwinCertSHA1s(output)
}

func parseDarwinCertSHA1s(output string) []string {
	seen := make(map[string]struct{})
	var hashes []string
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if !strings.HasPrefix(lower, "sha-1 hash:") {
			continue
		}
		val := strings.TrimSpace(trimmed[len("sha-1 hash:"):])
		val = strings.ToUpper(val)
		if len(val) == 40 && isHexString(val) {
			if _, ok := seen[val]; !ok {
				seen[val] = struct{}{}
				hashes = append(hashes, val)
			}
		}
	}
	return hashes
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'F') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return len(s) > 0
}

func isDarwinUserCanceledError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "user interaction was canceled") ||
		strings.Contains(lower, "user canceled") ||
		strings.Contains(lower, "user cancelled") ||
		strings.Contains(lower, "administrator authorization was canceled") ||
		strings.Contains(lower, "-128")
}

func (cm *CertManager) localCertSHA1Locked() string {
	cert, err := cm.loadCertificate()
	if err != nil || cert == nil {
		return ""
	}
	sum := sha1.Sum(cert.Raw)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func (cm *CertManager) loadCertificate() (*x509.Certificate, error) {
	certPEM, err := os.ReadFile(cm.CertPath)
	if err != nil {
		return nil, err
	}

	block, _ := pem.Decode(certPEM)
	if block == nil {
		return nil, fmt.Errorf("failed to decode certificate PEM")
	}

	return x509.ParseCertificate(block.Bytes)
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func mergeUniqueStrings(base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	seen := make(map[string]struct{}, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, s := range base {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	for _, s := range extra {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
