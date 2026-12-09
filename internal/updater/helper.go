package updater

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"EasyDownload/internal/utils"
)

// HandleHelperCLI checks os.Args at process startup before Wails initializes.
//
// Supported flags:
//   - --apply-update: executes the headless atomic replacement helper and exits.
//   - --cleanup-update: schedules safe best-effort cleanup of updater staging
//     artifacts inside the application data directory and lets the app launch.
func HandleHelperCLI(args []string) (handled bool, exitCode int) {
	if len(args) <= 1 {
		return false, 0
	}

	if args[1] == "--apply-update" {
		if err := runApplyUpdateHelper(args[2:]); err != nil {
			logHelperError("apply-update failed: %v", err)
			return true, 1
		}
		return true, 0
	}

	for _, arg := range args[1:] {
		if arg == "--cleanup-update" {
			go func() {
				time.Sleep(1500 * time.Millisecond)
				CleanupPostUpdateArtifacts(utils.GetAppDataDir())
			}()
			break
		}
	}

	return false, 0
}

// CleanupPostUpdateArtifacts safely removes temporary updater staging files and
// any Windows portable .old backup adjacent to the running executable.
func CleanupPostUpdateArtifacts(appDataDir string) {
	if strings.TrimSpace(appDataDir) != "" {
		_ = os.RemoveAll(filepath.Join(appDataDir, "updates", "staging"))
		_ = os.RemoveAll(filepath.Join(appDataDir, "updates", "downloads"))
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		oldBackup := exe + ".old"
		if info, statErr := os.Lstat(oldBackup); statErr == nil && info.Mode().IsRegular() {
			_ = os.Remove(oldBackup)
		}
	}
}

func runApplyUpdateHelper(args []string) error {
	fs := flag.NewFlagSet("apply-update", flag.ContinueOnError)
	modeFlag := fs.String("mode", "", "install mode (macos_bundle or windows_portable)")
	pidFlag := fs.Int("pid", 0, "PID of the running EasyDownload process to wait for")
	sourceFlag := fs.String("source", "", "staged update binary or .app bundle path")
	targetFlag := fs.String("target", "", "installed binary or .app bundle path to replace")
	relaunchFlag := fs.Bool("relaunch", true, "relaunch EasyDownload after replacement")
	if err := fs.Parse(args); err != nil {
		return err
	}

	mode := InstallMode(strings.TrimSpace(*modeFlag))
	source := filepath.Clean(strings.TrimSpace(*sourceFlag))
	target := filepath.Clean(strings.TrimSpace(*targetFlag))
	if source == "" || target == "" || !filepath.IsAbs(source) || !filepath.IsAbs(target) {
		return fmt.Errorf("source and target must be non-empty absolute paths")
	}

	if *pidFlag > 0 {
		logHelperInfo("waiting for parent process %d to exit", *pidFlag)
		if err := waitForPIDExit(*pidFlag, 30*time.Second); err != nil {
			return err
		}
	}

	switch mode {
	case InstallModeMacOSBundle:
		return applyMacOSBundleSwap(source, target, *relaunchFlag, copyBundleDir, relaunchMacApp)
	case InstallModeWindowsPortable:
		return applyWindowsExecutableSwap(source, target, *relaunchFlag, relaunchWindowsExe)
	default:
		return fmt.Errorf("unsupported helper install mode: %q", mode)
	}
}

func applyMacOSBundleSwap(
	sourceApp string,
	targetApp string,
	relaunch bool,
	copyFn func(src, dst string) error,
	relaunchFn func(appPath string) error,
) error {
	if err := validateMacAppBundle(sourceApp); err != nil {
		return fmt.Errorf("invalid staged app bundle: %w", err)
	}
	if !strings.HasSuffix(targetApp, ".app") {
		return fmt.Errorf("target path must be a .app bundle: %s", targetApp)
	}
	targetInfo, err := os.Lstat(targetApp)
	if err != nil {
		return fmt.Errorf("stat target bundle: %w", err)
	}
	if targetInfo.Mode()&os.ModeSymlink != 0 || !targetInfo.IsDir() {
		return fmt.Errorf("target bundle must be a real directory: %s", targetApp)
	}

	parentDir := filepath.Dir(targetApp)
	suffix := randomHexSuffix()
	stagedSibling := filepath.Join(parentDir, fmt.Sprintf(".EasyDownload-update-%s.app", suffix))
	backupBundle := filepath.Join(parentDir, fmt.Sprintf(".EasyDownload-backup-%s.app", suffix))

	if err := copyFn(sourceApp, stagedSibling); err != nil {
		_ = os.RemoveAll(stagedSibling)
		return fmt.Errorf("stage sibling app bundle: %w", err)
	}
	if err := validateMacAppBundle(stagedSibling); err != nil {
		_ = os.RemoveAll(stagedSibling)
		return fmt.Errorf("staged sibling bundle validation failed: %w", err)
	}

	if err := os.Rename(targetApp, backupBundle); err != nil {
		_ = os.RemoveAll(stagedSibling)
		return fmt.Errorf("move current bundle to backup: %w", err)
	}
	if err := os.Rename(stagedSibling, targetApp); err != nil {
		// Roll back immediately so the user never loses a working installation.
		if rbErr := os.Rename(backupBundle, targetApp); rbErr != nil {
			logHelperError("rollback rename failed: %v", rbErr)
		}
		_ = os.RemoveAll(stagedSibling)
		return fmt.Errorf("activate new bundle: %w", err)
	}

	// New bundle is live; backup removal is best-effort.
	if err := os.RemoveAll(backupBundle); err != nil {
		logHelperError("cleanup backup bundle failed: %v", err)
	}

	if relaunch && relaunchFn != nil {
		if err := relaunchFn(targetApp); err != nil {
			logHelperError("relaunch updated app failed: %v", err)
			return err
		}
	}
	logHelperInfo("macOS bundle updated successfully: %s", targetApp)
	return nil
}

