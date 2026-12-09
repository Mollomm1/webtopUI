// Package pki is the cluster's private certificate authority (ADR 0024). It
// signs the client certificates agents authenticate with and the server
// certificates of the manager replicas' agent endpoints. Peers trust only
// this CA and check the role in the certificate, not host names, so agents
// can reach replicas by any address.
package pki

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"time"
)

// Roles, carried as the certificate's organizational unit.
const (
	RoleManager = "webtopui-manager"
	RoleAgent   = "webtopui-agent"
)

// Lifetimes.
const (
	CALifetime      = 20 * 365 * 24 * time.Hour
	AgentLifetime   = 365 * 24 * time.Hour
	ManagerLifetime = 90 * 24 * time.Hour
	// RenewBefore: agents renew their certificate when it expires sooner.
	RenewBefore = 30 * 24 * time.Hour
)

// CA is the cluster certificate authority.
type CA struct {
	Cert *x509.Certificate
	Key  crypto.Signer
	PEM  []byte // certificate
}

// NewCA creates a CA named after the installation.
func NewCA(name string) (*CA, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "webtopUI cluster CA " + name, Organization: []string{"webtopUI"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(CALifetime),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	ca, err := LoadCA(pemBlock("CERTIFICATE", der), pemBlock("EC PRIVATE KEY", keyDER))
	if err != nil {
		return nil, nil, err
	}
	return ca, pemBlock("EC PRIVATE KEY", keyDER), nil
}

// LoadCA parses a CA certificate and its key (PEM).
func LoadCA(certPEM, keyPEM []byte) (*CA, error) {
	cert, err := ParseCertPEM(certPEM)
	if err != nil {
		return nil, err
	}
	b, _ := pem.Decode(keyPEM)
	if b == nil {
		return nil, errors.New("pki: no key PEM block")
	}
	key, err := x509.ParseECPrivateKey(b.Bytes)
	if err != nil {
		return nil, fmt.Errorf("pki: CA key: %w", err)
	}
	return &CA{Cert: cert, Key: key, PEM: certPEM}, nil
}

// Fingerprint is the SHA-256 of the CA certificate (hex), which join tokens
// carry so a new agent can trust the CA before it has a certificate.
func (ca *CA) Fingerprint() string { return Fingerprint(ca.Cert.Raw) }

// Fingerprint is the hex SHA-256 of a DER certificate.
func Fingerprint(der []byte) string {
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:])
}

// Pool is a cert pool holding only the CA.
func (ca *CA) Pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ca.Cert)
	return p
}

// Issued is a signed certificate.
type Issued struct {
	DER      []byte
	PEM      []byte
	Serial   string
	NotAfter time.Time
}

// Sign issues a certificate for pub with role and common name cn.
func (ca *CA) Sign(pub crypto.PublicKey, role, cn string, lifetime time.Duration, dnsNames []string, ips []net.IP) (*Issued, error) {
	if role != RoleManager && role != RoleAgent {
		return nil, fmt.Errorf("pki: unknown role %q", role)
	}
	now := time.Now()
	notAfter := now.Add(lifetime)
	if notAfter.After(ca.Cert.NotAfter) {
		notAfter = ca.Cert.NotAfter
	}
	sn := serial()
	tmpl := &x509.Certificate{
		SerialNumber: sn,
		Subject:      pkix.Name{CommonName: cn, OrganizationalUnit: []string{role}, Organization: []string{"webtopUI"}},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		DNSNames:     dnsNames,
		IPAddresses:  ips,
	}
	if role == RoleManager {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	} else {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.Cert, pub, ca.Key)
	if err != nil {
		return nil, err
	}
	return &Issued{DER: der, PEM: pemBlock("CERTIFICATE", der), Serial: sn.Text(16), NotAfter: notAfter}, nil
}

// SignCSR issues a certificate for a PEM certificate request.
func (ca *CA) SignCSR(csrPEM []byte, role, cn string, lifetime time.Duration) (*Issued, error) {
	pub, err := CheckCSR(csrPEM)
	if err != nil {
		return nil, err
	}
	return ca.Sign(pub, role, cn, lifetime, nil, nil)
}

// CheckCSR parses a PEM certificate request, checks its signature and key
// type (ECDSA P-256 or P-384), and returns its public key.
func CheckCSR(csrPEM []byte) (crypto.PublicKey, error) {
	b, _ := pem.Decode(csrPEM)
	if b == nil || b.Type != "CERTIFICATE REQUEST" {
		return nil, errors.New("pki: not a PEM certificate request")
	}
	csr, err := x509.ParseCertificateRequest(b.Bytes)
	if err != nil {
		return nil, err
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, fmt.Errorf("pki: request signature: %w", err)
	}
	switch k := csr.PublicKey.(type) {
	case *ecdsa.PublicKey:
		if k.Curve != elliptic.P256() && k.Curve != elliptic.P384() {
			return nil, errors.New("pki: use a P-256 or P-384 key")
		}
	default:
		return nil, errors.New("pki: use an ECDSA key")
	}
	return csr.PublicKey, nil
}

// ServerCertificate issues a fresh manager certificate (and key) for a
// replica's agent endpoint. The chain includes the CA so new agents can
// check it against the fingerprint in their join token.
func (ca *CA) ServerCertificate(name string, dnsNames []string, ips []net.IP) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	iss, err := ca.Sign(&key.PublicKey, RoleManager, name, ManagerLifetime, dnsNames, ips)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf, _ := x509.ParseCertificate(iss.DER)
	return tls.Certificate{Certificate: [][]byte{iss.DER, ca.Cert.Raw}, PrivateKey: key, Leaf: leaf}, nil
}

