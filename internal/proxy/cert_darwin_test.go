//go:build darwin

package proxy

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildDarwinCertTrustCommandUsesVerifyCert(t *testing.T) {
	command := buildDarwinCertTrustCommand("/tmp/ca.crt")

	if len(command) == 0 || command[0] != "/usr/bin/security" {
		t.Fatalf("unexpected command: %#v", command)
	}
	if !containsArg(command, "verify-cert") {
		t.Fatalf("expected verify-cert command, got %#v", command)
	}
	if containsArg(command, "find-certificate") {
		t.Fatalf("expected no find-certificate trust check, got %#v", command)
	}
	if !containsArg(command, "-l") {
		t.Fatalf("expected CA leaf verification flag, got %#v", command)
	}
}

func TestGenerateCACertTemplateCleanup(t *testing.T) {
	cm := NewCertManager(t.TempDir())
	if err := cm.GenerateCACert(); err != nil {
		t.Fatalf("GenerateCACert returned error: %v", err)
	}

	caCert, _, err := cm.LoadCACert()
	if err != nil {
		t.Fatalf("LoadCACert returned error: %v", err)
	}

	if !caCert.IsCA || !caCert.BasicConstraintsValid || !caCert.MaxPathLenZero {
		t.Fatalf("expected Root CA with BasicConstraintsValid=true and MaxPathLenZero=true, got IsCA=%v Basic=%v MaxPathLenZero=%v",
			caCert.IsCA, caCert.BasicConstraintsValid, caCert.MaxPathLenZero)
	}
	if len(caCert.ExtKeyUsage) != 0 {
		t.Fatalf("Root CA should omit ExtKeyUsage, got %#v", caCert.ExtKeyUsage)
	}
	if len(caCert.Subject.Province) != 0 || len(caCert.Subject.Locality) != 0 ||
		len(caCert.Subject.StreetAddress) != 0 || len(caCert.Subject.PostalCode) != 0 {
		t.Fatalf("Root CA should omit empty RDN fields, got Subject=%#v", caCert.Subject)
	}
	if caCert.Subject.CommonName != easyDownloadCACommonName {
		t.Fatalf("CommonName = %q, want %q", caCert.Subject.CommonName, easyDownloadCACommonName)
	}
	if time.Since(caCert.NotBefore) < 23*time.Hour || time.Since(caCert.NotBefore) > 25*time.Hour {
		t.Fatalf("NotBefore = %v, expected ~24h before now for clock-skew safety", caCert.NotBefore)
	}
	if len(caCert.SubjectKeyId) == 0 {
		t.Fatal("expected non-empty SubjectKeyId on Root CA")
	}
}

func TestIsCertInstalledFalseForUntrustedLocalCertificate(t *testing.T) {
	certDir := t.TempDir()
	cm := NewCertManager(certDir)
	if err := cm.GenerateCACert(); err != nil {
		t.Fatalf("GenerateCACert returned error: %v", err)
	}

	if cm.IsCertInstalled() {
		t.Fatal("expected untrusted local certificate to be reported as not installed")
	}

	if _, err := os.Stat(cm.CertPath); err != nil {
		t.Fatalf("expected generated cert to remain on disk: %v", err)
	}
}

func mockDarwinRunners(
	t *testing.T,
	cmdFn func(name string, args ...string) (string, error),
	privFn func(commands ...[]string) error,
) {
	t.Helper()
	origCmd := darwinRunCommand
	origPriv := darwinRunPrivilegedCommands
	origHome := darwinUserHomeDir
	t.Cleanup(func() {
		darwinRunCommand = origCmd
		darwinRunPrivilegedCommands = origPriv
		darwinUserHomeDir = origHome
	})
	if cmdFn != nil {
		darwinRunCommand = cmdFn
	}
	if privFn != nil {
		darwinRunPrivilegedCommands = privFn
	}
}

