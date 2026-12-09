package updater

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ProxyConfigProvider returns the current application upstream proxy configuration.
type ProxyConfigProvider func() (useUpstream bool, upstreamProxy string)

// NewHTTPClient constructs an HTTP client for update checks and package downloads.
// It honors the configured application upstream proxy (HTTP/HTTPS/SOCKS5/SOCKS5h),
// falls back to system environment proxies when disabled, and enforces HTTPS +
// GitHub host allowlist on every redirect hop.
func NewHTTPClient(proxyProvider ProxyConfigProvider, timeout time.Duration, allowUnsafeTestURLs bool) *http.Client {
	transport := &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			if proxyProvider != nil {
				if enabled, raw := proxyProvider(); enabled {
					trimmed := strings.TrimSpace(raw)
					if trimmed != "" {
						u, err := url.Parse(trimmed)
						if err != nil {
							return nil, fmt.Errorf("invalid upstream proxy url: %w", err)
						}
						// Go's standard net/http transport supports http, https, socks5, and socks5h.
						return u, nil
					}
				}
			}
			return http.ProxyFromEnvironment(req)
		},
		DialContext: (&net.Dialer{
			Timeout:   20 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			if err := validateExternalURL(req.URL.String(), allowUnsafeTestURLs); err != nil {
				return fmt.Errorf("blocked unsafe redirect: %w", err)
			}
			return nil
		},
	}
}
