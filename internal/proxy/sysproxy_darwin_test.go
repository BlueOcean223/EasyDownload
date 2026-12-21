//go:build darwin

package proxy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseDarwinNetworkServices(t *testing.T) {
	output := `
An asterisk (*) denotes that a network service is disabled.
Wi-Fi
USB 10/100/1000 LAN
*Thunderbolt Bridge
`

	services := parseDarwinNetworkServices(output)
	if len(services) != 2 {
		t.Fatalf("expected 2 services, got %d", len(services))
	}
	if services[0] != "Wi-Fi" || services[1] != "USB 10/100/1000 LAN" {
		t.Fatalf("unexpected services: %#v", services)
	}
}

func TestParseDarwinActiveInterfacesAndServiceOrder(t *testing.T) {
	nwiOut := `
Network information

IPv4 network interface information
     en0 : flags      : 0x5 (IPv4,DNS)
           address    : 192.168.20.55
           reach      : 0x00000002 (Reachable)

   REACH : flags 0x00000002 (Reachable)

Network interfaces: en0
`
	orderOut := `
An asterisk (*) denotes that a network service is disabled.
(1) Wi-Fi
(Hardware Port: Wi-Fi, Device: en0)

(2) Thunderbolt Bridge
(Hardware Port: Thunderbolt Bridge, Device: bridge0)

(*) Disabled LAN
(Hardware Port: USB LAN, Device: en5)
`

	ifaces := parseDarwinActiveInterfaces(nwiOut)
	if len(ifaces) != 1 || ifaces[0] != "en0" {
		t.Fatalf("unexpected active interfaces: %#v", ifaces)
	}
	devMap := parseDarwinServiceOrderDevices(orderOut)
	if devMap["en0"] != "Wi-Fi" || devMap["bridge0"] != "Thunderbolt Bridge" {
		t.Fatalf("unexpected device map: %#v", devMap)
	}
	if _, ok := devMap["en5"]; ok {
		t.Fatalf("disabled service should not be mapped: %#v", devMap)
	}
}

func TestParseDarwinProxyEndpoint(t *testing.T) {
	output := `
Enabled: Yes
Server: 127.0.0.1
Port: 8899
Authenticated Proxy Enabled: 1
Username: proxy-user
Password: proxy-password
`

	state := parseDarwinProxyEndpoint(output)
	if !state.Enabled {
		t.Fatal("expected endpoint to be enabled")
	}
	if state.Server != "127.0.0.1" {
		t.Fatalf("unexpected server: %q", state.Server)
	}
	if state.Port != 8899 {
		t.Fatalf("unexpected port: %d", state.Port)
	}
	if !state.Authenticated {
		t.Fatal("expected authenticated proxy to be enabled")
	}
	if state.Username != "proxy-user" {
		t.Fatalf("unexpected username: %q", state.Username)
	}
	if state.Password != "proxy-password" {
		t.Fatalf("unexpected password: %q", state.Password)
	}
}

func TestParseDarwinBypassDomains(t *testing.T) {
	output := `
localhost
127.0.0.1
::1
`

	domains := parseDarwinBypassDomains(output)
	if len(domains) != 3 {
		t.Fatalf("expected 3 domains, got %d", len(domains))
	}
}

func TestParseDarwinAutoDiscovery(t *testing.T) {
	if !parseDarwinAutoDiscovery("Auto Proxy Discovery: On") {
		t.Fatal("expected auto discovery to be enabled")
	}
	if parseDarwinAutoDiscovery("Auto Proxy Discovery: Off") {
		t.Fatal("expected auto discovery to be disabled")
	}
}

func TestDisableWithoutOriginalStateIsNoop(t *testing.T) {
	sp := NewSystemProxy()
	sp.currentProxy = "127.0.0.1:8899"

	if err := sp.Disable(); err != nil {
		t.Fatalf("Disable returned error: %v", err)
	}
	if sp.currentProxy != "" {
		t.Fatalf("expected current proxy to be cleared, got %q", sp.currentProxy)
	}
}

func TestBuildRestoreCommandsRestoresDisabledConfiguredEndpoint(t *testing.T) {
	state := proxyServiceState{
		Service: "Wi-Fi",
		Web: proxyEndpointState{
			Enabled: false,
			Server:  "proxy.example.com",
			Port:    8080,
		},
	}

	commands := buildRestoreCommands(state)
	assertCommand(t, commands, 0, []string{"/usr/sbin/networksetup", "-setwebproxy", "Wi-Fi", "proxy.example.com", "8080", "off"})
	assertCommand(t, commands, 1, []string{"/usr/sbin/networksetup", "-setwebproxystate", "Wi-Fi", "off"})
}