func TestDarwinInstallCertDefaultsToUserDomain(t *testing.T) {
	cm := NewCertManager(t.TempDir())
	if err := cm.GenerateCACert(); err != nil {
		t.Fatal(err)
	}

	loginKC := "/Users/tester/Library/Keychains/login.keychain-db"
	installed := false
	var sawUserAdd bool
	var sawSSLVerify bool
	var privCalled bool

	mockDarwinRunners(t, func(name string, args ...string) (string, error) {
		if name != "/usr/bin/security" || len(args) == 0 {
			return "", fmt.Errorf("unexpected command: %s %v", name, args)
		}
		switch args[0] {
		case "verify-cert":
			if containsArg(args, "ssl") && containsArg(args, darwinVerifySSLTestHost) {
				sawSSLVerify = true
				if installed {
					return "", nil
				}
				return "", errors.New("not trusted")
			}
			if installed {
				return "", nil
			}
			return "", errors.New("CSSMERR_TP_NOT_TRUSTED")
		case "user-trust-settings-enable":
			return "User-level Trust Settings are Enabled", nil
		case "login-keychain":
			return fmt.Sprintf(`    "%s"`, loginKC), nil
		case "add-trusted-cert":
			if containsArg(args, "-d") {
				t.Fatalf("User domain install must NOT pass -d: %v", args)
			}
			if !containsArg(args, "-k") || !containsArg(args, loginKC) || !containsArg(args, cm.CertPath) {
				t.Fatalf("unexpected add-trusted-cert args: %v", args)
			}
			sawUserAdd = true
			installed = true
			return "", nil
		default:
			return "", fmt.Errorf("unexpected security subcommand: %v", args)
		}
	}, func(commands ...[]string) error {
		privCalled = true
		return nil
	})

	if err := cm.InstallCert(); err != nil {
		t.Fatalf("InstallCert returned error: %v", err)
	}
	if !sawUserAdd {
		t.Fatal("expected User domain add-trusted-cert call")
	}
	if !sawSSLVerify {
		t.Fatal("expected post-install SSL chain verify-cert call")
	}
	if privCalled {
		t.Fatal("User domain install must NOT invoke osascript/privileged commands")
	}
}

func TestDarwinInstallCertCancelErrorMapping(t *testing.T) {
	cancelErrors := []string{
		"SecTrustSettingsSetTrustSettings: User interaction was canceled.",
		"execution error: User canceled. (-128)",
		"error -128 occurred",
	}

	for _, errMsg := range cancelErrors {
		t.Run(errMsg, func(t *testing.T) {
			cm := NewCertManager(t.TempDir())
			if err := cm.GenerateCACert(); err != nil {
				t.Fatal(err)
			}

			mockDarwinRunners(t, func(name string, args ...string) (string, error) {
				switch args[0] {
				case "verify-cert":
					return "", errors.New("not trusted")
				case "user-trust-settings-enable":
					return "User-level Trust Settings are Enabled", nil
				case "login-keychain":
					return `"/Users/tester/Library/Keychains/login.keychain-db"`, nil
				case "add-trusted-cert":
					return "", errors.New(errMsg)
				default:
					return "", nil
				}
			}, func(commands ...[]string) error {
				t.Fatal("unexpected privileged call")
				return nil
			})

			err := cm.InstallCert()
			if err == nil || err.Error() != darwinUserCanceledErrText {
				t.Fatalf("InstallCert error = %v, want %q", err, darwinUserCanceledErrText)
			}
		})
	}
}

