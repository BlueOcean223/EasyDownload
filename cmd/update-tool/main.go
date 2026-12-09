package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"EasyDownload/internal/updater"
	"EasyDownload/internal/version"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "update-tool: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stderr)
		return fmt.Errorf("missing subcommand")
	}

	switch args[0] {
	case "keygen":
		return runKeygen(args[1:], stdout)
	case "pubkey":
		return runPubkey(args[1:], stdout)
	case "manifest":
		return runManifest(args[1:], stdout)
	case "sign":
		return runSign(args[1:], stdout)
	case "verify":
		return runVerify(args[1:], stdout)
	case "-h", "--help", "help":
		printUsage(stdout)
		return nil
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: update-tool <command> [flags]

Commands:
  keygen    Generate a new Ed25519 signing keypair for EasyDownload updates
  pubkey    Derive and print the base64 Ed25519 public key from UPDATE_SIGNING_KEY
  manifest  Generate latest.json and SHA256SUMS.txt from built release assets
  sign      Sign latest.json with Ed25519 into latest.json.sig
  verify    Verify latest.json against latest.json.sig and public key`)
}

func runKeygen(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "output keys as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("generate ed25519 keypair: %w", err)
	}
	seedB64 := base64.StdEncoding.EncodeToString(priv.Seed())
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	if *jsonOut {
		payload := map[string]string{
			"privateKey": seedB64,
			"publicKey":  pubB64,
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}

	fmt.Fprintf(stdout, "UPDATE_SIGNING_KEY (GitHub Actions Secret - KEEP SECRET):\n%s\n\n", seedB64)
	fmt.Fprintf(stdout, "UPDATE_PUBLIC_KEY (embed in internal/version/version.go or auto-derived in CI):\n%s\n", pubB64)
	return nil
}

func runPubkey(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("pubkey", flag.ContinueOnError)
	keyFlag := fs.String("key", "", "base64 Ed25519 private key (defaults to UPDATE_SIGNING_KEY env)")
	expectedFlag := fs.String("expected", "", "optional expected base64 public key to verify against")
	if err := fs.Parse(args); err != nil {
		return err
	}

	keyStr := strings.TrimSpace(*keyFlag)
	if keyStr == "" {
		keyStr = strings.TrimSpace(os.Getenv("UPDATE_SIGNING_KEY"))
	}
	if keyStr == "" {
		return fmt.Errorf("missing private key (--key or UPDATE_SIGNING_KEY)")
	}
	priv, err := updater.ParsePrivateKey(keyStr)
	if err != nil {
		return err
	}
	pub := priv.Public().(ed25519.PublicKey)
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	if expected := strings.TrimSpace(*expectedFlag); expected != "" {
		expectedKey, err := updater.ParsePublicKey(expected)
		if err != nil {
			return fmt.Errorf("invalid --expected public key: %w", err)
		}
		if !pub.Equal(expectedKey) {
			return fmt.Errorf("derived public key does not match --expected public key")
		}
	}

	fmt.Fprintln(stdout, pubB64)
	return nil
}

func runManifest(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("manifest", flag.ContinueOnError)
	verFlag := fs.String("version", "", "release semantic version (e.g. 2.1.0)")
	tagFlag := fs.String("tag", "", "git release tag (e.g. v2.1.0)")
	repoFlag := fs.String("repo", version.DefaultRepo, "GitHub repository owner/name")
	assetsDirFlag := fs.String("assets-dir", "", "directory containing built release files")
	notesFileFlag := fs.String("notes-file", "", "optional markdown file with release notes")
	outFlag := fs.String("out", "", "output manifest path (default <assets-dir>/latest.json)")
	checksumsOutFlag := fs.String("checksums-out", "", "output SHA256SUMS path (default <assets-dir>/SHA256SUMS.txt)")
	publishedAtFlag := fs.String("published-at", "", "RFC3339 timestamp (defaults to current UTC time)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	tag := strings.TrimSpace(*tagFlag)
	ver := strings.TrimSpace(*verFlag)
	if ver == "" && tag != "" {
		ver = strings.TrimPrefix(strings.TrimPrefix(tag, "v"), "V")
	}
	if tag == "" && ver != "" {
		tag = "v" + ver
	}
	if ver == "" || tag == "" {
		return fmt.Errorf("--version or --tag is required")
	}
	if _, err := updater.ParseSemVer(ver); err != nil {
		return fmt.Errorf("invalid --version %q: %w", ver, err)
	}

	assetsDir := strings.TrimSpace(*assetsDirFlag)
	if assetsDir == "" {
		return fmt.Errorf("--assets-dir is required")
	}

	repo := strings.Trim(strings.TrimSpace(*repoFlag), "/")
	if repo == "" {
		return fmt.Errorf("--repo cannot be empty")
	}

	publishedAt := strings.TrimSpace(*publishedAtFlag)
	if publishedAt == "" {
		publishedAt = time.Now().UTC().Format(time.RFC3339)
	}

	var releaseNotes string
	if notesPath := strings.TrimSpace(*notesFileFlag); notesPath != "" {
		rawNotes, err := os.ReadFile(notesPath)
		if err != nil {
			if !os.IsNotExist(err) {
				return fmt.Errorf("read notes file: %w", err)
			}
		} else {
			releaseNotes = strings.TrimSpace(string(rawNotes))
		}
	}

	keys := make([]string, 0, len(updater.KnownReleaseAssetFiles))
	for key := range updater.KnownReleaseAssetFiles {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	assets := make(map[string]updater.ManifestAsset)
	type checksumEntry struct {
		name   string
		sha256 string
	}
	checksums := make([]checksumEntry, 0, len(keys))

	for _, key := range keys {
		fileName := updater.KnownReleaseAssetFiles[key]
		fullPath := filepath.Join(assetsDir, fileName)
		info, err := os.Stat(fullPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("stat asset %s: %w", fileName, err)
		}
		if info.IsDir() {
			continue
		}
		sum, size, err := updater.ComputeFileSHA256(fullPath)
		if err != nil {
			return fmt.Errorf("hash asset %s: %w", fileName, err)
		}
		assets[key] = updater.ManifestAsset{
			Name:   fileName,
			URL:    fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", repo, tag, fileName),
			Size:   size,
			SHA256: sum,
		}
		checksums = append(checksums, checksumEntry{name: fileName, sha256: sum})
	}

	if len(assets) == 0 {
		return fmt.Errorf("no known release assets found in %s", assetsDir)
	}

	manifest := updater.Manifest{
		SchemaVersion: updater.ManifestSchemaVersion,
		Version:       ver,
		Tag:           tag,
		PublishedAt:   publishedAt,
		ReleaseURL:    fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, tag),
		ReleaseNotes:  releaseNotes,
		Assets:        assets,
	}
	if err := updater.ValidateManifest(&manifest, false); err != nil {
		return fmt.Errorf("generated manifest failed validation: %w", err)
	}

	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	raw = append(raw, '\n')

	outPath := strings.TrimSpace(*outFlag)
	if outPath == "" {
		outPath = filepath.Join(assetsDir, "latest.json")
	}
	if err := os.WriteFile(outPath, raw, 0644); err != nil {
		return fmt.Errorf("write manifest %s: %w", outPath, err)
	}

	sort.Slice(checksums, func(i, j int) bool { return checksums[i].name < checksums[j].name })
	var sb strings.Builder
	for _, entry := range checksums {
		fmt.Fprintf(&sb, "%s  %s\n", entry.sha256, entry.name)
	}
	checksumsOut := strings.TrimSpace(*checksumsOutFlag)
	if checksumsOut == "" {
		checksumsOut = filepath.Join(assetsDir, "SHA256SUMS.txt")
	}
	if err := os.WriteFile(checksumsOut, []byte(sb.String()), 0644); err != nil {
		return fmt.Errorf("write checksums %s: %w", checksumsOut, err)
	}

	fmt.Fprintf(stdout, "wrote %s (%d assets) and %s\n", outPath, len(assets), checksumsOut)
	return nil
}

func runSign(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	inFlag := fs.String("in", "", "path to latest.json")
	outFlag := fs.String("out", "", "output signature path (default <in>.sig)")
	keyFlag := fs.String("key", "", "base64 Ed25519 private key (defaults to UPDATE_SIGNING_KEY env)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	inPath := strings.TrimSpace(*inFlag)
	if inPath == "" {
		return fmt.Errorf("--in is required")
	}
	raw, err := os.ReadFile(inPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", inPath, err)
	}
	if _, err := updater.ParseAndValidateManifest(raw, false); err != nil {
		return fmt.Errorf("refusing to sign invalid manifest: %w", err)
	}

	keyStr := strings.TrimSpace(*keyFlag)
	if keyStr == "" {
		keyStr = strings.TrimSpace(os.Getenv("UPDATE_SIGNING_KEY"))
	}
	if keyStr == "" {
		return fmt.Errorf("missing private key (--key or UPDATE_SIGNING_KEY)")
	}
	priv, err := updater.ParsePrivateKey(keyStr)
	if err != nil {
		return err
	}

	sig := updater.SignManifest(raw, priv)
	pubB64 := base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	if err := updater.VerifyManifestSignature(raw, sig, pubB64); err != nil {
		return fmt.Errorf("self-verify signature failed: %w", err)
	}

	outPath := strings.TrimSpace(*outFlag)
	if outPath == "" {
		outPath = inPath + ".sig"
	}
	if err := os.WriteFile(outPath, []byte(sig+"\n"), 0644); err != nil {
		return fmt.Errorf("write signature %s: %w", outPath, err)
	}

	fmt.Fprintf(stdout, "signed %s -> %s\n", inPath, outPath)
	return nil
}

func runVerify(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	inFlag := fs.String("in", "", "path to latest.json")
	sigFlag := fs.String("sig", "", "path to latest.json.sig (default <in>.sig)")
	pubFlag := fs.String("pubkey", "", "base64 Ed25519 public key")
	keyFlag := fs.String("key", "", "optional private key to derive public key from (defaults to UPDATE_SIGNING_KEY if --pubkey omitted)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	inPath := strings.TrimSpace(*inFlag)
	if inPath == "" {
		return fmt.Errorf("--in is required")
	}
	sigPath := strings.TrimSpace(*sigFlag)
	if sigPath == "" {
		sigPath = inPath + ".sig"
	}

	raw, err := os.ReadFile(inPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", inPath, err)
	}
	sigBytes, err := os.ReadFile(sigPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", sigPath, err)
	}

	pubB64 := strings.TrimSpace(*pubFlag)
	if pubB64 == "" {
		keyStr := strings.TrimSpace(*keyFlag)
		if keyStr == "" {
			keyStr = strings.TrimSpace(os.Getenv("UPDATE_SIGNING_KEY"))
		}
		if keyStr == "" {
			return fmt.Errorf("--pubkey or --key/UPDATE_SIGNING_KEY is required")
		}
		priv, err := updater.ParsePrivateKey(keyStr)
		if err != nil {
			return err
		}
		pubB64 = base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	}

	if err := updater.VerifyManifestSignature(raw, string(sigBytes), pubB64); err != nil {
		return err
	}
	manifest, err := updater.ParseAndValidateManifest(raw, false)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "verified %s (%s, %d assets)\n", inPath, manifest.Tag, len(manifest.Assets))
	return nil
}