func TestBuildRestoreCommandsRestoresAuthenticatedEndpoint(t *testing.T) {
	state := proxyServiceState{
		Service: "Wi-Fi",
		Web: proxyEndpointState{
			Enabled:       true,
			Server:        "proxy.example.com",
			Port:          8080,
			Authenticated: true,
			Username:      "proxy-user",
			Password:      "proxy-password",
		},
	}

	commands := buildRestoreCommands(state)
	assertCommand(t, commands, 0, []string{"/usr/sbin/networksetup", "-setwebproxy", "Wi-Fi", "proxy.example.com", "8080", "on", "proxy-user", "proxy-password"})
	assertCommand(t, commands, 1, []string{"/usr/sbin/networksetup", "-setwebproxystate", "Wi-Fi", "on"})
}

func TestBuildDarwinPrivilegedScriptUsesFailFastChaining(t *testing.T) {
	script := buildDarwinPrivilegedScript(
		[]string{"/usr/sbin/networksetup", "-setwebproxystate", "Wi-Fi", "off"},
		[]string{"/usr/sbin/networksetup", "-setsecurewebproxystate", "Wi-Fi", "off"},
	)

	if script == "" {
		t.Fatal("expected script")
	}
	if !strings.Contains(script, " && ") {
		t.Fatalf("expected fail-fast command chaining, got %q", script)
	}
	if strings.Contains(script, " ; ") {
		t.Fatalf("expected no semicolon chaining, got %q", script)
	}
}

// fakeDarwinNetEnv simulates macOS scutil + networksetup state in memory for deterministic tests.
type fakeDarwinNetEnv struct {
	allServices []string
	activeIface string
	deviceOrder map[string]string // service -> device
	states      map[string]proxyServiceState
	privBatches [][][]string
	failPrivErr error
}

func (f *fakeDarwinNetEnv) install(t *testing.T) {
	t.Helper()
	mockDarwinRunners(t, func(name string, args ...string) (string, error) {
		switch name {
		case "/usr/sbin/scutil":
			if f.activeIface == "" {
				return "Network information\n", nil
			}
			return fmt.Sprintf("Network information\n     %s : flags : 0x5 (IPv4,DNS)\nNetwork interfaces: %s\n", f.activeIface, f.activeIface), nil
		case "/usr/sbin/networksetup":
			if len(args) == 0 {
				return "", fmt.Errorf("empty networksetup args")
			}
			switch args[0] {
			case "-listallnetworkservices":
				return "An asterisk (*) denotes that a network service is disabled.\n" + strings.Join(f.allServices, "\n"), nil
			case "-listnetworkserviceorder":
				var b strings.Builder
				for i, svc := range f.allServices {
					dev := f.deviceOrder[svc]
					b.WriteString(fmt.Sprintf("(%d) %s\n(Hardware Port: %s, Device: %s)\n\n", i+1, svc, svc, dev))
				}
				return b.String(), nil
			case "-getwebproxy":
				st, ok := f.states[args[1]]
				if !ok {
					return "", fmt.Errorf("unknown service %s", args[1])
				}
				return formatEndpoint(st.Web), nil
			case "-getsecurewebproxy":
				st := f.states[args[1]]
				return formatEndpoint(st.Secure), nil
			case "-getsocksfirewallproxy":
				st := f.states[args[1]]
				return formatEndpoint(st.Socks), nil
			case "-getautoproxyurl":
				st := f.states[args[1]]
				u := st.AutoProxyURL.URL
				if u == "" {
					u = "(null)"
				}
				return fmt.Sprintf("URL: %s\nEnabled: %s\n", u, yesNo(st.AutoProxyURL.Enabled)), nil
			case "-getproxyautodiscovery":
				st := f.states[args[1]]
				return fmt.Sprintf("Auto Proxy Discovery: %s\n", darwinOnOff(st.AutoDiscovery)), nil
			case "-getproxybypassdomains":
				st := f.states[args[1]]
				if len(st.BypassDomains) == 0 {
					return "There aren't any Bypass Domains set on " + args[1], nil
				}
				return strings.Join(st.BypassDomains, "\n"), nil
			}
		}
		return "", fmt.Errorf("unexpected command: %s %v", name, args)
	}, func(commands ...[]string) error {
		f.privBatches = append(f.privBatches, commands)
		if f.failPrivErr != nil {
			return f.failPrivErr
		}
		// Apply networksetup mutations to simulated OS state.
		for _, cmd := range commands {
			if len(cmd) < 3 || cmd[0] != "/usr/sbin/networksetup" {
				continue
			}
			svc := cmd[2]
			st := f.states[svc]
			st.Service = svc
			switch cmd[1] {
			case "-setwebproxy":
				st.Web.Server = cmd[3]
				st.Web.Port = parseDarwinPort(cmd[4])
				st.Web.Enabled = true
			case "-setwebproxystate":
				st.Web.Enabled = cmd[3] == "on"
			case "-setsecurewebproxy":
				st.Secure.Server = cmd[3]
				st.Secure.Port = parseDarwinPort(cmd[4])
				st.Secure.Enabled = true
			case "-setsecurewebproxystate":
				st.Secure.Enabled = cmd[3] == "on"
			case "-setsocksfirewallproxy":
				st.Socks.Server = cmd[3]
				st.Socks.Port = parseDarwinPort(cmd[4])
				st.Socks.Enabled = true
			case "-setsocksfirewallproxystate":
				st.Socks.Enabled = cmd[3] == "on"
			case "-setautoproxyurl":
				st.AutoProxyURL.URL = cmd[3]
				st.AutoProxyURL.Enabled = true
			case "-setautoproxystate":
				st.AutoProxyURL.Enabled = cmd[3] == "on"
			case "-setproxyautodiscovery":
				st.AutoDiscovery = cmd[3] == "on"
			case "-setproxybypassdomains":
				if len(cmd) == 4 && cmd[3] == "Empty" {
					st.BypassDomains = nil
				} else {
					st.BypassDomains = append([]string(nil), cmd[3:]...)
				}
			}
			f.states[svc] = st
		}
		return nil
	})
}