func TestDarwinInstallCertMDMFallbackAndRollbackOnStep2Failure(t *testing.T) {
	cm := NewCertManager(t.TempDir())
	if err := cm.GenerateCACert(); err != nil {
		t.Fatal(err)
	}
	caCert, _, err := cm.LoadCACert()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha1.Sum(caCert.Raw)
	wantSHA1 := strings.ToUpper(hex.EncodeToString(sum[:]))

	var privBatches [][][]string
	var sawStep2GUI bool

	mockDarwinRunners(t, func(name string, args ...string) (string, error) {
		switch args[0] {
		case "verify-cert":
			return "", errors.New("not trusted")
		case "user-trust-settings-enable":
			return "User-level Trust Settings are Disabled", nil
		case "add-trusted-cert":
			if !containsArg(args, "-d") {
				t.Fatalf("Admin fallback step 2 must pass -d: %v", args)
			}
			sawStep2GUI = true
			return "", errors.New("User interaction was canceled.")
		default:
			return "", fmt.Errorf("unexpected command: %v", args)
		}
	}, func(commands ...[]string) error {
		for _, c := range commands {
			if containsArg(c, "add-trusted-cert") || containsArg(c, "remove-trusted-cert") {
				t.Fatalf("trust-settings command must NEVER run inside osascript: %v", c)
			}
		}
		privBatches = append(privBatches, commands)
		return nil
	})

	err = cm.InstallCert()
	if err == nil || err.Error() != darwinUserCanceledErrText {
		t.Fatalf("InstallCert error = %v, want %q", err, darwinUserCanceledErrText)
	}
	if !sawStep2GUI {
		t.Fatal("expected non-root GUI add-trusted-cert -d step 2")
	}
	if len(privBatches) != 2 {
		t.Fatalf("expected 2 privileged batches (add-certificates + rollback delete-certificate), got %d: %#v", len(privBatches), privBatches)
	}
	if !containsArg(privBatches[0][0], "add-certificates") || !containsArg(privBatches[0][0], darwinSystemKeychainPath) {
		t.Fatalf("step 1 privileged command unexpected: %#v", privBatches[0])
	}
	if !containsArg(privBatches[1][0], "delete-certificate") || !containsArg(privBatches[1][0], wantSHA1) {
		t.Fatalf("rollback privileged command unexpected: %#v (want SHA-1 %s)", privBatches[1], wantSHA1)
	}
}

func TestDarwinUninstallCertCleansUserAndLegacySystemWithoutOsascriptTrustRemoval(t *testing.T) {
	cm := NewCertManager(t.TempDir())
	if err := cm.GenerateCACert(); err != nil {
		t.Fatal(err)
	}

	loginKC := "/Users/tester/Library/Keychains/login.keychain-db"
	userSHA1 := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	sysSHA1 := "0C7BB8A406A5CBD287AC7468C3215A16A8A54300"

	var nonRootCalls [][]string
	var privCalls [][]string

	mockDarwinRunners(t, func(name string, args ...string) (string, error) {
		nonRootCalls = append(nonRootCalls, append([]string{name}, args...))
		switch args[0] {
		case "login-keychain":
			return fmt.Sprintf(`"%s"`, loginKC), nil
		case "dump-trust-settings":
			return "Number of trusted certs = 1\nCert 0: EasyDownload Root CA\n", nil
		case "find-certificate":
			if containsArg(args, loginKC) {
				return "SHA-1 hash: " + userSHA1 + "\n", nil
			}
			if containsArg(args, darwinSystemKeychainPath) {
				return "SHA-1 hash: " + sysSHA1 + "\n", nil
			}
			return "", errors.New("not found")
		case "remove-trusted-cert", "delete-certificate":
			return "", nil
		default:
			return "", fmt.Errorf("unexpected command: %v", args)
		}
	}, func(commands ...[]string) error {
		for _, c := range commands {
			if containsArg(c, "remove-trusted-cert") || containsArg(c, "-t") {
				t.Fatalf("UninstallCert must NEVER pass remove-trusted-cert or -t to osascript: %v", c)
			}
			privCalls = append(privCalls, c)
		}
		return nil
	})

	if err := cm.UninstallCert(); err != nil {
		t.Fatalf("UninstallCert returned error: %v", err)
	}

	var sawUserRemoveTrust, sawUserDelete, sawAdminRemoveTrust bool
	for _, call := range nonRootCalls {
		if containsArg(call, "remove-trusted-cert") && !containsArg(call, "-d") {
			sawUserRemoveTrust = true
		}
		if containsArg(call, "remove-trusted-cert") && containsArg(call, "-d") {
			sawAdminRemoveTrust = true
		}
		if containsArg(call, "delete-certificate") && containsArg(call, userSHA1) && containsArg(call, loginKC) {
			sawUserDelete = true
		}
	}
	if !sawUserRemoveTrust || !sawUserDelete {
		t.Fatalf("expected user domain remove-trusted-cert + delete-certificate, got calls: %#v", nonRootCalls)
	}
	if !sawAdminRemoveTrust {
		t.Fatalf("expected non-root GUI remove-trusted-cert -d for legacy admin trust, got calls: %#v", nonRootCalls)
	}
	if len(privCalls) != 1 || !containsArg(privCalls[0], "delete-certificate") || !containsArg(privCalls[0], sysSHA1) {
		t.Fatalf("expected single privileged delete-certificate for System.keychain orphan, got: %#v", privCalls)
	}
}