// NewKeyAndCSR makes an agent key (PEM) and a certificate request for it.
func NewKeyAndCSR(cn string) (keyPEM, csrPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: cn}}, key)
	if err != nil {
		return nil, nil, err
	}
	return pemBlock("EC PRIVATE KEY", keyDER), pemBlock("CERTIFICATE REQUEST", csr), nil
}

// CSRFor makes a certificate request for an existing key (renewal).
func CSRFor(keyPEM []byte, cn string) ([]byte, error) {
	b, _ := pem.Decode(keyPEM)
	if b == nil {
		return nil, errors.New("pki: no key PEM block")
	}
	key, err := x509.ParseECPrivateKey(b.Bytes)
	if err != nil {
		return nil, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: cn}}, key)
	if err != nil {
		return nil, err
	}
	return pemBlock("CERTIFICATE REQUEST", csr), nil
}

// ParseCertPEM parses the first certificate of a PEM bundle.
func ParseCertPEM(p []byte) (*x509.Certificate, error) {
	b, _ := pem.Decode(p)
	if b == nil || b.Type != "CERTIFICATE" {
		return nil, errors.New("pki: no certificate PEM block")
	}
	return x509.ParseCertificate(b.Bytes)
}

// Identity is a verified peer.
type Identity struct {
	Role     string
	Name     string // common name: agent id or replica id
	Serial   string
	NotAfter time.Time
}

// Verify checks that the chain presented by a peer leads to roots and that
// the leaf has role. Host names are not checked.
func Verify(rawCerts [][]byte, roots *x509.CertPool, role string) (*Identity, error) {
	if len(rawCerts) == 0 {
		return nil, errors.New("pki: no certificate presented")
	}
	leaf, err := x509.ParseCertificate(rawCerts[0])
	if err != nil {
		return nil, err
	}
	inter := x509.NewCertPool()
	for _, raw := range rawCerts[1:] {
		if c, err := x509.ParseCertificate(raw); err == nil {
			inter.AddCert(c)
		}
	}
	usage := x509.ExtKeyUsageClientAuth
	if role == RoleManager {
		usage = x509.ExtKeyUsageServerAuth
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
		return nil, fmt.Errorf("pki: %w", err)
	}
	if len(leaf.Subject.OrganizationalUnit) != 1 || leaf.Subject.OrganizationalUnit[0] != role {
		return nil, fmt.Errorf("pki: certificate is not for a %s", role)
	}
	return &Identity{Role: role, Name: leaf.Subject.CommonName, Serial: leaf.SerialNumber.Text(16), NotAfter: leaf.NotAfter}, nil
}

// VerifyPinned checks a manager chain against a CA fingerprint (a new
// agent's first connection). It returns the CA certificate it found.
func VerifyPinned(rawCerts [][]byte, fingerprint string) (*x509.Certificate, error) {
	fingerprint = strings.ToLower(fingerprint)
	for _, raw := range rawCerts[1:] {
		if Fingerprint(raw) != fingerprint {
			continue
		}
		ca, err := x509.ParseCertificate(raw)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		pool.AddCert(ca)
		if _, err := Verify(rawCerts, pool, RoleManager); err != nil {
			return nil, err
		}
		return ca, nil
	}
	return nil, errors.New("pki: the manager's CA does not match the join token (wrong token, or a different installation)")
}

// ManagerTLS is the client TLS configuration of an enrolled agent: its
// certificate, and trust in the cluster CA only.
func ManagerTLS(cert tls.Certificate, roots *x509.CertPool, nextProtos []string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		Certificates:       []tls.Certificate{cert},
		NextProtos:         nextProtos,
		InsecureSkipVerify: true, // replaced by VerifyPeerCertificate: CA + role, any host name
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			_, err := Verify(raw, roots, RoleManager)
			return err
		},
	}
}

func serial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		panic(err)
	}
	return n
}

func pemBlock(typ string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
}

// ---- join tokens ----

// JoinToken is what a new agent presents: "wtj1.<id>.<secret>.<ca fingerprint>".
type JoinToken struct {
	ID            string
	Secret        string
	CAFingerprint string
}

// String formats the token.
func (t JoinToken) String() string {
	return "wtj1." + t.ID + "." + t.Secret + "." + t.CAFingerprint
}

// ParseJoinToken parses a join token.
func ParseJoinToken(s string) (JoinToken, error) {
	parts := strings.Split(strings.TrimSpace(s), ".")
	if len(parts) != 4 || parts[0] != "wtj1" {
		return JoinToken{}, errors.New("not a webtopUI join token")
	}
	t := JoinToken{ID: parts[1], Secret: parts[2], CAFingerprint: strings.ToLower(parts[3])}
	if !token(t.ID, 8, 64) || !token(t.Secret, 16, 128) {
		return JoinToken{}, errors.New("malformed join token")
	}
	if len(t.CAFingerprint) != 64 {
		return JoinToken{}, errors.New("malformed join token (CA fingerprint)")
	}
	if _, err := hex.DecodeString(t.CAFingerprint); err != nil {
		return JoinToken{}, errors.New("malformed join token (CA fingerprint)")
	}
	return t, nil
}

func token(s string, min, max int) bool {
	if len(s) < min || len(s) > max {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// HashSecret is how join token secrets are stored.
func HashSecret(secret string) []byte {
	h := sha256.Sum256([]byte("webtopui-join:" + secret))
	return h[:]
}