func formatEndpoint(ep proxyEndpointState) string {
	return fmt.Sprintf("Enabled: %s\nServer: %s\nPort: %d\nAuthenticated Proxy Enabled: 0\n",
		yesNo(ep.Enabled), ep.Server, ep.Port)
}

func yesNo(b bool) string {
	if b {
		return "Yes"
	}
	return "No"
}

func TestDarwinCoexistenceClashIsEnabledDisableNoClobberAndAutoDetect(t *testing.T) {
	env := &fakeDarwinNetEnv{
		allServices: []string{"Wi-Fi", "Thunderbolt Bridge"},
		activeIface: "en0",
		deviceOrder: map[string]string{
			"Wi-Fi":              "en0",
			"Thunderbolt Bridge": "bridge0",
		},
		states: map[string]proxyServiceState{
			"Wi-Fi": {
				Service: "Wi-Fi",
				Web:     proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
				Secure:  proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
			},
			"Thunderbolt Bridge": {
				Service: "Thunderbolt Bridge",
			},
		},
	}
	env.install(t)

	backupPath := filepath.Join(t.TempDir(), "proxy_restore.json")
	sp := NewSystemProxyWithBackupPath(backupPath)

	// Before enabling EasyDownload, Clash is active: IsEnabled() MUST be false!
	if sp.IsEnabled() {
		t.Fatal("IsEnabled() must return false when only Clash (127.0.0.1:7890) is active")
	}

	// DetectPreExistingProxy must detect Clash and ignore self.
	if detected := sp.DetectPreExistingProxy("127.0.0.1:8899"); detected != "http://127.0.0.1:7890" {
		t.Fatalf("DetectPreExistingProxy = %q, want http://127.0.0.1:7890", detected)
	}

	// Enable EasyDownload -> should target active Wi-Fi only, persist 0600 backup, expand bypass domains.
	if err := sp.Enable("127.0.0.1:8899"); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	if !sp.IsEnabled() {
		t.Fatal("IsEnabled() must return true while EasyDownload proxy is active")
	}
	if env.states["Thunderbolt Bridge"].Web.Enabled {
		t.Fatal("disconnected secondary interface Thunderbolt Bridge should not have been modified")
	}
	for _, wantBypass := range []string{"*.local", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"} {
		if !containsArg(env.states["Wi-Fi"].BypassDomains, wantBypass) {
			t.Fatalf("expected expanded bypass domain %q, got %#v", wantBypass, env.states["Wi-Fi"].BypassDomains)
		}
	}
	info, err := os.Stat(backupPath)
	if err != nil {
		t.Fatalf("expected backup file at %s: %v", backupPath, err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("backup file perms = %o, want 0600", info.Mode().Perm())
	}

	// Simulate user switching back to Clash while EasyDownload is running!
	env.states["Wi-Fi"] = proxyServiceState{
		Service: "Wi-Fi",
		Web:     proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
		Secure:  proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
	}
	if sp.IsEnabled() {
		t.Fatal("IsEnabled() must return false once OS proxy moved back to Clash")
	}

	privCountBeforeDisable := len(env.privBatches)
	if err := sp.Disable(); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	// ZERO osascript calls should occur and Clash must remain untouched!
	if len(env.privBatches) != privCountBeforeDisable {
		t.Fatalf("Disable must NOT invoke privileged commands when OS proxy no longer points to EasyDownload")
	}
	if env.states["Wi-Fi"].Web.Port != 7890 || !env.states["Wi-Fi"].Web.Enabled {
		t.Fatalf("Disable clobbered Clash proxy: %+v", env.states["Wi-Fi"])
	}
	if proxyRestoreExists(backupPath) {
		t.Fatal("expected backup file to be cleared after Disable")
	}
}

func TestDarwinPACModeEnableAndDisable(t *testing.T) {
	env := &fakeDarwinNetEnv{
		allServices: []string{"Wi-Fi"},
		activeIface: "en0",
		deviceOrder: map[string]string{"Wi-Fi": "en0"},
		states: map[string]proxyServiceState{
			"Wi-Fi": {Service: "Wi-Fi"},
		},
	}
	env.install(t)

	backupPath := filepath.Join(t.TempDir(), "proxy_restore.json")
	sp := NewSystemProxyWithBackupPath(backupPath)

	pacURL := "http://127.0.0.1:8899/proxy.pac"
	if err := sp.EnablePAC(pacURL); err != nil {
		t.Fatalf("EnablePAC failed: %v", err)
	}
	if !sp.IsEnabled() {
		t.Fatal("expected IsEnabled()=true in PAC mode")
	}
	if !env.states["Wi-Fi"].AutoProxyURL.Enabled || env.states["Wi-Fi"].AutoProxyURL.URL != pacURL {
		t.Fatalf("expected AutoProxyURL enabled with %q, got %+v", pacURL, env.states["Wi-Fi"].AutoProxyURL)
	}

	if err := sp.Disable(); err != nil {
		t.Fatalf("Disable after PAC failed: %v", err)
	}
	if env.states["Wi-Fi"].AutoProxyURL.Enabled {
		t.Fatalf("expected AutoProxyURL disabled after restore, got %+v", env.states["Wi-Fi"].AutoProxyURL)
	}
	if sp.IsEnabled() {
		t.Fatal("expected IsEnabled()=false after Disable")
	}
}

func TestDarwinCrashRecoveryAndSelfSnapshotPrevention(t *testing.T) {
	env := &fakeDarwinNetEnv{
		allServices: []string{"Wi-Fi"},
		activeIface: "en0",
		deviceOrder: map[string]string{"Wi-Fi": "en0"},
		states: map[string]proxyServiceState{
			"Wi-Fi": {
				Service: "Wi-Fi",
				Web:     proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
				Secure:  proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
			},
		},
	}
	env.install(t)

	backupPath := filepath.Join(t.TempDir(), "proxy_restore.json")
	sp1 := NewSystemProxyWithBackupPath(backupPath)
	if err := sp1.Enable("127.0.0.1:8899"); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	// Simulate crash (sp1 never calls Disable; OS still points at 127.0.0.1:8899, backup stays on disk).

	// New instance on restart: RecoverStaleProxy should restore Clash 127.0.0.1:7890 and remove backup.
	sp2 := NewSystemProxyWithBackupPath(backupPath)
	recovered, err := sp2.RecoverStaleProxy("127.0.0.1:8899")
	if err != nil {
		t.Fatalf("RecoverStaleProxy failed: %v", err)
	}
	if !recovered {
		t.Fatal("expected RecoverStaleProxy to report recovered=true")
	}
	if env.states["Wi-Fi"].Web.Port != 7890 || !env.states["Wi-Fi"].Web.Enabled {
		t.Fatalf("expected Clash 127.0.0.1:7890 to be restored, got %+v", env.states["Wi-Fi"])
	}
	if proxyRestoreExists(backupPath) {
		t.Fatal("expected backup file to be deleted after recovery")
	}

	// Self-snapshot prevention: if OS already points at EasyDownload's own 127.0.0.1:8899 with NO backup,
	// Enable must NOT snapshot 127.0.0.1:8899 as the original proxy, so Disable turns it off!
	env.states["Wi-Fi"] = proxyServiceState{
		Service: "Wi-Fi",
		Web:     proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 8899},
		Secure:  proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 8899},
	}
	sp3 := NewSystemProxyWithBackupPath(backupPath)
	if err := sp3.Enable("127.0.0.1:8899"); err != nil {
		t.Fatalf("Enable on self-pointing state failed: %v", err)
	}
	if err := sp3.Disable(); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	if env.states["Wi-Fi"].Web.Enabled || env.states["Wi-Fi"].Secure.Enabled {
		t.Fatalf("expected self-pointing proxy to be turned OFF on Disable (not snapshotted as original), got %+v", env.states["Wi-Fi"])
	}
}