func TestDarwinUninstallCertCleansOrphanEvenWhenLocalCertMissing(t *testing.T) {
	cm := NewCertManager(t.TempDir())
	// Intentionally do NOT generate local ca.crt!

	// Create a valid cert PEM to return if find-certificate -p is called.
	tmpCM := NewCertManager(t.TempDir())
	if err := tmpCM.GenerateCACert(); err != nil {
		t.Fatal(err)
	}
	certPEMBytes, err := os.ReadFile(tmpCM.CertPath)
	if err != nil {
		t.Fatal(err)
	}
	// Sanity check PEM decodes cleanly
	if blk, _ := pem.Decode(certPEMBytes); blk == nil {
		t.Fatal("failed to decode sample PEM")
	}

	orphanSHA1 := "0C7BB8A406A5CBD287AC7468C3215A16A8A54300"
	var privCalls [][]string
	var sawTempRemoveTrust bool

	mockDarwinRunners(t, func(name string, args ...string) (string, error) {
		switch args[0] {
		case "login-keychain":
			return `"/Users/tester/Library/Keychains/login.keychain-db"`, nil
		case "dump-trust-settings":
			if containsArg(args, "-d") {
				return "Cert 0: EasyDownload Root CA", nil
			}
			return "", errors.New("No Trust Settings were found")
		case "find-certificate":
			if containsArg(args, darwinSystemKeychainPath) {
				if containsArg(args, "-p") {
					return string(certPEMBytes), nil
				}
				return "SHA-1 hash: " + orphanSHA1 + "\n", nil
			}
			return "", errors.New("not found")
		case "remove-trusted-cert":
			if containsArg(args, "-d") {
				sawTempRemoveTrust = true
			}
			return "", nil
		default:
			return "", nil
		}
	}, func(commands ...[]string) error {
		privCalls = append(privCalls, commands...)
		return nil
	})

	if err := cm.UninstallCert(); err != nil {
		t.Fatalf("UninstallCert returned error with missing local cert: %v", err)
	}
	if !sawTempRemoveTrust {
		t.Fatal("expected remove-trusted-cert -d via exported temp cert when local ca.crt is missing")
	}
	if len(privCalls) != 1 || !containsArg(privCalls[0], orphanSHA1) {
		t.Fatalf("expected System.keychain orphan %s to be deleted, got: %#v", orphanSHA1, privCalls)
	}
}

