// Package updater implements EasyDownload's signed in-app auto-updater and
// headless post-exit replacement helper.
//
// Manifests (latest.json) and detached Ed25519 signatures (latest.json.sig) are
// fetched from static GitHub Release download URLs using the configured upstream
// proxy or system proxy. All manifest and asset URLs, including every redirect
// hop, are restricted to HTTPS on the official GitHub host allowlist.
//
// Release builds carrying an embedded public key (internal/version.UpdatePublicKey)
// fail closed when signatures are missing or invalid; development builds without
// a public key fall back to manual mode. Package downloads verify size limits
// and dual-stage SHA-256 checksums, reject Zip Slip paths and symlinks when
// extracting portable archives, and hand off installation to Windows NSIS silent
// upgrade, headless --apply-update atomic replacement (Windows portable / macOS
// .app), or manual fallback in read-only/translocated environments. Post-update
// --cleanup-update removes only fixed app-managed staging/download paths and any
// adjacent .old backup.
package updater