func TestParseWindowsProxyServerURL(t *testing.T) {
	cases := []struct {
		server string
		self   string
		want   string
	}{
		{"127.0.0.1:7890", "127.0.0.1:8899", "http://127.0.0.1:7890"},
		{"127.0.0.1:8899", "127.0.0.1:8899", ""},
		{"localhost:8899", "127.0.0.1:8899", ""},
		{"http=127.0.0.1:7890;https=127.0.0.1:7890;socks=127.0.0.1:7891", "127.0.0.1:8899", "http://127.0.0.1:7890"},
		{"socks=127.0.0.1:1080", "127.0.0.1:8899", "socks5://127.0.0.1:1080"},
		{"http=127.0.0.1:8899;socks=127.0.0.1:1080", "127.0.0.1:8899", "socks5://127.0.0.1:1080"},
	}

	for _, tc := range cases {
		if got := parseWindowsProxyServerURL(tc.server, tc.self); got != tc.want {
			t.Errorf("parseWindowsProxyServerURL(%q, %q) = %q, want %q", tc.server, tc.self, got, tc.want)
		}
	}
}

func TestDarwinBackupPreservesBaselineUpdatesSelfAndMergesNewServices(t *testing.T) {
	env := &fakeDarwinNetEnv{
		allServices: []string{"Wi-Fi", "USB LAN"},
		activeIface: "en0",
		deviceOrder: map[string]string{
			"Wi-Fi":   "en0",
			"USB LAN": "en5",
		},
		states: map[string]proxyServiceState{
			"Wi-Fi": {
				Service: "Wi-Fi",
				Web:     proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
				Secure:  proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
			},
			"USB LAN": {
				Service:       "USB LAN",
				BypassDomains: []string{"corp.internal"},
			},
		},
	}
	env.install(t)

	backupPath := filepath.Join(t.TempDir(), "proxy_restore.json")
	sp := NewSystemProxyWithBackupPath(backupPath)

	// 1. Start in Global mode on port 8899 with only Wi-Fi active.
	if err := sp.Enable("127.0.0.1:8899"); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}

	// 2. USB LAN comes online; switch to PAC mode on port 9900 without Disable().
	env.activeIface = "en0 en5"
	pacURL := "http://127.0.0.1:9900/proxy.pac"
	if err := sp.EnablePAC(pacURL); err != nil {
		t.Fatalf("EnablePAC failed: %v", err)
	}

	// Verify proxy_restore.json updated Mode/SelfProxy/SelfPAC, preserved Wi-Fi Clash baseline, AND merged USB LAN.
	rec, exists, err := loadProxyRestoreRecord(backupPath)
	if err != nil || !exists || rec == nil {
		t.Fatalf("loadProxyRestoreRecord failed: rec=%v exists=%v err=%v", rec, exists, err)
	}
	if rec.Mode != ProxyModePAC || rec.SelfProxy != "127.0.0.1:9900" || rec.SelfPAC != pacURL {
		t.Fatalf("expected updated PAC metadata in backup, got Mode=%q SelfProxy=%q SelfPAC=%q", rec.Mode, rec.SelfProxy, rec.SelfPAC)
	}
	loaded, ok := sp.loadBackupLocked()
	if !ok {
		t.Fatal("expected valid darwin backup payload")
	}
	if loaded.states["Wi-Fi"].Web.Port != 7890 || !loaded.states["Wi-Fi"].Web.Enabled {
		t.Fatalf("Wi-Fi baseline must remain Clash 7890, got: %+v", loaded.states["Wi-Fi"])
	}
	if _, hasLAN := loaded.states["USB LAN"]; !hasLAN {
		t.Fatalf("expected newly active USB LAN to be merged into proxy_restore.json, got: %+v", loaded.states)
	}

	// 3. Simulate crash -> fresh SystemProxy recovers BOTH Wi-Fi (Clash 7890) and USB LAN (PAC off, corp.internal).
	spCrash := NewSystemProxyWithBackupPath(backupPath)
	recovered, err := spCrash.RecoverStaleProxy("127.0.0.1:9900")
	if err != nil || !recovered {
		t.Fatalf("RecoverStaleProxy = (%v, %v), want (true, nil)", recovered, err)
	}
	if env.states["Wi-Fi"].Web.Port != 7890 || !env.states["Wi-Fi"].Web.Enabled || env.states["Wi-Fi"].AutoProxyURL.Enabled {
		t.Fatalf("expected Wi-Fi restored to Clash 7890 with PAC off, got: %+v", env.states["Wi-Fi"])
	}
	if env.states["USB LAN"].AutoProxyURL.Enabled || !containsArg(env.states["USB LAN"].BypassDomains, "corp.internal") {
		t.Fatalf("expected USB LAN restored to PAC off with corp.internal, got: %+v", env.states["USB LAN"])
	}
	if proxyRestoreExists(backupPath) {
		t.Fatal("expected backup file removed after recovery")
	}
}