func TestDarwinCertStatusDetectsOrphansAndTrustDomains(t *testing.T) {
	loginKC := "/Users/tester/Library/Keychains/login.keychain-db"

	t.Run("untrusted orphan in System.keychain with missing local ca.crt", func(t *testing.T) {
		cm := NewCertManager(filepath.Join(t.TempDir(), "missing"))
		mockDarwinRunners(t, func(name string, args ...string) (string, error) {
			switch args[0] {
			case "login-keychain":
				return fmt.Sprintf(`"%s"`, loginKC), nil
			case "find-certificate":
				if containsArg(args, darwinSystemKeychainPath) {
					return "SHA-1 hash: 0C7BB8A406A5CBD287AC7468C3215A16A8A54300\n", nil
				}
				return "", errors.New("not found")
			default:
				return "", errors.New("not found")
			}
		}, nil)

		status := cm.CertStatus()
		if status.Installed {
			t.Fatalf("expected Installed=false, got %+v", status)
		}
		if !status.HasOrphan {
			t.Fatalf("expected HasOrphan=true for System.keychain orphan, got %+v", status)
		}
		if status.TrustDomain != "" {
			t.Fatalf("expected empty TrustDomain when not trusted, got %q", status.TrustDomain)
		}
		if status.CertPath != cm.CertPath {
			t.Fatalf("CertPath = %q, want %q", status.CertPath, cm.CertPath)
		}
	})

	t.Run("trusted in User domain", func(t *testing.T) {
		cm := NewCertManager(t.TempDir())
		if err := cm.GenerateCACert(); err != nil {
			t.Fatal(err)
		}
		mockDarwinRunners(t, func(name string, args ...string) (string, error) {
			switch args[0] {
			case "verify-cert":
				return "", nil
			case "login-keychain":
				return fmt.Sprintf(`"%s"`, loginKC), nil
			case "find-certificate":
				if containsArg(args, loginKC) {
					return "SHA-1 hash: BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB\n", nil
				}
				return "", errors.New("not found")
			case "dump-trust-settings":
				if !containsArg(args, "-d") {
					return "Cert 0: EasyDownload Root CA\n", nil
				}
				return "", errors.New("none")
			default:
				return "", nil
			}
		}, nil)

		status := cm.CertStatus()
		if !status.Installed || status.HasOrphan || status.TrustDomain != "user" {
			t.Fatalf("unexpected CertStatus for user-trusted cert: %+v", status)
		}
	})

	t.Run("trusted in Admin domain", func(t *testing.T) {
		cm := NewCertManager(t.TempDir())
		if err := cm.GenerateCACert(); err != nil {
			t.Fatal(err)
		}
		mockDarwinRunners(t, func(name string, args ...string) (string, error) {
			switch args[0] {
			case "verify-cert":
				return "", nil
			case "login-keychain":
				return fmt.Sprintf(`"%s"`, loginKC), nil
			case "find-certificate":
				if containsArg(args, darwinSystemKeychainPath) {
					return "SHA-1 hash: CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC\n", nil
				}
				return "", errors.New("not found")
			case "dump-trust-settings":
				if containsArg(args, "-d") {
					return "Cert 0: EasyDownload Root CA\n", nil
				}
				return "", errors.New("none")
			default:
				return "", nil
			}
		}, nil)

		status := cm.CertStatus()
		if !status.Installed || status.HasOrphan || status.TrustDomain != "admin" {
			t.Fatalf("unexpected CertStatus for admin-trusted cert: %+v", status)
		}
	})
}

func TestDarwinInstallCertFailsWhenSSLVerificationFailsEvenIfBasicPasses(t *testing.T) {
	cm := NewCertManager(t.TempDir())
	if err := cm.GenerateCACert(); err != nil {
		t.Fatal(err)
	}

	installed := false
	mockDarwinRunners(t, func(name string, args ...string) (string, error) {
		switch args[0] {
		case "verify-cert":
			if containsArg(args, "ssl") {
				return "", errors.New("CSSMERR_TP_NOT_TRUSTED (ssl policy denied)")
			}
			if installed {
				return "", nil
			}
			return "", errors.New("not installed yet")
		case "user-trust-settings-enable":
			return "User-level Trust Settings are Enabled", nil
		case "login-keychain":
			return `"/Users/tester/Library/Keychains/login.keychain-db"`, nil
		case "add-trusted-cert":
			installed = true
			return "", nil
		default:
			return "", fmt.Errorf("unexpected command: %v", args)
		}
	}, func(commands ...[]string) error {
		t.Fatal("unexpected privileged call")
		return nil
	})

	err := cm.InstallCert()
	if err == nil {
		t.Fatal("InstallCert must NOT silently succeed via basic-policy fallback when SSL verification explicitly fails")
	}
	if !strings.Contains(err.Error(), "SSL") || !strings.Contains(err.Error(), "CSSMERR_TP_NOT_TRUSTED") {
		t.Fatalf("expected clear SSL verification error, got: %v", err)
	}
}

