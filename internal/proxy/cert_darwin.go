//go:build darwin

package proxy

import (
	"crypto/sha1"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"os"
	"strings"
)

// IsCertInstalled checks whether the generated certificate is trusted by macOS.
func (cm *CertManager) IsCertInstalled() bool {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return cm.isCertInstalledLocked()
}

func (cm *CertManager) isCertInstalledLocked() bool {
	if _, err := cm.loadCertificate(); err != nil {
		return false
	}

	command := buildDarwinCertTrustCommand(cm.CertPath)
	_, err := runDarwinCommand(command[0], command[1:]...)
	return err == nil
}

func buildDarwinCertTrustCommand(certPath string) []string {
	return []string{"/usr/bin/security", "verify-cert", "-c", certPath, "-p", "basic", "-l", "-L", "-q"}
}

// InstallCert installs the CA certificate into the macOS System keychain.
func (cm *CertManager) InstallCert() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	if cm.isCertInstalledLocked() {
		return nil
	}
	if !cm.certExistsLocked() {
		return fmt.Errorf("certificate file does not exist")
	}

	return runDarwinPrivilegedCommands(
		[]string{
			"/usr/bin/security",
			"add-trusted-cert",
			"-d",
			"-r",
			"trustRoot",
			"-k",
			"/Library/Keychains/System.keychain",
			cm.CertPath,
		},
	)
}

// UninstallCert removes the CA certificate trust settings and deletes the
// certificate entry from the macOS System keychain when present.
func (cm *CertManager) UninstallCert() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	if !cm.certExistsLocked() {
		return nil
	}
	cert, err := cm.loadCertificate()
	if err != nil {
		return nil
	}
	trusted := cm.isCertInstalledLocked()
	sum := sha1.Sum(cert.Raw)
	sha1Hex := strings.ToUpper(hex.EncodeToString(sum[:]))
	inSystemKeychain := isCertInDarwinSystemKeychain(sha1Hex)

	if !trusted && !inSystemKeychain {
		return nil
	}

	commands := make([][]string, 0, 2)
	if trusted {
		commands = append(commands, []string{
			"/usr/bin/security",
			"remove-trusted-cert",
			"-d",
			cm.CertPath,
		})
	}
	if inSystemKeychain {
		commands = append(commands, []string{
			"/usr/bin/security",
			"delete-certificate",
			"-Z",
			sha1Hex,
			"/Library/Keychains/System.keychain",
		})
	}
	return runDarwinPrivilegedCommands(commands...)
}

func isCertInDarwinSystemKeychain(sha1Hex string) bool {
	if sha1Hex == "" {
		return false
	}
	output, err := runDarwinCommand(
		"/usr/bin/security",
		"find-certificate",
		"-a",
		"-Z",
		"-c",
		"EasyDownload Root CA",
		"/Library/Keychains/System.keychain",
	)
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToUpper(output), sha1Hex)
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
