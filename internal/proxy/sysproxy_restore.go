package proxy

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const proxyRestoreSchemaVersion = 1

type proxyRestoreRecord struct {
	Version   int             `json:"version"`
	Platform  string          `json:"platform"`
	Mode      string          `json:"mode"`
	SelfProxy string          `json:"selfProxy"`
	SelfPAC   string          `json:"selfPac,omitempty"`
	SavedAt   string          `json:"savedAt"`
	State     json.RawMessage `json:"state"`
}

func saveProxyRestoreRecord(path string, rec proxyRestoreRecord) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	if rec.Version == 0 {
		rec.Version = proxyRestoreSchemaVersion
	}
	if rec.Platform == "" {
		rec.Platform = runtime.GOOS
	}
	if rec.SavedAt == "" {
		rec.SavedAt = time.Now().UTC().Format(time.RFC3339)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create proxy restore directory: %w", err)
	}
	_ = os.Chmod(dir, 0700)

	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal proxy restore record: %w", err)
	}
	data = append(data, '\n')
	if err := writeCertFileAtomic(path, data, 0600); err != nil {
		return fmt.Errorf("write proxy restore file: %w", err)
	}
	return nil
}

func loadProxyRestoreRecord(path string) (*proxyRestoreRecord, bool, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var rec proxyRestoreRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, false, fmt.Errorf("parse proxy restore record: %w", err)
	}
	if rec.Version != proxyRestoreSchemaVersion {
		return nil, false, fmt.Errorf("unsupported proxy restore schema version %d", rec.Version)
	}
	if rec.Platform != "" && rec.Platform != runtime.GOOS {
		return nil, false, fmt.Errorf("proxy restore record platform %q does not match %q", rec.Platform, runtime.GOOS)
	}
	return &rec, true, nil
}

func clearProxyRestoreRecord(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func proxyRestoreExists(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func normalizeProxyHostPort(raw string) (string, int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", 0, false
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", 0, false
		}
		host := strings.ToLower(strings.TrimSpace(u.Hostname()))
		portText := u.Port()
		if host == "" || portText == "" {
			return "", 0, false
		}
		port, err := strconv.Atoi(portText)
		if err != nil || port <= 0 || port > 65535 {
			return "", 0, false
		}
		return host, port, true
	}

	host, portText, err := net.SplitHostPort(raw)
	if err != nil {
		return "", 0, false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, false
	}
	return strings.ToLower(strings.TrimSpace(host)), port, true
}

func isSameLocalProxyEndpoint(candidate, selfProxyAddr string) bool {
	cHost, cPort, cOK := normalizeProxyHostPort(candidate)
	sHost, sPort, sOK := normalizeProxyHostPort(selfProxyAddr)
	if !cOK || !sOK || cPort != sPort {
		return false
	}
	if cHost == sHost {
		return true
	}
	return isLoopbackHost(cHost) && isLoopbackHost(sHost)
}

func isSameLocalPACURL(candidateURL, selfProxyAddr, selfPACURL string) bool {
	candidateURL = strings.TrimSpace(candidateURL)
	if candidateURL == "" {
		return false
	}
	if selfPACURL != "" && strings.EqualFold(candidateURL, strings.TrimSpace(selfPACURL)) {
		return true
	}
	u, err := url.Parse(candidateURL)
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Path, "/proxy.pac") {
		return false
	}
	if selfProxyAddr != "" {
		return isSameLocalProxyEndpoint(u.Host, selfProxyAddr)
	}
	return false
}

func proxyAddrFromPACURL(pacURL string) string {
	u, err := url.Parse(strings.TrimSpace(pacURL))
	if err != nil || u.Host == "" {
		return ""
	}
	host := u.Hostname()
	port := u.Port()
	if host == "" || port == "" {
		return ""
	}
	return net.JoinHostPort(host, port)
}

func validateLocalPACURL(pacURL string) (string, error) {
	trimmed := strings.TrimSpace(pacURL)
	if trimmed == "" {
		return "", fmt.Errorf("PAC URL cannot be empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid PAC URL %q: %w", pacURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsupported PAC URL scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("PAC URL %q missing host", pacURL)
	}
	return trimmed, nil
}

// parseWindowsProxyServerURL parses Windows Internet Settings ProxyServer strings
// (e.g. "127.0.0.1:7890" or "http=127.0.0.1:7890;https=127.0.0.1:7890;socks=127.0.0.1:7891")
// into a normalized proxy URL while ignoring EasyDownload's own selfProxyAddr.
func parseWindowsProxyServerURL(proxyServer, selfProxyAddr string) string {
	raw := strings.TrimSpace(proxyServer)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "=") {
		if isSameLocalProxyEndpoint(raw, selfProxyAddr) {
			return ""
		}
		if strings.Contains(raw, "://") {
			return raw
		}
		return "http://" + raw
	}

	byScheme := make(map[string]string)
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.TrimSpace(kv[1])
		if k != "" && v != "" {
			byScheme[k] = v
		}
	}

	for _, pref := range []struct {
		key    string
		scheme string
	}{
		{key: "http", scheme: "http"},
		{key: "https", scheme: "http"},
		{key: "socks", scheme: "socks5"},
		{key: "socks5", scheme: "socks5"},
	} {
		val, ok := byScheme[pref.key]
		if !ok || val == "" {
			continue
		}
		if isSameLocalProxyEndpoint(val, selfProxyAddr) {
			continue
		}
		if strings.Contains(val, "://") {
			return val
		}
		return pref.scheme + "://" + val
	}
	return ""
}
