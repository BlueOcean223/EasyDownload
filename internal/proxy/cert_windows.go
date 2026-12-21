//go:build windows

package proxy

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// IsCertInstalled checks if the CA certificate is installed in the system trust store
// using Windows CryptoAPI. Checks both LocalMachine and CurrentUser stores.
func (cm *CertManager) IsCertInstalled() bool {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	installed, _ := cm.certInstallStateLocked()
	return installed
}

// CertStatus reports detailed trust, orphan, and trust-domain status on Windows.
func (cm *CertManager) CertStatus() CertStatus {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	installed, trustDomain := cm.certInstallStateLocked()
	hasOrphan := false
	if !installed {
		hasOrphan = cm.hasCertByCNInStore(easyDownloadCACommonName, windows.CERT_SYSTEM_STORE_LOCAL_MACHINE) ||
			cm.hasCertByCNInStore(easyDownloadCACommonName, windows.CERT_SYSTEM_STORE_CURRENT_USER)
	}

	return CertStatus{
		Installed:   installed,
		HasOrphan:   hasOrphan,
		TrustDomain: trustDomain,
		CertPath:    cm.CertPath,
	}
}

func (cm *CertManager) certInstallStateLocked() (bool, string) {
	// Load our certificate to get its data for comparison
	certPEM, err := os.ReadFile(cm.CertPath)
	if err != nil {
		return false, ""
	}

	block, _ := pem.Decode(certPEM)
	if block == nil {
		return false, ""
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false, ""
	}

	// Check LocalMachine store first (where we install certs with admin privileges)
	if cm.isCertInStore(cert, windows.CERT_SYSTEM_STORE_LOCAL_MACHINE) {
		return true, "system"
	}

	// Also check CurrentUser store as fallback
	if cm.isCertInStore(cert, windows.CERT_SYSTEM_STORE_CURRENT_USER) {
		return true, "user"
	}
	return false, ""
}

func (cm *CertManager) hasCertByCNInStore(commonName string, storeLocation uint32) bool {
	rootStorePtr, err := windows.UTF16PtrFromString("ROOT")
	if err != nil {
		return false
	}

	store, err := windows.CertOpenStore(
		windows.CERT_STORE_PROV_SYSTEM,
		0,
		0,
		storeLocation|windows.CERT_STORE_READONLY_FLAG,
		uintptr(unsafe.Pointer(rootStorePtr)),
	)
	if err != nil {
		return false
	}
	defer windows.CertCloseStore(store, 0)

	subjectPtr, err := windows.UTF16PtrFromString(commonName)
	if err != nil {
		return false
	}

	var prevContext *windows.CertContext
	for {
		certContext, err := windows.CertFindCertificateInStore(
			store,
			windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING,
			0,
			windows.CERT_FIND_SUBJECT_STR,
			unsafe.Pointer(subjectPtr),
			prevContext,
		)
		if err != nil || certContext == nil {
			break
		}
		prevContext = certContext

		storedCertData := unsafe.Slice(certContext.EncodedCert, certContext.Length)
		if parsed, parseErr := x509.ParseCertificate(storedCertData); parseErr == nil && isEasyDownloadRootCA(parsed) {
			_ = windows.CertFreeCertificateContext(certContext)
			return true
		}
	}
	return false
}

// isCertInStore checks if a certificate is in a specific Windows certificate store
func (cm *CertManager) isCertInStore(cert *x509.Certificate, storeLocation uint32) bool {
	rootStorePtr, err := windows.UTF16PtrFromString("ROOT")
	if err != nil {
		return false
	}

	store, err := windows.CertOpenStore(
		windows.CERT_STORE_PROV_SYSTEM,
		0,
		0,
		storeLocation|windows.CERT_STORE_READONLY_FLAG,
		uintptr(unsafe.Pointer(rootStorePtr)),
	)
	if err != nil {
		return false
	}
	defer windows.CertCloseStore(store, 0)

	// Search for our certificate by subject name
	subjectPtr, err := windows.UTF16PtrFromString(cert.Subject.CommonName)
	if err != nil {
		return false
	}

	// Find certificate by subject CN
	var prevContext *windows.CertContext
	for {
		certContext, err := windows.CertFindCertificateInStore(
			store,
			windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING,
			0,
			windows.CERT_FIND_SUBJECT_STR,
			unsafe.Pointer(subjectPtr),
			prevContext,
		)
		if err != nil || certContext == nil {
			break
		}
		prevContext = certContext

		// Compare the certificate data
		storedCertData := unsafe.Slice(certContext.EncodedCert, certContext.Length)
		if len(storedCertData) == len(cert.Raw) {
			match := true
			for i := range storedCertData {
				if storedCertData[i] != cert.Raw[i] {
					match = false
					break
				}
			}
			if match {
				windows.CertFreeCertificateContext(certContext)
				return true
			}
		}
	}

	return false
}

