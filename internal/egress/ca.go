package egress

import (
	"container/list"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// authority is the HTTPS inspection CA: an ECDSA P-256 key and a
// self-signed certificate, generated once and kept under DataDir/egress
// (the key 0600). It signs short-lived leaf certificates for inspected
// hosts, cached in memory.
type authority struct {
	cert    *x509.Certificate
	key     crypto.Signer
	certPEM []byte
	leafKey *ecdsa.PrivateKey

	mu    sync.Mutex
	cache map[string]*list.Element // host → *leafEntry
	lru   *list.List
	max   int
	now   func() time.Time
}

type leafEntry struct {
	host string
	cert *tls.Certificate
}

const (
	caValidity   = 10 * 365 * 24 * time.Hour
	leafValidity = 7 * 24 * time.Hour
	leafCacheMax = 2000
)

// loadAuthority reads the CA from dir, creating it when absent. With dir
// "" the CA lives in memory only.
func loadAuthority(dir string) (*authority, error) {
	var certPEM, keyPEM []byte
	if dir != "" {
		var err error
		certPEM, err = os.ReadFile(filepath.Join(dir, "ca.crt"))
		if err == nil {
			keyPEM, err = os.ReadFile(filepath.Join(dir, "ca.key"))
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if certPEM == nil || keyPEM == nil {
		var err error
		if certPEM, keyPEM, err = newCA(); err != nil {
			return nil, err
		}
		if dir != "" {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, err
			}
			if err := writeFileAtomic(filepath.Join(dir, "ca.key"), keyPEM, 0o600); err != nil {
				return nil, err
			}
			if err := writeFileAtomic(filepath.Join(dir, "ca.crt"), certPEM, 0o644); err != nil {
				return nil, err
			}
		}
	}
	return parseAuthority(certPEM, keyPEM)
}

func writeFileAtomic(path string, b []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func newCA() (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, nil, err
	}
	ski := sha256.Sum256(pub)
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "webtopUI egress inspection CA", Organization: []string{"webtopUI"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(caValidity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
		SubjectKeyId:          ski[:20],
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}), nil
}

func parseAuthority(certPEM, keyPEM []byte) (*authority, error) {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("inspection CA: %w", err)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	signer, ok := pair.PrivateKey.(crypto.Signer)
	if !ok || !cert.IsCA {
		return nil, errors.New("inspection CA: not a CA certificate with a signing key")
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return &authority{cert: cert, key: signer, certPEM: certPEM, leafKey: leafKey,
		cache: map[string]*list.Element{}, lru: list.New(), max: leafCacheMax, now: time.Now}, nil
}

// DER is the CA certificate in DER form.
func (a *authority) DER() []byte { return a.cert.Raw }

// leaf returns a certificate for host signed by the CA.
func (a *authority) leaf(host string) (*tls.Certificate, error) {
	now := a.now()
	a.mu.Lock()
	if e, ok := a.cache[host]; ok {
		le := e.Value.(*leafEntry)
		if le.cert.Leaf != nil && now.Before(le.cert.Leaf.NotAfter.Add(-time.Hour)) {
			a.lru.MoveToFront(e)
			a.mu.Unlock()
			return le.cert, nil
		}
		a.lru.Remove(e)
		delete(a.cache, host)
	}
	a.mu.Unlock()

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	notAfter := now.Add(leafValidity)
	if notAfter.After(a.cert.NotAfter) {
		notAfter = a.cert.NotAfter
	}
	tmpl := &x509.Certificate{
		SerialNumber:   serial,
		Subject:        pkix.Name{CommonName: host},
		NotBefore:      now.Add(-time.Hour),
		NotAfter:       notAfter,
		KeyUsage:       x509.KeyUsageDigitalSignature,
		ExtKeyUsage:    []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		AuthorityKeyId: a.cert.SubjectKeyId,
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		tmpl.IPAddresses = append(tmpl.IPAddresses, ip.AsSlice())
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, a.cert, &a.leafKey.PublicKey, a.key)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	c := &tls.Certificate{Certificate: [][]byte{der, a.cert.Raw}, PrivateKey: a.leafKey, Leaf: leaf}

	a.mu.Lock()
	defer a.mu.Unlock()
	if e, ok := a.cache[host]; ok { // raced with another handshake
		a.lru.MoveToFront(e)
		return e.Value.(*leafEntry).cert, nil
	}
	a.cache[host] = a.lru.PushFront(&leafEntry{host: host, cert: c})
	for a.lru.Len() > a.max {
		old := a.lru.Back()
		a.lru.Remove(old)
		delete(a.cache, old.Value.(*leafEntry).host)
	}
	return c, nil
}