func TestDarwinModeSwitchFailureRestoresPreviousBackup(t *testing.T) {
	env := &fakeDarwinNetEnv{
		allServices: []string{"Wi-Fi"},
		activeIface: "en0",
		deviceOrder: map[string]string{"Wi-Fi": "en0"},
		states: map[string]proxyServiceState{
			"Wi-Fi": {
				Service: "Wi-Fi",
				Web:     proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
				Secure:  proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
			},
		},
	}
	env.install(t)

	backupPath := filepath.Join(t.TempDir(), "proxy_restore.json")
	sp := NewSystemProxyWithBackupPath(backupPath)
	if err := sp.Enable("127.0.0.1:8899"); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}

	// Fail the subsequent mode switch to PAC.
	env.failPrivErr = errors.New("user canceled")
	if err := sp.EnablePAC("http://127.0.0.1:9900/proxy.pac"); err == nil {
		t.Fatal("expected EnablePAC to fail")
	}

	// Previous valid backup on disk must be intact so crash recovery still targets 127.0.0.1:8899.
	rec, exists, err := loadProxyRestoreRecord(backupPath)
	if err != nil || !exists || rec == nil {
		t.Fatalf("expected previous backup preserved after failed mode switch, got rec=%v exists=%v err=%v", rec, exists, err)
	}
	if rec.Mode != ProxyModeGlobal || rec.SelfProxy != "127.0.0.1:8899" || rec.SelfPAC != "" {
		t.Fatalf("expected previous backup metadata restored, got Mode=%q SelfProxy=%q SelfPAC=%q", rec.Mode, rec.SelfProxy, rec.SelfPAC)
	}
}

