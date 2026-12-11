// Package proxy implements the localhost-only MITM proxy used for WeChat
// Channels detection.
//
// CONNECT handling is intentionally narrow: only hosts in MITMDomains are
// decrypted so scripts can be injected into WeChat page/static-resource domains.
// Video CDN domains and all unrelated HTTPS traffic pass through as ordinary
// tunnels (supporting HTTP/HTTPS CONNECT and SOCKS5/SOCKS5h upstream proxy
// chains via ConnectDialWithReq). The proxy listener binds to 127.0.0.1 and is
// intended to be reached only through the local system proxy configuration
// (which broadcasts WinINet refresh notifications on Windows).
//
// For WeChat 4.x compatibility, requests to MITM-allowlisted hosts strip
// conditional cache validators (If-None-Match / If-Modified-Since) and normalize
// Accept-Encoding to gzip, br (preventing zstd responses from skipping
// injection); responses strip Alt-Svc (blocking HTTP/3 QUIC bypass), set
// Cache-Control: no-store on rewritten assets, append version query parameters
// to dynamic JS imports, and locate finderGetCommentDetail with a string- and
// comment-aware brace matcher. Response inspection is capped at 32 MiB and
// passes through unmodified when an unsupported Content-Encoding prevents
// safe rewriting.
//
// The virtual /res-downloader/wechat reporting endpoint is restricted to
// strictly anchored HTTPS WeChat hosts, enforces a per-session random
// X-EasyDownload-WeChat-Token anti-CSRF header, and caps request bodies at
// 4 MiB. CA private keys are written atomically with 0600 permissions, and
// runtime upstream proxy changes apply to new requests without restarting.
package proxy