// InstallCert installs the CA certificate to the system trust store
// using Windows CryptoAPI. This requires administrator privileges.
func (cm *CertManager) InstallCert() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	// Read and parse the certificate
	certPEM, err := os.ReadFile(cm.CertPath)
	if err != nil {
		return fmt.Errorf("failed to read certificate file: %w", err)
	}

	block, _ := pem.Decode(certPEM)
	if block == nil {
		return fmt.Errorf("failed to parse certificate PEM")
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return fmt.Errorf("failed to parse certificate: %w", err)
	}

	// Open the LocalMachine Root certificate store
	rootStorePtr, err := windows.UTF16PtrFromString("ROOT")
	if err != nil {
		return fmt.Errorf("failed to create store name: %w", err)
	}

	store, err := windows.CertOpenStore(
		windows.CERT_STORE_PROV_SYSTEM,
		0,
		0,
		windows.CERT_SYSTEM_STORE_LOCAL_MACHINE,
		uintptr(unsafe.Pointer(rootStorePtr)),
	)
	if err != nil {
		return fmt.Errorf("failed to open certificate store (需要管理员权限): %w", err)
	}
	defer windows.CertCloseStore(store, 0)

	// Create a certificate context from the raw certificate data
	certContext, err := windows.CertCreateCertificateContext(
		windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING,
		&cert.Raw[0],
		uint32(len(cert.Raw)),
	)
	if err != nil {
		return fmt.Errorf("failed to create certificate context: %w", err)
	}
	defer windows.CertFreeCertificateContext(certContext)

	// Add the certificate to the store
	err = windows.CertAddCertificateContextToStore(
		store,
		certContext,
		windows.CERT_STORE_ADD_REPLACE_EXISTING,
		nil,
	)
	if err != nil {
		return fmt.Errorf("failed to add certificate to store (需要管理员权限): %w", err)
	}

	return nil
}

// UninstallCert removes the CA certificate from the Windows ROOT trust stores
// (checking both LocalMachine and CurrentUser). It matches both the exact DER
// bytes of local ca.crt (when present) and orphaned EasyDownload Root CA
// certificates identified by Subject.CommonName == "EasyDownload Root CA" and
// Subject.Organization == ["EasyDownload"], so orphans can be cleaned up even
// after local ca.crt is deleted or regenerated.
func (cm *CertManager) UninstallCert() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	var localCert *x509.Certificate
	if certPEM, err := os.ReadFile(cm.CertPath); err == nil {
		if block, _ := pem.Decode(certPEM); block != nil {
			if parsed, parseErr := x509.ParseCertificate(block.Bytes); parseErr == nil {
				localCert = parsed
			}
		}
	}

	searchCNs := []string{easyDownloadCACommonName}
	if localCert != nil && localCert.Subject.CommonName != "" && localCert.Subject.CommonName != easyDownloadCACommonName {
		searchCNs = append(searchCNs, localCert.Subject.CommonName)
	}

	var deletedAny bool
	var firstOpenErr error
	var firstDeleteErr error
	for _, loc := range []uint32{
		windows.CERT_SYSTEM_STORE_LOCAL_MACHINE,
		windows.CERT_SYSTEM_STORE_CURRENT_USER,
	} {
		deleted, openErr, deleteErr := cm.uninstallCertFromStore(localCert, searchCNs, loc)
		if deleted {
			deletedAny = true
		}
		if openErr != nil && firstOpenErr == nil {
			firstOpenErr = openErr
		}
		if deleteErr != nil && firstDeleteErr == nil {
			firstDeleteErr = deleteErr
		}
	}

	if firstDeleteErr != nil {
		return firstDeleteErr
	}
	if deletedAny {
		return nil
	}
	if firstOpenErr != nil {
		return firstOpenErr
	}
	return fmt.Errorf("certificate not found in store")
}

func (cm *CertManager) uninstallCertFromStore(localCert *x509.Certificate, searchCNs []string, storeLocation uint32) (bool, error, error) {
	rootStorePtr, err := windows.UTF16PtrFromString("ROOT")
	if err != nil {
		return false, fmt.Errorf("failed to create store name: %w", err), nil
	}

	store, err := windows.CertOpenStore(
		windows.CERT_STORE_PROV_SYSTEM,
		0,
		0,
		storeLocation,
		uintptr(unsafe.Pointer(rootStorePtr)),
	)
	if err != nil {
		return false, fmt.Errorf("failed to open certificate store (需要管理员权限): %w", err), nil
	}
	defer windows.CertCloseStore(store, 0)

	deleted := false
	var deleteErr error
	failedDERs := make(map[string]struct{})

	for _, cn := range searchCNs {
		subjectPtr, err := windows.UTF16PtrFromString(cn)
		if err != nil {
			if deleteErr == nil {
				deleteErr = fmt.Errorf("failed to create subject name: %w", err)
			}
			continue
		}

		var prevContext *windows.CertContext
		for {
			certContext, findErr := windows.CertFindCertificateInStore(
				store,
				windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING,
				0,
				windows.CERT_FIND_SUBJECT_STR,
				unsafe.Pointer(subjectPtr),
				prevContext,
			)
			if findErr != nil || certContext == nil {
				break
			}

			storedCertData := unsafe.Slice(certContext.EncodedCert, certContext.Length)
			derKey := string(storedCertData)
			if _, failedBefore := failedDERs[derKey]; failedBefore {
				prevContext = certContext
				continue
			}

			matched := localCert != nil && bytes.Equal(storedCertData, localCert.Raw)
			if !matched {
				if parsed, parseErr := x509.ParseCertificate(storedCertData); parseErr == nil && isEasyDownloadRootCA(parsed) {
					matched = true
				}
			}
			if !matched {
				prevContext = certContext
				continue
			}

			// Duplicate before deleting because CertDeleteCertificateFromStore frees its input context.
			dupContext := windows.CertDuplicateCertificateContext(certContext)
			if dupContext == nil {
				prevContext = certContext
				continue
			}

			if err := windows.CertDeleteCertificateFromStore(dupContext); err != nil {
				if deleteErr == nil {
					deleteErr = fmt.Errorf("failed to delete certificate from store (需要管理员权限): %w", err)
				}
				failedDERs[derKey] = struct{}{}
				// Keep advancing prevContext so we never spin forever on an undeletable match.
				prevContext = certContext
				continue
			}

			deleted = true
			// Free certContext before resetting prevContext to nil for a clean re-scan.
			_ = windows.CertFreeCertificateContext(certContext)
			prevContext = nil
		}
	}

	return deleted, nil, deleteErr
}