func TestDarwinRetryEnableAfterFailedDisablePreservesDiskBaseline(t *testing.T) {
	env := &fakeDarwinNetEnv{
		allServices: []string{"Wi-Fi"},
		activeIface: "en0",
		deviceOrder: map[string]string{"Wi-Fi": "en0"},
		states: map[string]proxyServiceState{
			"Wi-Fi": {
				Service: "Wi-Fi",
				Web:     proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
				Secure:  proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
			},
		},
	}
	env.install(t)

	backupPath := filepath.Join(t.TempDir(), "proxy_restore.json")
	sp1 := NewSystemProxyWithBackupPath(backupPath)
	if err := sp1.Enable("127.0.0.1:8899"); err != nil {
		t.Fatalf("sp1.Enable failed: %v", err)
	}

	// Simulate fresh instance after failed Disable (empty in-memory originalStates, valid disk backup).
	sp2 := NewSystemProxyWithBackupPath(backupPath)
	if err := sp2.Enable("127.0.0.1:9900"); err != nil {
		t.Fatalf("sp2.Enable failed: %v", err)
	}

	rec, exists, err := loadProxyRestoreRecord(backupPath)
	if err != nil || !exists || rec == nil {
		t.Fatalf("loadProxyRestoreRecord failed: %v %v %v", rec, exists, err)
	}
	if rec.SelfProxy != "127.0.0.1:9900" {
		t.Fatalf("SelfProxy = %q, want 127.0.0.1:9900", rec.SelfProxy)
	}

	if err := sp2.Disable(); err != nil {
		t.Fatalf("sp2.Disable failed: %v", err)
	}
	if env.states["Wi-Fi"].Web.Port != 7890 || !env.states["Wi-Fi"].Web.Enabled {
		t.Fatalf("expected original Clash 7890 baseline restored, got: %+v", env.states["Wi-Fi"])
	}
}