func applyWindowsExecutableSwap(
	sourceExe string,
	targetExe string,
	relaunch bool,
	relaunchFn func(exePath string) error,
) error {
	srcInfo, err := os.Lstat(sourceExe)
	if err != nil {
		return fmt.Errorf("stat staged binary: %w", err)
	}
	if !srcInfo.Mode().IsRegular() {
		return fmt.Errorf("staged binary is not a regular file: %s", sourceExe)
	}
	targetInfo, err := os.Lstat(targetExe)
	if err != nil {
		return fmt.Errorf("stat target binary: %w", err)
	}
	if targetInfo.Mode()&os.ModeSymlink != 0 || !targetInfo.Mode().IsRegular() {
		return fmt.Errorf("target binary must be a regular file: %s", targetExe)
	}

	targetDir := filepath.Dir(targetExe)
	stagedNew := filepath.Join(targetDir, fmt.Sprintf(".EasyDownload-new-%s.exe", randomHexSuffix()))
	backupOld := targetExe + ".old"

	if err := copyFileAtomic(sourceExe, stagedNew, 0755); err != nil {
		return fmt.Errorf("copy staged binary into target dir: %w", err)
	}

	// Retry briefly in case antivirus or OS still holds a transient lock on targetExe.
	_ = os.Remove(backupOld)
	var moveErr error
	for attempt := 0; attempt < 40; attempt++ {
		moveErr = os.Rename(targetExe, backupOld)
		if moveErr == nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if moveErr != nil {
		_ = os.Remove(stagedNew)
		return fmt.Errorf("move current executable to backup: %w", moveErr)
	}

	if err := os.Rename(stagedNew, targetExe); err != nil {
		if rbErr := os.Rename(backupOld, targetExe); rbErr != nil {
			logHelperError("rollback executable failed: %v", rbErr)
		}
		_ = os.Remove(stagedNew)
		return fmt.Errorf("activate new executable: %w", err)
	}

	if relaunch && relaunchFn != nil {
		if err := relaunchFn(targetExe); err != nil {
			logHelperError("relaunch updated executable failed: %v", err)
			return err
		}
	}
	logHelperInfo("windows portable binary updated successfully: %s", targetExe)
	return nil
}

func validateMacAppBundle(bundlePath string) error {
	if !strings.HasSuffix(bundlePath, ".app") {
		return fmt.Errorf("not a .app directory: %s", bundlePath)
	}
	info, err := os.Lstat(bundlePath)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("bundle is not a real directory: %s", bundlePath)
	}
	plistPath := filepath.Join(bundlePath, "Contents", "Info.plist")
	if st, err := os.Lstat(plistPath); err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("bundle missing Contents/Info.plist")
	}
	binPath := filepath.Join(bundlePath, "Contents", "MacOS", "EasyDownload")
	st, err := os.Lstat(binPath)
	if err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("bundle missing Contents/MacOS/EasyDownload")
	}
	return nil
}

// extractSingleBinaryFromZip safely extracts a single expected executable from a
// zip archive, rejecting path traversal, symlinks, and oversized entries.
func extractSingleBinaryFromZip(zipPath, expectedName, destPath string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("open zip archive: %w", err)
	}
	defer reader.Close()

	var match *zip.File
	for _, f := range reader.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("zip archive contains unexpected symlink entry: %s", f.Name)
		}
		cleaned := filepath.ToSlash(filepath.Clean(f.Name))
		if strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") || cleaned == ".." {
			return fmt.Errorf("zip archive contains unsafe path traversal entry: %s", f.Name)
		}
		base := filepath.Base(cleaned)
		if strings.EqualFold(base, expectedName) && strings.Count(cleaned, "/") <= 1 {
			match = f
			break
		}
	}
	if match == nil {
		return fmt.Errorf("zip archive does not contain %s", expectedName)
	}
	if match.UncompressedSize64 == 0 || match.UncompressedSize64 > uint64(maxAssetBytes) {
		return fmt.Errorf("zip entry %s has invalid uncompressed size %d", match.Name, match.UncompressedSize64)
	}

	rc, err := match.Open()
	if err != nil {
		return fmt.Errorf("open zip entry %s: %w", match.Name, err)
	}
	defer rc.Close()

	if err := os.MkdirAll(filepath.Dir(destPath), 0700); err != nil {
		return err
	}
	tmpPath := destPath + ".part"
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, io.LimitReader(rc, maxAssetBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return closeErr
	}
	if written == 0 || written > maxAssetBytes {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("extracted binary size out of bounds: %d", written)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func copyFileAtomic(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".easydownload-update-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func sanitizeVersionDir(versionStr string) string {
	var b strings.Builder
	for _, r := range versionStr {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		return "latest"
	}
	return out
}

func randomHexSuffix() string {
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}

func logHelperInfo(format string, args ...any) {
	writeHelperLog("INFO", format, args...)
}

func logHelperError(format string, args ...any) {
	writeHelperLog("ERROR", format, args...)
}

func writeHelperLog(level, format string, args ...any) {
	logDir := filepath.Join(utils.GetAppDataDir(), "logs")
	_ = os.MkdirAll(logDir, 0755)
	logPath := filepath.Join(logDir, "updater.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	msg := fmt.Sprintf(format, args...)
	_, _ = fmt.Fprintf(f, "%s [%s] %s\n", time.Now().Format(time.RFC3339), level, msg)
}