func TestDarwinVerifyCertSSLChainFallsBackOnlyOnLeafGenerationError(t *testing.T) {
	cm := NewCertManager(t.TempDir())
	if err := cm.GenerateCACert(); err != nil {
		t.Fatal(err)
	}
	// Remove private key so ephemeral leaf signing fails unexpectedly, while ca.crt stays intact.
	if err := os.Remove(cm.KeyPath); err != nil {
		t.Fatal(err)
	}

	var sawBasicVerify bool
	mockDarwinRunners(t, func(name string, args ...string) (string, error) {
		if args[0] == "verify-cert" && containsArg(args, "basic") {
			sawBasicVerify = true
			return "", nil
		}
		return "", fmt.Errorf("unexpected command: %v", args)
	}, nil)

	if err := cm.verifyCertSSLChainLocked(); err != nil {
		t.Fatalf("expected basic fallback to succeed when leaf generation fails, got: %v", err)
	}
	if !sawBasicVerify {
		t.Fatal("expected basic verify-cert fallback when leaf generation failed")
	}
}

func TestDarwinUninstallCertRemovesOrphanTrustWhenLocalCertRegenerated(t *testing.T) {
	// Generate a NEW local ca.crt in cm.
	cm := NewCertManager(t.TempDir())
	if err := cm.GenerateCACert(); err != nil {
		t.Fatal(err)
	}

	// Generate a DIFFERENT old orphan CA cert representing a previously installed root.
	oldCM := NewCertManager(t.TempDir())
	if err := oldCM.GenerateCACert(); err != nil {
		t.Fatal(err)
	}
	oldCertPEM, err := os.ReadFile(oldCM.CertPath)
	if err != nil {
		t.Fatal(err)
	}
	oldCert, _, err := oldCM.LoadCACert()
	if err != nil {
		t.Fatal(err)
	}
	oldSum := sha1.Sum(oldCert.Raw)
	oldSHA1 := strings.ToUpper(hex.EncodeToString(oldSum[:]))

	var removedTempMatchesOld bool
	var privCalls [][]string

	mockDarwinRunners(t, func(name string, args ...string) (string, error) {
		switch args[0] {
		case "login-keychain":
			return `"/Users/tester/Library/Keychains/login.keychain-db"`, nil
		case "dump-trust-settings":
			if containsArg(args, "-d") {
				return "Cert 0: EasyDownload Root CA\n", nil
			}
			return "", errors.New("No Trust Settings were found")
		case "find-certificate":
			if containsArg(args, darwinSystemKeychainPath) {
				if containsArg(args, "-p") {
					return string(oldCertPEM), nil
				}
				return "SHA-1 hash: " + oldSHA1 + "\n", nil
			}
			return "", errors.New("not found")
		case "remove-trusted-cert":
			if !containsArg(args, "-d") {
				t.Fatalf("expected -d for admin trust removal, got: %v", args)
			}
			targetPath := args[len(args)-1]
			if targetPath == cm.CertPath {
				return "", errors.New("SecTrustSettingsRemoveTrustSettings: The specified item could not be found in the keychain.")
			}
			data, readErr := os.ReadFile(targetPath)
			if readErr != nil {
				return "", readErr
			}
			if strings.TrimSpace(string(data)) == strings.TrimSpace(string(oldCertPEM)) {
				removedTempMatchesOld = true
				return "", nil
			}
			return "", errors.New("unexpected cert PEM")
		default:
			return "", fmt.Errorf("unexpected command: %v", args)
		}
	}, func(commands ...[]string) error {
		privCalls = append(privCalls, commands...)
		return nil
	})

	if err := cm.UninstallCert(); err != nil {
		t.Fatalf("UninstallCert failed when local ca.crt was regenerated: %v", err)
	}
	if !removedTempMatchesOld {
		t.Fatal("expected remove-trusted-cert -d to be invoked with exported old orphan cert PEM")
	}
	if len(privCalls) != 1 || !containsArg(privCalls[0], "delete-certificate") || !containsArg(privCalls[0], oldSHA1) {
		t.Fatalf("expected System.keychain old orphan %s to be deleted, got: %#v", oldSHA1, privCalls)
	}
}

