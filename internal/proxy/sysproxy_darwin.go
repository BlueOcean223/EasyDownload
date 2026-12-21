//go:build darwin

package proxy

import (
	"EasyDownload/internal/infra/logger"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var darwinDefaultBypassDomains = []string{
	"localhost",
	"127.0.0.1",
	"::1",
	"*.local",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"169.254.0.0/16",
}

type proxyEndpointState struct {
	Enabled       bool   `json:"enabled"`
	Server        string `json:"server"`
	Port          int    `json:"port"`
	Authenticated bool   `json:"authenticated"`
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
}

type autoProxyURLState struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
}

type proxyServiceState struct {
	Service       string             `json:"service"`
	Web           proxyEndpointState `json:"web"`
	Secure        proxyEndpointState `json:"secure"`
	Socks         proxyEndpointState `json:"socks"`
	AutoProxyURL  autoProxyURLState  `json:"autoProxyUrl"`
	AutoDiscovery bool               `json:"autoDiscovery"`
	BypassDomains []string           `json:"bypassDomains,omitempty"`
}

type darwinProxyRestorePayload struct {
	Services map[string]proxyServiceState `json:"services"`
}

// SystemProxy manages macOS system proxy settings using networksetup, with
// active-service targeting, Clash/VPN coexistence, PAC mode, and crash recovery.
type SystemProxy struct {
	mu             sync.Mutex
	backupPath     string
	originalStates map[string]proxyServiceState
	currentProxy   string
	currentPACURL  string
}

// NewSystemProxy creates a new SystemProxy instance without durable backup persistence.
func NewSystemProxy() *SystemProxy {
	return NewSystemProxyWithBackupPath("")
}

// NewSystemProxyWithBackupPath creates a SystemProxy instance that persists pre-change
// OS proxy state to backupPath for crash recovery.
func NewSystemProxyWithBackupPath(backupPath string) *SystemProxy {
	return &SystemProxy{
		backupPath:     strings.TrimSpace(backupPath),
		originalStates: make(map[string]proxyServiceState),
	}
}

func mergeDarwinBypassDomains(existing []string, required ...string) []string {
	seen := make(map[string]struct{}, len(existing)+len(required))
	result := make([]string, 0, len(existing)+len(required))
	for _, domain := range existing {
		d := strings.TrimSpace(domain)
		if d == "" {
			continue
		}
		key := strings.ToLower(d)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, d)
	}
	for _, domain := range required {
		d := strings.TrimSpace(domain)
		if d == "" {
			continue
		}
		key := strings.ToLower(d)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, d)
	}
	return result
}

