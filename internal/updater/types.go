package updater

// ManifestSchemaVersion is the supported schema version of latest.json.
const ManifestSchemaVersion = 1

// Canonical asset keys inside Manifest.Assets.
const (
	AssetDarwinUniversalZip = "darwin-universal-zip"
	AssetDarwinUniversalDMG = "darwin-universal-dmg"
	AssetWindowsAMD64Setup  = "windows-amd64-setup"
	AssetWindowsAMD64Zip    = "windows-amd64-zip"
)

// KnownReleaseAssetFiles maps canonical asset keys to GitHub Release asset filenames.
var KnownReleaseAssetFiles = map[string]string{
	AssetDarwinUniversalZip: "EasyDownload-macos-universal.zip",
	AssetDarwinUniversalDMG: "EasyDownload-macos-universal.dmg",
	AssetWindowsAMD64Setup:  "EasyDownload-windows-amd64-setup.exe",
	AssetWindowsAMD64Zip:    "EasyDownload-windows-amd64.zip",
}

// Status describes the lifecycle state of the updater.
type Status string

const (
	StatusIdle        Status = "idle"
	StatusChecking    Status = "checking"
	StatusUpToDate    Status = "up_to_date"
	StatusAvailable   Status = "available"
	StatusDownloading Status = "downloading"
	StatusVerifying   Status = "verifying"
	StatusReady       Status = "ready"
	StatusApplying    Status = "applying"
	StatusError       Status = "error"
)

// InstallMode describes how an update can be applied on the current machine.
type InstallMode string

const (
	InstallModeWindowsNSIS     InstallMode = "windows_nsis"
	InstallModeWindowsPortable InstallMode = "windows_portable"
	InstallModeMacOSBundle     InstallMode = "macos_bundle"
	InstallModeManual          InstallMode = "manual"
)

// Manifest is the signed release metadata document published as latest.json.
type Manifest struct {
	SchemaVersion int                      `json:"schemaVersion"`
	Version       string                   `json:"version"`
	Tag           string                   `json:"tag"`
	PublishedAt   string                   `json:"publishedAt,omitempty"`
	ReleaseURL    string                   `json:"releaseUrl,omitempty"`
	ReleaseNotes  string                   `json:"releaseNotes,omitempty"`
	Assets        map[string]ManifestAsset `json:"assets"`
}

// ManifestAsset describes a downloadable release artifact in latest.json.
type ManifestAsset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// UpdateInfo is the public Wails DTO describing a discovered newer version.
type UpdateInfo struct {
	Version           string      `json:"version"`
	Tag               string      `json:"tag"`
	CurrentVersion    string      `json:"currentVersion"`
	PublishedAt       string      `json:"publishedAt,omitempty"`
	ReleaseURL        string      `json:"releaseUrl,omitempty"`
	ReleaseNotes      string      `json:"releaseNotes,omitempty"`
	AssetName         string      `json:"assetName,omitempty"`
	AssetSize         int64       `json:"assetSize,omitempty"`
	CanAutoInstall    bool        `json:"canAutoInstall"`
	InstallMode       InstallMode `json:"installMode"`
	SignatureVerified bool        `json:"signatureVerified"`
	ManualReason      string      `json:"manualReason,omitempty"`
}

// DownloadProgress reports byte-level progress while downloading an update package.
type DownloadProgress struct {
	BytesLoaded int64   `json:"bytesLoaded"`
	BytesTotal  int64   `json:"bytesTotal"`
	Percent     float64 `json:"percent"`
	Speed       float64 `json:"speed"`
}

// State is the authoritative, revisioned updater snapshot exposed over Wails.
type State struct {
	Status         Status            `json:"status"`
	CurrentVersion string            `json:"currentVersion"`
	Update         *UpdateInfo       `json:"update,omitempty"`
	Progress       *DownloadProgress `json:"progress,omitempty"`
	DownloadedPath string            `json:"downloadedPath,omitempty"`
	Error          string            `json:"error,omitempty"`
	CheckedAt      string            `json:"checkedAt,omitempty"`
	Revision       int64             `json:"revision"`
}

// InstallEnvironment describes the runtime installation layout discovered from
// the running executable path.
type InstallEnvironment struct {
	OS                string
	Arch              string
	ExecutablePath    string
	InstallDir        string
	BundlePath        string
	Mode              InstallMode
	DirWritable       bool
	RequiresElevation bool
	ManualReason      string
}
