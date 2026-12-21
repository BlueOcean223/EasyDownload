package proxy

import (
	"container/list"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/elazarl/goproxy"
)

const (
	defaultLeafCacheMaxEntries = 64
	defaultLeafCacheTTL        = 24 * time.Hour
	leafCertBackdate           = 24 * time.Hour
	leafCertValidity           = 180 * 24 * time.Hour
)

type cachedLeafCert struct {
	host      string
	cert      *tls.Certificate
	expiresAt time.Time
}

// leafCertSigner issues short-lived ECDSA P-256 leaf certificates signed by the
// local Root CA and caches them in a thread-safe bounded LRU/TTL store.
type leafCertSigner struct {
	caCert     *x509.Certificate
	caKey      crypto.Signer
	leafKey    *ecdsa.PrivateKey
	maxEntries int
	ttl        time.Duration
	nowFunc    func() time.Time

	mu      sync.Mutex
	lruList *list.List
	cache   map[string]*list.Element
}

func newLeafCertSigner(caCert *x509.Certificate, caKey crypto.Signer, maxEntries int, ttl time.Duration) (*leafCertSigner, error) {
	if caCert == nil || caKey == nil {
		return nil, fmt.Errorf("CA certificate and key are required")
	}
	if maxEntries <= 0 {
		maxEntries = defaultLeafCacheMaxEntries
	}
	if ttl <= 0 {
		ttl = defaultLeafCacheTTL
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("failed to generate ECDSA P-256 leaf key: %w", err)
	}
	return &leafCertSigner{
		caCert:     caCert,
		caKey:      caKey,
		leafKey:    leafKey,
		maxEntries: maxEntries,
		ttl:        ttl,
		nowFunc:    time.Now,
		lruList:    list.New(),
		cache:      make(map[string]*list.Element, maxEntries),
	}, nil
}

func (s *leafCertSigner) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now()
}

func normalizeCertHost(host string) string {
	h := strings.TrimSpace(host)
	if splitHost, _, err := net.SplitHostPort(h); err == nil {
		h = splitHost
	}
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	h = strings.TrimSuffix(h, ".")
	if ip := net.ParseIP(h); ip != nil {
		return ip.String()
	}
	return strings.ToLower(h)
}

// SignHost returns a cached or freshly signed ECDSA P-256 leaf certificate for host.
func (s *leafCertSigner) SignHost(host string) (*tls.Certificate, error) {
	cleanHost := normalizeCertHost(host)
	if cleanHost == "" {
		return nil, fmt.Errorf("empty host for leaf certificate signing")
	}

	now := s.now()

	s.mu.Lock()
	if elem, ok := s.cache[cleanHost]; ok {
		entry := elem.Value.(*cachedLeafCert)
		if now.Before(entry.expiresAt) {
			s.lruList.MoveToFront(elem)
			cert := entry.cert
			s.mu.Unlock()
			return cert, nil
		}
		s.lruList.Remove(elem)
		delete(s.cache, cleanHost)
	}
	s.mu.Unlock()

	cert, err := s.mintLeafCert(cleanHost, now)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Re-check cache in case another goroutine signed the same host concurrently.
	if elem, ok := s.cache[cleanHost]; ok {
		entry := elem.Value.(*cachedLeafCert)
		if now.Before(entry.expiresAt) {
			s.lruList.MoveToFront(elem)
			return entry.cert, nil
		}
		s.lruList.Remove(elem)
		delete(s.cache, cleanHost)
	}

	elem := s.lruList.PushFront(&cachedLeafCert{
		host:      cleanHost,
		cert:      cert,
		expiresAt: now.Add(s.ttl),
	})
	s.cache[cleanHost] = elem

	for s.lruList.Len() > s.maxEntries {
		oldest := s.lruList.Back()
		if oldest == nil {
			break
		}
		evicted := oldest.Value.(*cachedLeafCert)
		delete(s.cache, evicted.host)
		s.lruList.Remove(oldest)
	}

	return cert, nil
}

func (s *leafCertSigner) mintLeafCert(cleanHost string, now time.Time) (*tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, fmt.Errorf("failed to generate leaf serial: %w", err)
	}
	if serial.Sign() <= 0 {
		serial = big.NewInt(1)
	}

	template := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			Organization: []string{"EasyDownload Local Proxy"},
			CommonName:   cleanHost,
		},
		NotBefore:             now.Add(-leafCertBackdate),
		NotAfter:              now.Add(leafCertValidity),
		BasicConstraintsValid: true,
		IsCA:                  false,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		AuthorityKeyId:        append([]byte(nil), s.caCert.SubjectKeyId...),
	}

	if ip := net.ParseIP(cleanHost); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else {
		template.DNSNames = []string{cleanHost}
	}

	certDER, err := x509.CreateCertificate(rand.Reader, template, s.caCert, &s.leafKey.PublicKey, s.caKey)
	if err != nil {
		return nil, fmt.Errorf("failed to sign leaf cert for %q: %w", cleanHost, err)
	}
	leafParsed, err := x509.ParseCertificate(certDER)
	if err != nil {
		return nil, fmt.Errorf("failed to parse signed leaf cert for %q: %w", cleanHost, err)
	}

	return &tls.Certificate{
		Certificate: [][]byte{certDER},
		PrivateKey:  s.leafKey,
		Leaf:        leafParsed,
	}, nil
}

// CacheLen returns the current number of cached host entries.
func (s *leafCertSigner) CacheLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lruList.Len()
}

// TLSConfigFunc returns a goproxy.ConnectAction TLSConfig builder enforcing
// TLS 1.2+ and HTTP/1.1 ALPN so clients do not negotiate h2 into goproxy's
// non-H2 MITM path.
func (s *leafCertSigner) TLSConfigFunc(onSignError func()) func(host string, ctx *goproxy.ProxyCtx) (*tls.Config, error) {
	return func(host string, ctx *goproxy.ProxyCtx) (*tls.Config, error) {
		cert, err := s.SignHost(host)
		if err != nil {
			if onSignError != nil {
				onSignError()
			}
			return nil, err
		}
		return &tls.Config{
			MinVersion:   tls.VersionTLS12,
			NextProtos:   []string{"http/1.1"},
			Certificates: []tls.Certificate{*cert},
		}, nil
	}
}