// Enable configures macOS Global HTTP/HTTPS system proxy on active network services.
func (sp *SystemProxy) Enable(proxyAddress string) error {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	host, portText, err := net.SplitHostPort(proxyAddress)
	if err != nil {
		return fmt.Errorf("invalid proxy address %q: %w", proxyAddress, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid proxy port %q", portText)
	}
	normalizedAddr := net.JoinHostPort(host, strconv.Itoa(port))

	services, err := resolveDarwinTargetNetworkServices()
	if err != nil {
		return err
	}
	if len(services) == 0 {
		return fmt.Errorf("no active macOS network services found")
	}

	prevRec, loadedBackup, backupExists, loadErr := sp.loadBackupRecordLocked()
	hadValidBackup := backupExists && loadErr == nil && len(loadedBackup.states) > 0
	if backupExists && loadErr != nil {
		logger.Warn("Corrupted macOS proxy restore backup at %s (%v); overwriting with fresh snapshot", sp.backupPath, loadErr)
	}

	var baseStates map[string]proxyServiceState
	switch {
	case len(sp.originalStates) > 0:
		baseStates = cloneDarwinServiceStates(sp.originalStates)
	case hadValidBackup:
		baseStates = cloneDarwinServiceStates(loadedBackup.states)
	default:
		baseStates = make(map[string]proxyServiceState, len(services))
	}

	prevSelfProxy := sp.currentProxy
	prevSelfPAC := sp.currentPACURL
	if hadValidBackup {
		if prevSelfProxy == "" {
			prevSelfProxy = loadedBackup.selfProxy
		}
		if prevSelfPAC == "" {
			prevSelfPAC = loadedBackup.selfPAC
		}
	}

	commands := make([][]string, 0, len(services)*6)
	targetedCount := 0

	for _, service := range services {
		var existingBypass []string
		if prev, ok := baseStates[service]; ok {
			existingBypass = prev.BypassDomains
		} else {
			state, readErr := readDarwinProxyState(service)
			if readErr != nil {
				logger.Warn("Skipping macOS network service %q while reading proxy state: %v", service, readErr)
				continue
			}
			sanitized := sanitizeDarwinServiceState(state, normalizedAddr, "")
			if prevSelfProxy != "" || prevSelfPAC != "" {
				sanitized = sanitizeDarwinServiceState(sanitized, prevSelfProxy, prevSelfPAC)
			}
			baseStates[service] = sanitized
			existingBypass = sanitized.BypassDomains
		}

		bypassCmd := []string{"/usr/sbin/networksetup", "-setproxybypassdomains", service}
		bypassCmd = append(bypassCmd, mergeDarwinBypassDomains(existingBypass, darwinDefaultBypassDomains...)...)

		commands = append(commands,
			[]string{"/usr/sbin/networksetup", "-setwebproxy", service, host, portText, "off"},
			[]string{"/usr/sbin/networksetup", "-setsecurewebproxy", service, host, portText, "off"},
			[]string{"/usr/sbin/networksetup", "-setsocksfirewallproxystate", service, "off"},
			[]string{"/usr/sbin/networksetup", "-setautoproxystate", service, "off"},
			[]string{"/usr/sbin/networksetup", "-setproxyautodiscovery", service, "off"},
			bypassCmd,
		)
		targetedCount++
	}

	if targetedCount == 0 {
		return fmt.Errorf("failed to read proxy state for any active macOS network service")
	}

	wroteBackup := false
	if sp.backupPath != "" {
		if saveErr := sp.saveBackupLocked(ProxyModeGlobal, normalizedAddr, "", baseStates); saveErr != nil {
			logger.Warn("Failed to persist macOS proxy restore backup: %v", saveErr)
		} else {
			wroteBackup = true
		}
	}

	if err := darwinRunPrivilegedCommands(commands...); err != nil {
		if wroteBackup {
			if hadValidBackup && prevRec != nil {
				_ = saveProxyRestoreRecord(sp.backupPath, *prevRec)
			} else {
				_ = clearProxyRestoreRecord(sp.backupPath)
			}
		}
		return err
	}

	sp.originalStates = baseStates
	sp.currentProxy = normalizedAddr
	sp.currentPACURL = ""
	return nil
}

// EnablePAC configures macOS Auto-Proxy (PAC) URL on active network services,
// leaving manual web/secure/socks proxies off and restoring everything on Disable.
func (sp *SystemProxy) EnablePAC(pacURL string) error {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	validatedPAC, err := validateLocalPACURL(pacURL)
	if err != nil {
		return err
	}
	selfProxyAddr := proxyAddrFromPACURL(validatedPAC)

	services, err := resolveDarwinTargetNetworkServices()
	if err != nil {
		return err
	}
	if len(services) == 0 {
		return fmt.Errorf("no active macOS network services found")
	}

	prevRec, loadedBackup, backupExists, loadErr := sp.loadBackupRecordLocked()
	hadValidBackup := backupExists && loadErr == nil && len(loadedBackup.states) > 0
	if backupExists && loadErr != nil {
		logger.Warn("Corrupted macOS proxy restore backup at %s (%v); overwriting with fresh snapshot", sp.backupPath, loadErr)
	}

	var baseStates map[string]proxyServiceState
	switch {
	case len(sp.originalStates) > 0:
		baseStates = cloneDarwinServiceStates(sp.originalStates)
	case hadValidBackup:
		baseStates = cloneDarwinServiceStates(loadedBackup.states)
	default:
		baseStates = make(map[string]proxyServiceState, len(services))
	}

	prevSelfProxy := sp.currentProxy
	prevSelfPAC := sp.currentPACURL
	if hadValidBackup {
		if prevSelfProxy == "" {
			prevSelfProxy = loadedBackup.selfProxy
		}
		if prevSelfPAC == "" {
			prevSelfPAC = loadedBackup.selfPAC
		}
	}

	commands := make([][]string, 0, len(services)*6)
	targetedCount := 0

	for _, service := range services {
		if _, ok := baseStates[service]; !ok {
			state, readErr := readDarwinProxyState(service)
			if readErr != nil {
				logger.Warn("Skipping macOS network service %q while reading proxy state: %v", service, readErr)
				continue
			}
			sanitized := sanitizeDarwinServiceState(state, selfProxyAddr, validatedPAC)
			if prevSelfProxy != "" || prevSelfPAC != "" {
				sanitized = sanitizeDarwinServiceState(sanitized, prevSelfProxy, prevSelfPAC)
			}
			baseStates[service] = sanitized
		}

		commands = append(commands,
			[]string{"/usr/sbin/networksetup", "-setautoproxyurl", service, validatedPAC},
			[]string{"/usr/sbin/networksetup", "-setautoproxystate", service, "on"},
			[]string{"/usr/sbin/networksetup", "-setwebproxystate", service, "off"},
			[]string{"/usr/sbin/networksetup", "-setsecurewebproxystate", service, "off"},
			[]string{"/usr/sbin/networksetup", "-setsocksfirewallproxystate", service, "off"},
			[]string{"/usr/sbin/networksetup", "-setproxyautodiscovery", service, "off"},
		)
		targetedCount++
	}

	if targetedCount == 0 {
		return fmt.Errorf("failed to read proxy state for any active macOS network service")
	}

	wroteBackup := false
	if sp.backupPath != "" {
		if saveErr := sp.saveBackupLocked(ProxyModePAC, selfProxyAddr, validatedPAC, baseStates); saveErr != nil {
			logger.Warn("Failed to persist macOS PAC proxy restore backup: %v", saveErr)
		} else {
			wroteBackup = true
		}
	}

	if err := darwinRunPrivilegedCommands(commands...); err != nil {
		if wroteBackup {
			if hadValidBackup && prevRec != nil {
				_ = saveProxyRestoreRecord(sp.backupPath, *prevRec)
			} else {
				_ = clearProxyRestoreRecord(sp.backupPath)
			}
		}
		return err
	}

	sp.originalStates = baseStates
	sp.currentProxy = selfProxyAddr
	sp.currentPACURL = validatedPAC
	return nil
}

// Disable restores the previous proxy state ONLY for services that still point
// to EasyDownload's proxy/PAC endpoint. If the user or another proxy manager
// (e.g. Clash) has already changed the OS proxy, Disable clears local state and
// returns nil with zero authorization prompts and without clobbering the OS proxy.
func (sp *SystemProxy) Disable() error {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	selfProxy := sp.currentProxy
	selfPAC := sp.currentPACURL
	if len(sp.originalStates) == 0 {
		if loaded, ok := sp.loadBackupLocked(); ok && len(loaded.states) > 0 {
			sp.originalStates = loaded.states
			if selfProxy == "" {
				selfProxy = loaded.selfProxy
			}
			if selfPAC == "" {
				selfPAC = loaded.selfPAC
			}
		}
	}

	if len(sp.originalStates) == 0 {
		sp.currentProxy = ""
		sp.currentPACURL = ""
		_ = clearProxyRestoreRecord(sp.backupPath)
		return nil
	}

	serviceNames := sortedServiceNames(sp.originalStates)
	commands := make([][]string, 0, len(serviceNames)*8)
	for _, service := range serviceNames {
		origState := sp.originalStates[service]
		currentState, err := readDarwinProxyState(service)
		if err != nil {
			logger.Warn("Skipping macOS network service %q during Disable state check: %v", service, err)
			continue
		}
		if !darwinServicePointsToEasyDownload(currentState, selfProxy, selfPAC) {
			continue
		}
		sanitizedOrig := sanitizeDarwinServiceState(origState, selfProxy, selfPAC)
		commands = append(commands, buildRestoreCommands(sanitizedOrig)...)
	}

	// No service still points to EasyDownload: skip privileged commands completely!
	if len(commands) == 0 {
		sp.originalStates = make(map[string]proxyServiceState)
		sp.currentProxy = ""
		sp.currentPACURL = ""
		_ = clearProxyRestoreRecord(sp.backupPath)
		return nil
	}

	if err := darwinRunPrivilegedCommands(commands...); err != nil {
		return err
	}

	sp.originalStates = make(map[string]proxyServiceState)
	sp.currentProxy = ""
	sp.currentPACURL = ""
	_ = clearProxyRestoreRecord(sp.backupPath)
	return nil
}

// IsEnabled returns true ONLY when an active network service currently points
// to EasyDownload's configured proxy address or PAC URL (not an unrelated proxy like Clash).
func (sp *SystemProxy) IsEnabled() bool {
	sp.mu.Lock()
	currentProxy := sp.currentProxy
	currentPAC := sp.currentPACURL
	trackedServices := sortedServiceNames(sp.originalStates)
	sp.mu.Unlock()

	if currentProxy == "" && currentPAC == "" {
		return false
	}

	services := trackedServices
	if len(services) == 0 {
		var err error
		services, err = resolveDarwinTargetNetworkServices()
		if err != nil {
			return false
		}
	}

	for _, service := range services {
		state, err := readDarwinProxyState(service)
		if err != nil {
			continue
		}
		if darwinServicePointsToEasyDownload(state, currentProxy, currentPAC) {
			return true
		}
	}
	return false
}

// GetCurrentProxy returns the first enabled proxy endpoint discovered on macOS.
func (sp *SystemProxy) GetCurrentProxy() string {
	services, err := resolveDarwinTargetNetworkServices()
	if err != nil {
		return ""
	}

	for _, service := range services {
		state, err := readDarwinProxyState(service)
		if err != nil {
			continue
		}
		for _, endpoint := range []proxyEndpointState{state.Web, state.Secure, state.Socks} {
			if endpoint.Enabled && endpoint.Server != "" && endpoint.Port > 0 {
				return net.JoinHostPort(endpoint.Server, strconv.Itoa(endpoint.Port))
			}
		}
	}

	return ""
}

// DetectPreExistingProxy inspects active macOS network services for a pre-existing
// non-EasyDownload proxy (e.g. Clash/Mihomo/Surge) and returns it as a full URL
// suitable for auto-chaining as an ephemeral upstream proxy.
func (sp *SystemProxy) DetectPreExistingProxy(selfProxyAddr string) string {
	services, err := resolveDarwinTargetNetworkServices()
	if err != nil {
		return ""
	}

	for _, service := range services {
		state, err := readDarwinProxyState(service)
		if err != nil {
			continue
		}
		if proxyURL := extractPreExistingDarwinProxyURL(state, selfProxyAddr); proxyURL != "" {
			return proxyURL
		}
	}
	return ""
}

// RecoverStaleProxy checks on startup whether a previous crash left the macOS
// system proxy pointing at EasyDownload, restoring the backed-up original settings
// (or clearing stale EasyDownload entries) without touching unrelated proxies.
func (sp *SystemProxy) RecoverStaleProxy(selfProxyAddr string) (bool, error) {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	selfProxyAddr = strings.TrimSpace(selfProxyAddr)

	// Case 1: Durable restore backup exists on disk.
	_, loaded, backupExists, loadErr := sp.loadBackupRecordLocked()
	if backupExists && loadErr != nil {
		logger.Warn("Corrupted macOS proxy restore backup at %s (%v); removing and falling back to direct stale proxy check", sp.backupPath, loadErr)
		_ = clearProxyRestoreRecord(sp.backupPath)
	} else if backupExists && loadErr == nil && len(loaded.states) > 0 {
		targetProxy := loaded.selfProxy
		if targetProxy == "" {
			targetProxy = selfProxyAddr
		}
		targetPAC := loaded.selfPAC

		commands := make([][]string, 0, len(loaded.states)*8)
		for _, service := range sortedServiceNames(loaded.states) {
			currentState, err := readDarwinProxyState(service)
			if err != nil {
				continue
			}
			matchesSaved := darwinServicePointsToEasyDownload(currentState, targetProxy, targetPAC)
			matchesSelf := selfProxyAddr != "" && darwinServicePointsToEasyDownload(currentState, selfProxyAddr, "")
			if !matchesSaved && !matchesSelf {
				continue
			}
			sanitizedOrig := sanitizeDarwinServiceState(loaded.states[service], targetProxy, targetPAC)
			if selfProxyAddr != "" {
				sanitizedOrig = sanitizeDarwinServiceState(sanitizedOrig, selfProxyAddr, "")
			}
			commands = append(commands, buildRestoreCommands(sanitizedOrig)...)
		}

		if len(commands) == 0 {
			// OS proxy no longer points to EasyDownload; discard stale backup without prompting.
			_ = clearProxyRestoreRecord(sp.backupPath)
			return false, nil
		}

		if err := darwinRunPrivilegedCommands(commands...); err != nil {
			return false, err
		}
		_ = clearProxyRestoreRecord(sp.backupPath)
		return true, nil
	}

	// Case 2: No backup file on disk, check whether any service still points directly to selfProxyAddr.
	if selfProxyAddr == "" {
		return false, nil
	}
	services, err := listDarwinNetworkServices()
	if err != nil {
		return false, nil
	}

	commands := make([][]string, 0)
	for _, service := range services {
		state, readErr := readDarwinProxyState(service)
		if readErr != nil {
			continue
		}
		if state.Web.Enabled && isSameLocalProxyEndpoint(endpointAddr(state.Web), selfProxyAddr) {
			commands = append(commands, []string{"/usr/sbin/networksetup", "-setwebproxystate", service, "off"})
		}
		if state.Secure.Enabled && isSameLocalProxyEndpoint(endpointAddr(state.Secure), selfProxyAddr) {
			commands = append(commands, []string{"/usr/sbin/networksetup", "-setsecurewebproxystate", service, "off"})
		}
		if state.Socks.Enabled && isSameLocalProxyEndpoint(endpointAddr(state.Socks), selfProxyAddr) {
			commands = append(commands, []string{"/usr/sbin/networksetup", "-setsocksfirewallproxystate", service, "off"})
		}
		if state.AutoProxyURL.Enabled && isSameLocalPACURL(state.AutoProxyURL.URL, selfProxyAddr, "") {
			commands = append(commands, []string{"/usr/sbin/networksetup", "-setautoproxystate", service, "off"})
		}
	}

	if len(commands) == 0 {
		return false, nil
	}
	if err := darwinRunPrivilegedCommands(commands...); err != nil {
		return false, err
	}
	return true, nil
}

type loadedDarwinBackup struct {
	selfProxy string
	selfPAC   string
	states    map[string]proxyServiceState
}

func (sp *SystemProxy) saveBackupLocked(mode, selfProxy, selfPAC string, states map[string]proxyServiceState) error {
	if sp.backupPath == "" {
		return nil
	}
	rawState, err := json.Marshal(darwinProxyRestorePayload{Services: states})
	if err != nil {
		return err
	}
	return saveProxyRestoreRecord(sp.backupPath, proxyRestoreRecord{
		Version:   proxyRestoreSchemaVersion,
		Mode:      mode,
		SelfProxy: selfProxy,
		SelfPAC:   selfPAC,
		State:     rawState,
	})
}

func (sp *SystemProxy) loadBackupRecordLocked() (*proxyRestoreRecord, loadedDarwinBackup, bool, error) {
	if sp.backupPath == "" {
		return nil, loadedDarwinBackup{}, false, nil
	}
	rec, exists, err := loadProxyRestoreRecord(sp.backupPath)
	if err != nil {
		return nil, loadedDarwinBackup{}, exists, err
	}
	if !exists || rec == nil {
		return nil, loadedDarwinBackup{}, false, nil
	}
	var payload darwinProxyRestorePayload
	if err := json.Unmarshal(rec.State, &payload); err != nil {
		return nil, loadedDarwinBackup{}, true, fmt.Errorf("parse darwin proxy restore state: %w", err)
	}
	if len(payload.Services) == 0 {
		return nil, loadedDarwinBackup{}, true, fmt.Errorf("darwin proxy restore state contains no services")
	}
	return rec, loadedDarwinBackup{
		selfProxy: rec.SelfProxy,
		selfPAC:   rec.SelfPAC,
		states:    payload.Services,
	}, true, nil
}

func (sp *SystemProxy) loadBackupLocked() (loadedDarwinBackup, bool) {
	_, loaded, exists, err := sp.loadBackupRecordLocked()
	if err != nil || !exists {
		return loadedDarwinBackup{}, false
	}
	return loaded, true
}

func cloneDarwinServiceStates(src map[string]proxyServiceState) map[string]proxyServiceState {
	dst := make(map[string]proxyServiceState, len(src))
	for k, v := range src {
		if len(v.BypassDomains) > 0 {
			v.BypassDomains = append([]string(nil), v.BypassDomains...)
		}
		dst[k] = v
	}
	return dst
}

func endpointAddr(ep proxyEndpointState) string {
	if ep.Server == "" || ep.Port <= 0 {
		return ""
	}
	return net.JoinHostPort(ep.Server, strconv.Itoa(ep.Port))
}

func formatDarwinEndpointURL(scheme string, ep proxyEndpointState) string {
	if !ep.Enabled || ep.Server == "" || ep.Port <= 0 {
		return ""
	}
	u := &url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(ep.Server, strconv.Itoa(ep.Port)),
	}
	if ep.Authenticated && ep.Username != "" {
		if ep.Password != "" {
			u.User = url.UserPassword(ep.Username, ep.Password)
		} else {
			u.User = url.User(ep.Username)
		}
	}
	return u.String()
}

