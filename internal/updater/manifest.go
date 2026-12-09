package updater

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	maxManifestBytes  = 1 << 20   // 1 MiB
	maxSignatureBytes = 1024      // 1 KiB
	maxAssetBytes     = 512 << 20 // 512 MiB
)

// SemVer represents a Semantic Version 2.0.0 identifier.
type SemVer struct {
	Major      int
	Minor      int
	Patch      int
	PreRelease []string
}

// ParseSemVer parses a version string such as "2.1.0", "v2.1.0", or "v2.1.0-rc.1+build".
func ParseSemVer(raw string) (SemVer, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return SemVer{}, fmt.Errorf("empty version string")
	}

	// Strip build metadata (+...) per SemVer 2.0.0 precedence rules.
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}

	var preParts []string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		preStr := s[idx+1:]
		if preStr == "" {
			return SemVer{}, fmt.Errorf("empty prerelease identifier in %q", raw)
		}
		preParts = strings.Split(preStr, ".")
		for _, part := range preParts {
			if part == "" {
				return SemVer{}, fmt.Errorf("invalid prerelease identifier in %q", raw)
			}
		}
		s = s[:idx]
	}

	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return SemVer{}, fmt.Errorf("invalid semantic version %q", raw)
	}
	nums := [3]int{}
	for i, part := range parts {
		if part == "" {
			return SemVer{}, fmt.Errorf("empty numeric component in %q", raw)
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return SemVer{}, fmt.Errorf("invalid numeric component %q in %q", part, raw)
		}
		nums[i] = n
	}

	return SemVer{
		Major:      nums[0],
		Minor:      nums[1],
		Patch:      nums[2],
		PreRelease: preParts,
	}, nil
}

// Compare returns -1 if v < other, 0 if equal, or +1 if v > other.
func (v SemVer) Compare(other SemVer) int {
	if v.Major != other.Major {
		return compareInt(v.Major, other.Major)
	}
	if v.Minor != other.Minor {
		return compareInt(v.Minor, other.Minor)
	}
	if v.Patch != other.Patch {
		return compareInt(v.Patch, other.Patch)
	}

	// No prerelease has higher precedence than a prerelease.
	if len(v.PreRelease) == 0 && len(other.PreRelease) == 0 {
		return 0
	}
	if len(v.PreRelease) == 0 {
		return 1
	}
	if len(other.PreRelease) == 0 {
		return -1
	}

	minLen := len(v.PreRelease)
	if len(other.PreRelease) < minLen {
		minLen = len(other.PreRelease)
	}
	for i := 0; i < minLen; i++ {
		a, b := v.PreRelease[i], other.PreRelease[i]
		if a == b {
			continue
		}
		aNum, aErr := strconv.Atoi(a)
		bNum, bErr := strconv.Atoi(b)
		switch {
		case aErr == nil && bErr == nil:
			return compareInt(aNum, bNum)
		case aErr == nil:
			// Numeric identifiers always have lower precedence than non-numeric.
			return -1
		case bErr == nil:
			return 1
		default:
			if a < b {
				return -1
			}
			return 1
		}
	}
	return compareInt(len(v.PreRelease), len(other.PreRelease))
}

// CompareVersions compares two semantic version strings.
func CompareVersions(a, b string) (int, error) {
	va, err := ParseSemVer(a)
	if err != nil {
		return 0, err
	}
	vb, err := ParseSemVer(b)
	if err != nil {
		return 0, err
	}
	return va.Compare(vb), nil
}

func compareInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// ParsePrivateKey decodes a base64 Ed25519 private key (either 32-byte seed or 64-byte full key).
func ParsePrivateKey(encoded string) (ed25519.PrivateKey, error) {
	raw, err := decodeBase64Flexible(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode ed25519 private key: %w", err)
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, fmt.Errorf("invalid ed25519 private key length: got %d bytes (want %d or %d)", len(raw), ed25519.SeedSize, ed25519.PrivateKeySize)
	}
}

