package version

import "strings"

// Build-time metadata. Release builds override these values with -ldflags:
//
//	-X EasyDownload/internal/version.Version=2.1.0
//	-X EasyDownload/internal/version.Commit=<git-sha>
//	-X EasyDownload/internal/version.BuildTime=<rfc3339>
//	-X EasyDownload/internal/version.UpdatePublicKey=<base64-ed25519-pubkey>
var (
	Version         = "2.0.1"
	Commit          = ""
	BuildTime       = ""
	UpdatePublicKey = ""
)

// DefaultRepo is the canonical GitHub repository used for release distribution
// and update checks.
const DefaultRepo = "BlueOcean223/EasyDownload"

// AppVersion returns the normalized semantic version of the running binary.
func AppVersion() string {
	v := strings.TrimSpace(Version)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if v == "" {
		return "0.0.0-dev"
	}
	return v
}

// EffectiveUpdatePublicKey returns the trimmed Ed25519 public key (base64)
// embedded in the binary for update manifest verification.
func EffectiveUpdatePublicKey() string {
	return strings.TrimSpace(UpdatePublicKey)
}

// HasUpdatePublicKey reports whether this build includes a pinned Ed25519
// public key for cryptographic update verification.
func HasUpdatePublicKey() bool {
	return EffectiveUpdatePublicKey() != ""
}