func extractPreExistingDarwinProxyURL(state proxyServiceState, selfProxyAddr string) string {
	candidates := []struct {
		scheme string
		ep     proxyEndpointState
	}{
		{scheme: "http", ep: state.Web},
		{scheme: "http", ep: state.Secure},
		{scheme: "socks5", ep: state.Socks},
	}
	for _, c := range candidates {
		if !c.ep.Enabled || c.ep.Server == "" || c.ep.Port <= 0 {
			continue
		}
		if isSameLocalProxyEndpoint(endpointAddr(c.ep), selfProxyAddr) {
			continue
		}
		return formatDarwinEndpointURL(c.scheme, c.ep)
	}
	return ""
}

func darwinServicePointsToEasyDownload(state proxyServiceState, selfProxy, selfPAC string) bool {
	if selfProxy != "" {
		if state.Web.Enabled && isSameLocalProxyEndpoint(endpointAddr(state.Web), selfProxy) {
			return true
		}
		if state.Secure.Enabled && isSameLocalProxyEndpoint(endpointAddr(state.Secure), selfProxy) {
			return true
		}
		if state.AutoProxyURL.Enabled && isSameLocalPACURL(state.AutoProxyURL.URL, selfProxy, selfPAC) {
			return true
		}
	}
	if selfPAC != "" && state.AutoProxyURL.Enabled && isSameLocalPACURL(state.AutoProxyURL.URL, selfProxy, selfPAC) {
		return true
	}
	return false
}

