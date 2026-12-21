package proxy

import (
	"EasyDownload/internal/utils"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	easyDownloadCACommonName   = "EasyDownload Root CA"
	easyDownloadCAOrganization = "EasyDownload"
)

func isEasyDownloadRootCA(cert *x509.Certificate) bool {
	if cert == nil {
		return false
	}
	if cert.Subject.CommonName != easyDownloadCACommonName {
		return false
	}
	return len(cert.Subject.Organization) == 1 && cert.Subject.Organization[0] == easyDownloadCAOrganization
}

// CertStatus describes the installation, orphan, and trust domain status of the local CA certificate.
type CertStatus struct {
	Installed   bool   `json:"installed"`
	HasOrphan   bool   `json:"hasOrphan"`
	TrustDomain string `json:"trustDomain"` // "user", "admin", "system", or ""
	CertPath    string `json:"certPath"`
}

// CertManager handles CA certificate generation and installation
type CertManager struct {
	mu       sync.Mutex
	CertDir  string
	CertPath string
	KeyPath  string
}

// NewCertManager creates a new CertManager instance
func NewCertManager(certDir string) *CertManager {
	return &CertManager{
		CertDir:  certDir,
		CertPath: filepath.Join(certDir, "ca.crt"),
		KeyPath:  filepath.Join(certDir, "ca.key"),
	}
}

// EnsureCertDir ensures the certificate directory exists with owner-only permissions.
func (cm *CertManager) EnsureCertDir() error {
	if err := os.MkdirAll(cm.CertDir, 0700); err != nil {
		return err
	}
	_ = os.Chmod(cm.CertDir, 0700)
	return nil
}

// CertExists checks if CA certificate already exists
func (cm *CertManager) CertExists() bool {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return cm.certExistsLocked()
}

func (cm *CertManager) certExistsLocked() bool {
	_, certErr := os.Stat(cm.CertPath)
	_, keyErr := os.Stat(cm.KeyPath)
	return certErr == nil && keyErr == nil
}

// GenerateCACert generates a new CA certificate and private key atomically.
func (cm *CertManager) GenerateCACert() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return cm.generateCACertLocked()
}

// EnsureCACert generates a CA certificate and private key if either file is missing.
func (cm *CertManager) EnsureCACert() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if cm.certExistsLocked() {
		return nil
	}
	return cm.generateCACertLocked()
}

func (cm *CertManager) generateCACertLocked() error {
	if err := cm.EnsureCertDir(); err != nil {
		return fmt.Errorf("failed to create cert directory: %w", err)
	}

	// Generate RSA private key
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fmt.Errorf("failed to generate private key: %w", err)
	}

	// Create certificate template
	serialNumber, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return fmt.Errorf("failed to generate serial number: %w", err)
	}

	now := time.Now()
	template := x509.Certificate{
		SerialNumber: serialNumber,
		Subject: pkix.Name{
			Organization: []string{easyDownloadCAOrganization},
			Country:      []string{"CN"},
			CommonName:   easyDownloadCACommonName,
		},
		NotBefore:             now.Add(-24 * time.Hour),
		NotAfter:              now.AddDate(10, 0, 0), // Valid for 10 years
		IsCA:                  true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
	}

	// Create certificate
	certDER, err := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return fmt.Errorf("failed to create certificate: %w", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	keyDER := x509.MarshalPKCS1PrivateKey(privateKey)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: keyDER})

	// Write private key atomically with 0600 permissions before publishing certificate.
	if err := writeCertFileAtomic(cm.KeyPath, keyPEM, 0600); err != nil {
		return fmt.Errorf("failed to write key file: %w", err)
	}
	if err := writeCertFileAtomic(cm.CertPath, certPEM, 0644); err != nil {
		return fmt.Errorf("failed to write cert file: %w", err)
	}

	return nil
}

func writeCertFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".cert-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := utils.AtomicReplaceFile(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// LoadCACert loads the CA certificate and private key
func (cm *CertManager) LoadCACert() (*x509.Certificate, *rsa.PrivateKey, error) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return cm.loadCACertLocked()
}

func (cm *CertManager) loadCACertLocked() (*x509.Certificate, *rsa.PrivateKey, error) {
	// Load certificate
	certPEM, err := os.ReadFile(cm.CertPath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read cert file: %w", err)
	}

	certBlock, _ := pem.Decode(certPEM)
	if certBlock == nil {
		return nil, nil, fmt.Errorf("failed to decode cert PEM")
	}

	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse certificate: %w", err)
	}

	// Load private key
	keyPEM, err := os.ReadFile(cm.KeyPath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read key file: %w", err)
	}

	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil {
		return nil, nil, fmt.Errorf("failed to decode key PEM")
	}

	privateKey, err := x509.ParsePKCS1PrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse private key: %w", err)
	}

	return cert, privateKey, nil
}

// GetCertPath returns the certificate path
func (cm *CertManager) GetCertPath() string {
	return cm.CertPath
}

// GetKeyPath returns the key path
func (cm *CertManager) GetKeyPath() string {
	return cm.KeyPath
}