func TestDarwinCorruptedBackupIsOverwrittenOnEnableAndRecoveredOnStartup(t *testing.T) {
	env := &fakeDarwinNetEnv{
		allServices: []string{"Wi-Fi"},
		activeIface: "en0",
		deviceOrder: map[string]string{"Wi-Fi": "en0"},
		states: map[string]proxyServiceState{
			"Wi-Fi": {
				Service: "Wi-Fi",
				Web:     proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
				Secure:  proxyEndpointState{Enabled: true, Server: "127.0.0.1", Port: 7890},
			},
		},
	}
	env.install(t)

	backupPath := filepath.Join(t.TempDir(), "proxy_restore.json")
	if err := os.WriteFile(backupPath, []byte("{corrupted json!!!"), 0600); err != nil {
		t.Fatal(err)
	}

	sp := NewSystemProxyWithBackupPath(backupPath)
	if err := sp.Enable("127.0.0.1:8899"); err != nil {
		t.Fatalf("Enable with corrupted backup failed: %v", err)
	}

	// Corrupted file must have been overwritten with a valid backup containing Clash 7890.
	rec, exists, err := loadProxyRestoreRecord(backupPath)
	if err != nil || !exists || rec == nil {
		t.Fatalf("expected corrupted backup to be overwritten with valid record, got rec=%v exists=%v err=%v", rec, exists, err)
	}
	loaded, ok := sp.loadBackupLocked()
	if !ok || loaded.states["Wi-Fi"].Web.Port != 7890 {
		t.Fatalf("expected fresh snapshot with Clash 7890 in backup, got ok=%v states=%+v", ok, loaded.states)
	}

	// Now corrupt the backup again while OS points at EasyDownload 127.0.0.1:8899,
	// and verify RecoverStaleProxy cleans up the corrupt file and turns off stale self proxy.
	if err := os.WriteFile(backupPath, []byte("not-json"), 0600); err != nil {
		t.Fatal(err)
	}
	sp2 := NewSystemProxyWithBackupPath(backupPath)
	recovered, err := sp2.RecoverStaleProxy("127.0.0.1:8899")
	if err != nil || !recovered {
		t.Fatalf("RecoverStaleProxy with corrupted backup = (%v, %v), want (true, nil)", recovered, err)
	}
	if env.states["Wi-Fi"].Web.Enabled || env.states["Wi-Fi"].Secure.Enabled {
		t.Fatalf("expected stale EasyDownload proxy to be disabled, got: %+v", env.states["Wi-Fi"])
	}
	if proxyRestoreExists(backupPath) {
		t.Fatal("expected corrupted backup file to be removed")
	}
}

func assertCommand(t *testing.T, commands [][]string, index int, expected []string) {
	t.Helper()
	if len(commands) <= index {
		t.Fatalf("expected command at index %d, got %#v", index, commands)
	}
	actual := commands[index]
	if len(actual) != len(expected) {
		t.Fatalf("command %d length = %d, want %d: %#v", index, len(actual), len(expected), actual)
	}
	for i := range expected {
		if actual[i] != expected[i] {
			t.Fatalf("command %d arg %d = %q, want %q: %#v", index, i, actual[i], expected[i], actual)
		}
	}
}