func sanitizeDarwinServiceState(state proxyServiceState, selfProxy, selfPAC string) proxyServiceState {
	if selfProxy != "" {
		if isSameLocalProxyEndpoint(endpointAddr(state.Web), selfProxy) {
			state.Web = proxyEndpointState{}
		}
		if isSameLocalProxyEndpoint(endpointAddr(state.Secure), selfProxy) {
			state.Secure = proxyEndpointState{}
		}
		if isSameLocalProxyEndpoint(endpointAddr(state.Socks), selfProxy) {
			state.Socks = proxyEndpointState{}
		}
	}
	if isSameLocalPACURL(state.AutoProxyURL.URL, selfProxy, selfPAC) {
		state.AutoProxyURL = autoProxyURLState{}
	}
	return state
}

func sortedServiceNames(states map[string]proxyServiceState) []string {
	names := make([]string, 0, len(states))
	for name := range states {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func resolveDarwinTargetNetworkServices() ([]string, error) {
	allServices, err := listDarwinNetworkServices()
	if err != nil {
		return nil, err
	}
	if len(allServices) == 0 {
		return nil, nil
	}

	nwiOutput, nwiErr := darwinRunCommand("/usr/sbin/scutil", "--nwi")
	orderOutput, orderErr := darwinRunCommand("/usr/sbin/networksetup", "-listnetworkserviceorder")
	if nwiErr != nil || orderErr != nil {
		return allServices, nil
	}

	activeIfaces := parseDarwinActiveInterfaces(nwiOutput)
	if len(activeIfaces) == 0 {
		return allServices, nil
	}
	deviceToService := parseDarwinServiceOrderDevices(orderOutput)
	if len(deviceToService) == 0 {
		return allServices, nil
	}

	allowed := make(map[string]struct{}, len(allServices))
	for _, svc := range allServices {
		allowed[svc] = struct{}{}
	}

	seen := make(map[string]struct{})
	activeServices := make([]string, 0, len(activeIfaces))
	for _, iface := range activeIfaces {
		svc, ok := deviceToService[iface]
		if !ok {
			continue
		}
		if _, ok := allowed[svc]; !ok {
			continue
		}
		if _, dup := seen[svc]; dup {
			continue
		}
		seen[svc] = struct{}{}
		activeServices = append(activeServices, svc)
	}

	if len(activeServices) == 0 {
		return allServices, nil
	}
	return activeServices, nil
}

func parseDarwinActiveInterfaces(output string) []string {
	seen := make(map[string]struct{})
	var ifaces []string
	add := func(iface string) {
		iface = strings.TrimSpace(iface)
		if iface == "" {
			return
		}
		if _, ok := seen[iface]; ok {
			return
		}
		seen[iface] = struct{}{}
		ifaces = append(ifaces, iface)
	}

	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "Network interfaces:") {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "Network interfaces:"))
			for _, field := range strings.Fields(rest) {
				add(field)
			}
			continue
		}
		if idx := strings.Index(trimmed, " : flags"); idx > 0 {
			candidate := strings.TrimSpace(trimmed[:idx])
			if candidate != "" && !strings.EqualFold(candidate, "REACH") && !strings.Contains(candidate, " ") {
				add(candidate)
			}
		}
	}
	return ifaces
}