func TestDarwinUninstallCertRemovesTrustForBothLocalAndOrphanInSameKeychain(t *testing.T) {
	cm := NewCertManager(t.TempDir())
	if err := cm.GenerateCACert(); err != nil {
		t.Fatal(err)
	}
	localCertPEM, err := os.ReadFile(cm.CertPath)
	if err != nil {
		t.Fatal(err)
	}
	localCert, _, err := cm.LoadCACert()
	if err != nil {
		t.Fatal(err)
	}
	localSum := sha1.Sum(localCert.Raw)
	localSHA1 := strings.ToUpper(hex.EncodeToString(localSum[:]))

	oldCM := NewCertManager(t.TempDir())
	if err := oldCM.GenerateCACert(); err != nil {
		t.Fatal(err)
	}
	oldCertPEM, err := os.ReadFile(oldCM.CertPath)
	if err != nil {
		t.Fatal(err)
	}
	oldCert, _, err := oldCM.LoadCACert()
	if err != nil {
		t.Fatal(err)
	}
	oldSum := sha1.Sum(oldCert.Raw)
	oldSHA1 := strings.ToUpper(hex.EncodeToString(oldSum[:]))

	loginKC := "/Users/tester/Library/Keychains/login.keychain-db"
	var removedLocal, removedOrphan bool
	var deletedHashes []string

	mockDarwinRunners(t, func(name string, args ...string) (string, error) {
		switch args[0] {
		case "login-keychain":
			return fmt.Sprintf(`"%s"`, loginKC), nil
		case "dump-trust-settings":
			if !containsArg(args, "-d") {
				return "Cert 0: EasyDownload Root CA\nCert 1: EasyDownload Root CA\n", nil
			}
			return "", errors.New("No Trust Settings were found")
		case "find-certificate":
			if containsArg(args, loginKC) {
				if containsArg(args, "-p") {
					return string(oldCertPEM) + "\n" + string(localCertPEM), nil
				}
				return "SHA-1 hash: " + oldSHA1 + "\nSHA-1 hash: " + localSHA1 + "\n", nil
			}
			return "", errors.New("not found")
		case "remove-trusted-cert":
			targetPath := args[len(args)-1]
			if targetPath == cm.CertPath {
				removedLocal = true
				return "", nil
			}
			data, readErr := os.ReadFile(targetPath)
			if readErr != nil {
				return "", readErr
			}
			if strings.TrimSpace(string(data)) == strings.TrimSpace(string(oldCertPEM)) {
				removedOrphan = true
				return "", nil
			}
			return "", errors.New("unexpected cert")
		case "delete-certificate":
			for i, a := range args {
				if a == "-Z" && i+1 < len(args) {
					deletedHashes = append(deletedHashes, args[i+1])
				}
			}
			return "", nil
		default:
			return "", fmt.Errorf("unexpected command: %v", args)
		}
	}, func(commands ...[]string) error {
		t.Fatal("unexpected privileged call")
		return nil
	})

	if err := cm.UninstallCert(); err != nil {
		t.Fatalf("UninstallCert returned error: %v", err)
	}
	if !removedLocal || !removedOrphan {
		t.Fatalf("expected trust removal for BOTH local (%v) and orphan (%v) certs", removedLocal, removedOrphan)
	}
	if !containsArg(deletedHashes, localSHA1) || !containsArg(deletedHashes, oldSHA1) {
		t.Fatalf("expected both SHA-1 hashes deleted from login keychain, got: %#v", deletedHashes)
	}
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}