// ParsePublicKey decodes a base64 Ed25519 public key (32 bytes).
func ParsePublicKey(encoded string) (ed25519.PublicKey, error) {
	raw, err := decodeBase64Flexible(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode ed25519 public key: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("invalid ed25519 public key length: got %d bytes (want %d)", len(raw), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(raw), nil
}

// SignManifest computes the base64-encoded Ed25519 signature over rawManifest bytes.
func SignManifest(rawManifest []byte, privateKey ed25519.PrivateKey) string {
	sig := ed25519.Sign(privateKey, rawManifest)
	return base64.StdEncoding.EncodeToString(sig)
}

// VerifyManifestSignature verifies an Ed25519 base64 signature over exact manifest bytes.
func VerifyManifestSignature(rawManifest []byte, encodedSig string, encodedPubKey string) error {
	if len(rawManifest) == 0 {
		return fmt.Errorf("manifest payload is empty")
	}
	pubKey, err := ParsePublicKey(encodedPubKey)
	if err != nil {
		return err
	}
	sigBytes, err := decodeBase64Flexible(encodedSig)
	if err != nil {
		return fmt.Errorf("decode manifest signature: %w", err)
	}
	if len(sigBytes) != ed25519.SignatureSize {
		return fmt.Errorf("invalid ed25519 signature length: got %d bytes (want %d)", len(sigBytes), ed25519.SignatureSize)
	}
	if !ed25519.Verify(pubKey, rawManifest, sigBytes) {
		return fmt.Errorf("manifest Ed25519 signature verification failed")
	}
	return nil
}

func decodeBase64Flexible(encoded string) ([]byte, error) {
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" {
		return nil, fmt.Errorf("empty base64 input")
	}
	if raw, err := base64.StdEncoding.DecodeString(trimmed); err == nil {
		return raw, nil
	}
	return base64.RawStdEncoding.DecodeString(trimmed)
}

// ParseAndValidateManifest parses latest.json and validates every field and asset URL.
func ParseAndValidateManifest(raw []byte, allowUnsafeTestURLs bool) (*Manifest, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("manifest is empty")
	}
	if len(raw) > maxManifestBytes {
		return nil, fmt.Errorf("manifest exceeds maximum size (%d bytes)", maxManifestBytes)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse manifest JSON: %w", err)
	}
	if err := ValidateManifest(&m, allowUnsafeTestURLs); err != nil {
		return nil, err
	}
	return &m, nil
}

// ValidateManifest checks schema version, semver, asset metadata, and URL allowlist.
func ValidateManifest(m *Manifest, allowUnsafeTestURLs bool) error {
	if m == nil {
		return fmt.Errorf("manifest is nil")
	}
	if m.SchemaVersion != ManifestSchemaVersion {
		return fmt.Errorf("unsupported manifest schemaVersion %d", m.SchemaVersion)
	}
	if _, err := ParseSemVer(m.Version); err != nil {
		return fmt.Errorf("invalid manifest version: %w", err)
	}
	if strings.TrimSpace(m.Tag) == "" {
		return fmt.Errorf("manifest tag is required")
	}
	if m.ReleaseURL != "" {
		if err := validateExternalURL(m.ReleaseURL, allowUnsafeTestURLs); err != nil {
			return fmt.Errorf("invalid releaseUrl: %w", err)
		}
	}
	if len(m.Assets) == 0 {
		return fmt.Errorf("manifest contains no assets")
	}
	for key, asset := range m.Assets {
		if err := validateAssetFilename(asset.Name); err != nil {
			return fmt.Errorf("asset %q invalid name: %w", key, err)
		}
		if asset.Size <= 0 || asset.Size > maxAssetBytes {
			return fmt.Errorf("asset %q has invalid size %d", key, asset.Size)
		}
		if !isValidSHA256Hex(asset.SHA256) {
			return fmt.Errorf("asset %q has invalid sha256", key)
		}
		if err := validateExternalURL(asset.URL, allowUnsafeTestURLs); err != nil {
			return fmt.Errorf("asset %q invalid url: %w", key, err)
		}
	}
	return nil
}

func validateAssetFilename(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != name {
		return fmt.Errorf("empty or padded filename")
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." || strings.Contains(name, "..") {
		return fmt.Errorf("path traversal in filename %q", name)
	}
	if filepath.Base(name) != name {
		return fmt.Errorf("filename must be a single path segment: %q", name)
	}
	return nil
}

func isValidSHA256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// AllowedUpdateHost reports whether host is an official GitHub release host.
func AllowedUpdateHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(host, ".")))
	switch h {
	case "github.com",
		"api.github.com",
		"objects.githubusercontent.com",
		"objects-origin.githubusercontent.com",
		"release-assets.githubusercontent.com",
		"github-releases.githubusercontent.com":
		return true
	default:
		return false
	}
}

func validateExternalURL(rawURL string, allowUnsafeTestURLs bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("parse url: %w", err)
	}
	if u.Host == "" || strings.TrimSpace(u.Hostname()) == "" {
		return fmt.Errorf("missing host")
	}
	scheme := strings.ToLower(u.Scheme)
	if allowUnsafeTestURLs {
		if scheme != "http" && scheme != "https" {
			return fmt.Errorf("unsupported scheme %q", u.Scheme)
		}
		return nil
	}
	if scheme != "https" {
		return fmt.Errorf("update url must use https, got %q", u.Scheme)
	}
	if !AllowedUpdateHost(u.Hostname()) {
		return fmt.Errorf("update host %q is not in allowlist", u.Hostname())
	}
	return nil
}

// ComputeFileSHA256 computes the lowercase hex SHA-256 digest and byte size of a file.
func ComputeFileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