func parseDarwinServiceOrderDevices(output string) map[string]string {
	result := make(map[string]string)
	currentService := ""

	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "An asterisk") {
			continue
		}
		if strings.HasPrefix(trimmed, "(") && strings.Contains(trimmed, "Device:") {
			if currentService == "" {
				continue
			}
			inner := strings.TrimSuffix(strings.TrimPrefix(trimmed, "("), ")")
			if idx := strings.Index(inner, "Device:"); idx != -1 {
				dev := strings.TrimSpace(inner[idx+len("Device:"):])
				if comma := strings.Index(dev, ","); comma != -1 {
					dev = strings.TrimSpace(dev[:comma])
				}
				if dev != "" {
					result[dev] = currentService
				}
			}
			currentService = ""
			continue
		}
		if strings.HasPrefix(trimmed, "(") {
			closeIdx := strings.Index(trimmed, ")")
			if closeIdx > 1 {
				prefix := trimmed[1:closeIdx]
				if prefix == "*" {
					currentService = ""
					continue
				}
				currentService = strings.TrimSpace(trimmed[closeIdx+1:])
			}
		}
	}
	return result
}

func buildRestoreCommands(state proxyServiceState) [][]string {
	commands := make([][]string, 0, 12)
	commands = append(commands, buildRestoreEndpointCommands(
		state.Service,
		state.Web,
		"-setwebproxy",
		"-setwebproxystate",
	)...)
	commands = append(commands, buildRestoreEndpointCommands(
		state.Service,
		state.Secure,
		"-setsecurewebproxy",
		"-setsecurewebproxystate",
	)...)
	commands = append(commands, buildRestoreEndpointCommands(
		state.Service,
		state.Socks,
		"-setsocksfirewallproxy",
		"-setsocksfirewallproxystate",
	)...)
	commands = append(commands, buildRestoreAutoProxyURLCommands(state.Service, state.AutoProxyURL)...)

	if state.AutoDiscovery {
		commands = append(commands, []string{"/usr/sbin/networksetup", "-setproxyautodiscovery", state.Service, "on"})
	} else {
		commands = append(commands, []string{"/usr/sbin/networksetup", "-setproxyautodiscovery", state.Service, "off"})
	}

	if len(state.BypassDomains) == 0 {
		commands = append(commands, []string{"/usr/sbin/networksetup", "-setproxybypassdomains", state.Service, "Empty"})
	} else {
		command := []string{"/usr/sbin/networksetup", "-setproxybypassdomains", state.Service}
		command = append(command, state.BypassDomains...)
		commands = append(commands, command)
	}

	return commands
}

