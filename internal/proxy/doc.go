// Package proxy implements the localhost-only MITM proxy, CA certificate
// lifecycle, JS runtime injection, and OS system-proxy management used for
// WeChat Channels detection.
//
// CONNECT handling is strictly allowlisted: only hosts in MITMDomains
// (channels.weixin.qq.com, res.wx.qq.com, res2.wx.qq.com) are decrypted using
// a custom ECDSA P-256 leaf signer backed by a bounded LRU/TTL cache enforcing
// TLS 1.2+ and HTTP/1.1 ALPN. Video CDN domains and all unrelated HTTPS traffic
// pass through as ordinary CONNECT tunnels (supporting HTTP/HTTPS CONNECT and
// SOCKS5/SOCKS5h upstream proxy chains with loopback/RFC1918 bypass and runtime
// self-loop protection).
//
// The proxy listener binds strictly to 127.0.0.1 and serves a local PAC script
// at /proxy.pac routing only MITMDomains through the proxy. Live session
// diagnostics (CONNECT totals, MITM domains seen, TLS handshake errors, HTML
// rewrites, JS injections, heartbeat pings, and skipped live streams) are
// exposed via ProxyServer.Diagnostics().
//
// For WeChat 4.x compatibility, requests to MITM-allowlisted hosts strip
// conditional cache validators (If-None-Match / If-Modified-Since) and normalize
// Accept-Encoding to gzip, br; rewritten HTML strips Alt-Svc, CSP, and script
// SRI integrity attributes, sets Cache-Control: no-store, versions JS imports,
// and injects the modular embedded JS runtime (internal/proxy/scripts/*.js) with
// debug-gated tracing. Bundle injection locates feed get media() getters and
// async/non-async finderGetCommentDetail methods using a string-, template-,
// comment-, and regex-literal-aware brace matcher.
//
// On macOS, CA certificates default to the User trust domain (login.keychain-db)
// via direct /usr/bin/security calls (avoiding osascript/-60007 errors) with an
// MDM split-step Admin fallback and rollback, post-install SSL chain validation,
// orphan detection via CertStatus(), and dual-domain cleanup in UninstallCert().
// System proxy management supports Global, PAC, and Manual modes, active network
// service targeting, pre-existing proxy detection for Clash/VPN auto-chaining,
// non-clobbering Disable(), and durable proxy_restore.json crash recovery.
package proxy
