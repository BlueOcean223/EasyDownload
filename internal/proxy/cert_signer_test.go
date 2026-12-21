package proxy

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"net"
	"sync"
	"testing"
	"time"
)

func newTestCA(t *testing.T) (*x509.Certificate, *CertManager) {
	t.Helper()
	cm := NewCertManager(t.TempDir())
	if err := cm.GenerateCACert(); err != nil {
		t.Fatalf("GenerateCACert failed: %v", err)
	}
	caCert, _, err := cm.LoadCACert()
	if err != nil {
		t.Fatalf("LoadCACert failed: %v", err)
	}
	return caCert, cm
}

func TestLeafCertSignerComplianceAndVerification(t *testing.T) {
	caCert, cm := newTestCA(t)
	_, caKey, err := cm.LoadCACert()
	if err != nil {
		t.Fatal(err)
	}

	signer, err := newLeafCertSigner(caCert, caKey, 64, 24*time.Hour)
	if err != nil {
		t.Fatalf("newLeafCertSigner failed: %v", err)
	}

	tlsCert, err := signer.SignHost("Channels.Weixin.QQ.Com:443")
	if err != nil {
		t.Fatalf("SignHost failed: %v", err)
	}
	if tlsCert.Leaf == nil {
		t.Fatal("expected parsed Leaf certificate")
	}

	// Verify ECDSA P-256 key type.
	ecKey, ok := tlsCert.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		t.Fatalf("expected *ecdsa.PrivateKey, got %T", tlsCert.PrivateKey)
	}
	if ecKey.Curve != elliptic.P256() {
		t.Fatalf("expected P-256 curve, got %v", ecKey.Curve)
	}

	leaf := tlsCert.Leaf
	if leaf.IsCA || !leaf.BasicConstraintsValid {
		t.Fatalf("expected IsCA=false, BasicConstraintsValid=true; got IsCA=%v Basic=%v", leaf.IsCA, leaf.BasicConstraintsValid)
	}
	if leaf.KeyUsage != x509.KeyUsageDigitalSignature {
		t.Fatalf("KeyUsage = %v, want KeyUsageDigitalSignature", leaf.KeyUsage)
	}
	if len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Fatalf("ExtKeyUsage = %v, want [ExtKeyUsageServerAuth]", leaf.ExtKeyUsage)
	}
	if len(leaf.Subject.Organization) != 1 || leaf.Subject.Organization[0] != "EasyDownload Local Proxy" {
		t.Fatalf("Organization = %#v, want [EasyDownload Local Proxy]", leaf.Subject.Organization)
	}
	if leaf.Subject.CommonName != "channels.weixin.qq.com" {
		t.Fatalf("CommonName = %q, want channels.weixin.qq.com", leaf.Subject.CommonName)
	}
	if len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != "channels.weixin.qq.com" {
		t.Fatalf("DNSNames = %#v, want [channels.weixin.qq.com]", leaf.DNSNames)
	}
	if !bytes.Equal(leaf.AuthorityKeyId, caCert.SubjectKeyId) {
		t.Fatalf("AuthorityKeyId %x != CA SubjectKeyId %x", leaf.AuthorityKeyId, caCert.SubjectKeyId)
	}

	validity := leaf.NotAfter.Sub(leaf.NotBefore)
	if validity > 181*24*time.Hour {
		t.Fatalf("leaf cert validity %v exceeds 181d cap", validity)
	}

	// Verify chain against Root CA.
	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:     roots,
		DNSName:   "channels.weixin.qq.com",
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		t.Fatalf("leaf certificate failed verification against Root CA: %v", err)
	}

	// Verify IP SAN handling.
	ipCert, err := signer.SignHost("127.0.0.1:443")
	if err != nil {
		t.Fatalf("SignHost IP failed: %v", err)
	}
	if len(ipCert.Leaf.IPAddresses) != 1 || !ipCert.Leaf.IPAddresses[0].Equal(net.ParseIP("127.0.0.1")) {
		t.Fatalf("IPAddresses = %#v, want [127.0.0.1]", ipCert.Leaf.IPAddresses)
	}
	if len(ipCert.Leaf.DNSNames) != 0 {
		t.Fatalf("expected empty DNSNames for IP SAN, got %#v", ipCert.Leaf.DNSNames)
	}
}