func buildRestoreEndpointCommands(service string, endpoint proxyEndpointState, setCommand, stateCommand string) [][]string {
	if endpoint.Server == "" || endpoint.Port <= 0 {
		return [][]string{{"/usr/sbin/networksetup", stateCommand, service, "off"}}
	}

	command := []string{
		"/usr/sbin/networksetup",
		setCommand,
		service,
		endpoint.Server,
		strconv.Itoa(endpoint.Port),
		darwinOnOff(endpoint.Authenticated),
	}
	if endpoint.Authenticated && endpoint.Username != "" && endpoint.Password != "" {
		command = append(command, endpoint.Username, endpoint.Password)
	}

	return [][]string{
		command,
		{"/usr/sbin/networksetup", stateCommand, service, darwinOnOff(endpoint.Enabled)},
	}
}

func buildRestoreAutoProxyURLCommands(service string, state autoProxyURLState) [][]string {
	if state.URL == "" {
		return [][]string{{"/usr/sbin/networksetup", "-setautoproxystate", service, "off"}}
	}

	return [][]string{
		{"/usr/sbin/networksetup", "-setautoproxyurl", service, state.URL},
		{"/usr/sbin/networksetup", "-setautoproxystate", service, darwinOnOff(state.Enabled)},
	}
}

func darwinOnOff(enabled bool) string {
	if enabled {
		return "on"
	}
	return "off"
}

func listDarwinNetworkServices() ([]string, error) {
	output, err := darwinRunCommand("/usr/sbin/networksetup", "-listallnetworkservices")
	if err != nil {
		return nil, fmt.Errorf("failed to enumerate network services: %w", err)
	}
	return parseDarwinNetworkServices(output), nil
}

func readDarwinProxyState(service string) (proxyServiceState, error) {
	webOutput, err := darwinRunCommand("/usr/sbin/networksetup", "-getwebproxy", service)
	if err != nil {
		return proxyServiceState{}, fmt.Errorf("failed to read web proxy for %s: %w", service, err)
	}
	secureOutput, err := darwinRunCommand("/usr/sbin/networksetup", "-getsecurewebproxy", service)
	if err != nil {
		return proxyServiceState{}, fmt.Errorf("failed to read secure web proxy for %s: %w", service, err)
	}
	socksOutput, err := darwinRunCommand("/usr/sbin/networksetup", "-getsocksfirewallproxy", service)
	if err != nil {
		return proxyServiceState{}, fmt.Errorf("failed to read SOCKS proxy for %s: %w", service, err)
	}
	autoProxyOutput, err := darwinRunCommand("/usr/sbin/networksetup", "-getautoproxyurl", service)
	if err != nil {
		return proxyServiceState{}, fmt.Errorf("failed to read auto proxy URL for %s: %w", service, err)
	}
	autoDiscoveryOutput, err := darwinRunCommand("/usr/sbin/networksetup", "-getproxyautodiscovery", service)
	if err != nil {
		return proxyServiceState{}, fmt.Errorf("failed to read auto discovery for %s: %w", service, err)
	}
	bypassOutput, err := darwinRunCommand("/usr/sbin/networksetup", "-getproxybypassdomains", service)
	if err != nil {
		return proxyServiceState{}, fmt.Errorf("failed to read bypass domains for %s: %w", service, err)
	}

	return proxyServiceState{
		Service:       service,
		Web:           parseDarwinProxyEndpoint(webOutput),
		Secure:        parseDarwinProxyEndpoint(secureOutput),
		Socks:         parseDarwinProxyEndpoint(socksOutput),
		AutoProxyURL:  parseDarwinAutoProxyURL(autoProxyOutput),
		AutoDiscovery: parseDarwinAutoDiscovery(autoDiscoveryOutput),
		BypassDomains: parseDarwinBypassDomains(bypassOutput),
	}, nil
}