func TestLeafCertSignerCachingTTLExpiryAndLRUEviction(t *testing.T) {
	caCert, cm := newTestCA(t)
	_, caKey, err := cm.LoadCACert()
	if err != nil {
		t.Fatal(err)
	}

	currentTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	signer, err := newLeafCertSigner(caCert, caKey, 3, 2*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	signer.nowFunc = func() time.Time { return currentTime }

	// 1. Cache hit across port/case normalization returns exact same cert.
	c1, err := signer.SignHost("res.wx.qq.com:443")
	if err != nil {
		t.Fatal(err)
	}
	c1Again, err := signer.SignHost("RES.WX.QQ.COM")
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c1Again || c1.Leaf.SerialNumber.Cmp(c1Again.Leaf.SerialNumber) != 0 {
		t.Fatal("expected cached certificate pointer/serial to be reused")
	}

	// 2. Fill LRU (capacity 3): [res2, channels, res] -> touch res -> add extra -> evicts channels.
	c2, err := signer.SignHost("channels.weixin.qq.com")
	if err != nil {
		t.Fatal(err)
	}
	_, err = signer.SignHost("res2.wx.qq.com")
	if err != nil {
		t.Fatal(err)
	}
	// Touch res.wx.qq.com so channels.weixin.qq.com becomes LRU.
	if _, err := signer.SignHost("res.wx.qq.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := signer.SignHost("extra.wx.qq.com"); err != nil {
		t.Fatal(err)
	}
	if signer.CacheLen() != 3 {
		t.Fatalf("CacheLen = %d, want 3", signer.CacheLen())
	}

	// res.wx.qq.com should still be cached, while channels.weixin.qq.com was evicted and gets a new serial.
	c1Still, err := signer.SignHost("res.wx.qq.com")
	if err != nil {
		t.Fatal(err)
	}
	if c1Still != c1 {
		t.Fatal("expected recently touched res.wx.qq.com to remain cached")
	}
	c2New, err := signer.SignHost("channels.weixin.qq.com")
	if err != nil {
		t.Fatal(err)
	}
	if c2New.Leaf.SerialNumber.Cmp(c2.Leaf.SerialNumber) == 0 {
		t.Fatal("expected evicted host to be re-signed with a new serial number")
	}

	// 3. TTL expiry re-signs the host.
	currentTime = currentTime.Add(3 * time.Hour)
	c1Expired, err := signer.SignHost("res.wx.qq.com")
	if err != nil {
		t.Fatal(err)
	}
	if c1Expired.Leaf.SerialNumber.Cmp(c1.Leaf.SerialNumber) == 0 {
		t.Fatal("expected expired entry to be re-signed with a new serial number")
	}
}

func TestLeafCertSignerTLSConfigFuncAndConcurrency(t *testing.T) {
	caCert, cm := newTestCA(t)
	_, caKey, err := cm.LoadCACert()
	if err != nil {
		t.Fatal(err)
	}

	signer, err := newLeafCertSigner(caCert, caKey, 64, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	tlsFn := signer.TLSConfigFunc(nil)
	cfg, err := tlsFn("channels.weixin.qq.com:443", nil)
	if err != nil {
		t.Fatalf("TLSConfigFunc failed: %v", err)
	}
	if cfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("MinVersion = %#x, want tls.VersionTLS12", cfg.MinVersion)
	}
	if len(cfg.NextProtos) != 1 || cfg.NextProtos[0] != "http/1.1" {
		t.Fatalf("NextProtos = %#v, want [http/1.1]", cfg.NextProtos)
	}
	if len(cfg.Certificates) != 1 {
		t.Fatalf("expected 1 certificate, got %d", len(cfg.Certificates))
	}

	// Concurrent signing stress under -race.
	var wg sync.WaitGroup
	hosts := []string{"channels.weixin.qq.com:443", "res.wx.qq.com:443", "res2.wx.qq.com:443"}
	for i := 0; i < 30; i++ {
		host := hosts[i%len(hosts)]
		wg.Add(1)
		go func(h string) {
			defer wg.Done()
			if _, signErr := signer.SignHost(h); signErr != nil {
				t.Errorf("concurrent SignHost(%q) error: %v", h, signErr)
			}
		}(host)
	}
	wg.Wait()
}