func parseDarwinNetworkServices(output string) []string {
	lines := strings.Split(output, "\n")
	services := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "An asterisk"):
			continue
		case strings.HasPrefix(line, "*"):
			continue
		default:
			services = append(services, line)
		}
	}
	return services
}

func parseDarwinProxyEndpoint(output string) proxyEndpointState {
	values := parseDarwinKeyValueOutput(output)
	return proxyEndpointState{
		Enabled:       parseDarwinBool(values["Enabled"]),
		Server:        values["Server"],
		Port:          parseDarwinPort(values["Port"]),
		Authenticated: parseDarwinBool(values["Authenticated Proxy Enabled"]),
		Username:      firstDarwinValue(values, "Username", "User", "Authenticated Proxy Username"),
		Password:      firstDarwinValue(values, "Password", "Authenticated Proxy Password"),
	}
}

func parseDarwinAutoProxyURL(output string) autoProxyURLState {
	values := parseDarwinKeyValueOutput(output)
	urlVal := strings.TrimSpace(values["URL"])
	if strings.EqualFold(urlVal, "(null)") {
		urlVal = ""
	}
	return autoProxyURLState{
		Enabled: parseDarwinBool(values["Enabled"]),
		URL:     urlVal,
	}
}

func parseDarwinAutoDiscovery(output string) bool {
	values := parseDarwinKeyValueOutput(output)
	for _, key := range []string{"Auto Proxy Discovery", "Enabled"} {
		if value, ok := values[key]; ok {
			return parseDarwinBool(value)
		}
	}
	return false
}

func parseDarwinBypassDomains(output string) []string {
	lines := strings.Split(output, "\n")
	domains := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.Contains(lower, "there aren't any bypass domains") {
			return nil
		}
		domains = append(domains, line)
	}
	return domains
}

func parseDarwinKeyValueOutput(output string) map[string]string {
	result := map[string]string{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])
		result[key] = value
	}
	return result
}

func firstDarwinValue(values map[string]string, keys ...string) string {
	for _, key := range keys {
		if value := values[key]; value != "" {
			return value
		}
	}
	return ""
}

func parseDarwinBool(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "yes", "on", "1", "true":
		return true
	default:
		return false
	}
}

func parseDarwinPort(value string) int {
	port, _ := strconv.Atoi(strings.TrimSpace(value))
	return port
}
